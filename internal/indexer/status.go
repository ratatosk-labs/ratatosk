package indexer

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/ratatosk-labs/yggdrasil/redact"

	"ratatosk/internal/config"
)

// Status is an indexer as the Status page shows it.
type Status struct {
	Name        string    `json:"name"`
	Title       string    `json:"title"`
	URL         string    `json:"url"`
	State       string    `json:"state"`
	Until       time.Time `json:"until,omitzero"`
	Error       string    `json:"error,omitempty"`
	LastSuccess time.Time `json:"lastSuccess,omitzero"`
	Queries     int       `json:"queries"` // in the window
	Grabs       int       `json:"grabs"`
	Limits      struct {
		Queries int    `json:"queries,omitempty"`
		Grabs   int    `json:"grabs,omitempty"`
		Window  string `json:"window"`
	} `json:"limits"`
	LastRSS *RSSRun `json:"lastRss,omitempty"`
}

// Statuses reports every configured indexer.
func (c *Client) Statuses(ctx context.Context) []Status {
	out := []Status{}
	for _, ix := range c.Indexers() {
		st := c.status(ctx, ix.Name)
		s := Status{Name: ix.Name, Title: ix.Title, URL: ix.URL, State: StateOK, LastSuccess: st.LastSuccess, LastRSS: st.LastRSS}
		s.Limits.Queries, s.Limits.Grabs, s.Limits.Window = ix.Limits.Queries, ix.Limits.Grabs, ix.Limits.Window.String()
		var qUntil, gUntil time.Time
		s.Queries, qUntil = c.count(ctx, ix, queryKinds)
		s.Grabs, gUntil = c.count(ctx, ix, []string{KindGrab})
		switch {
		case !ix.NoKey && c.key(ix) == "":
			s.State, s.Error = StateNotSetUp, "no API key: set "+ix.KeyEnv+" or set it here"
		case st.BadConfig:
			s.State, s.Error = StateBadConfig, st.LastError
		case st.DisabledTill.After(c.now()):
			s.State, s.Until, s.Error = StatePaused, st.DisabledTill, st.LastError
		case ix.Limits.Queries > 0 && s.Queries >= ix.Limits.Queries:
			s.State, s.Until = StateLimited, qUntil
		case ix.Limits.Grabs > 0 && s.Grabs >= ix.Limits.Grabs:
			s.State, s.Until, s.Error = StateLimited, gUntil, "at its grab limit: grabs go to other indexers"
		}
		out = append(out, s)
	}
	return out
}

// Retry clears an indexer's pause and bad config and fetches its caps again
// (the Status page's Retry now, and a reload that changed it).
func (c *Client) Retry(ctx context.Context, name string) error {
	for _, ix := range c.Indexers() {
		if ix.Name != name {
			continue
		}
		c.updateStatus(ctx, name, func(st *status) { st.Level, st.DisabledTill, st.BadConfig = 0, time.Time{}, false })
		c.mu.Lock()
		delete(c.caps, name)
		c.mu.Unlock()
		_, err := c.capabilities(ctx, ix)
		if err != nil && !IsSkipped(err) {
			c.updateStatus(ctx, name, func(st *status) { st.LastError = err.Error() })
		}
		return err
	}
	return fmt.Errorf("no indexer %q", name)
}

// sig is what a reload may change about an indexer that its check depends on.
func (c *Client) sig(ix Indexer) string { return fmt.Sprintf("%s|%v|%s", ix.URL, ix.NoKey, c.key(ix)) }

// Reloaded checks the indexers a config reload (or a key set on the Status
// page) added or changed, all of them on the first call (startup), and
// returns when they answered, so a wrong url or key shows at once.
func (c *Client) Reloaded(ctx context.Context) {
	c.mu.Lock()
	var changed []Indexer
	next := map[string]string{}
	for _, ix := range c.Indexers() {
		next[ix.Name] = c.sig(ix)
		if c.sigs == nil || c.sigs[ix.Name] != next[ix.Name] {
			changed = append(changed, ix)
		}
	}
	c.sigs = next
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, ix := range changed {
		wg.Go(func() {
			if err := c.Retry(ctx, ix.Name); err != nil {
				slog.Warn("indexer check after reload", "indexer", ix.Title, "err", err)
			} else {
				slog.Info("indexer answers", "indexer", ix.Title)
			}
		})
	}
	wg.Wait()
}

// Download fetches a release's NZB from its indexer, with the key added back
// and counted against the indexer's grab limit (a limited indexer is Skipped,
// so the grab goes to the next best release).
func (c *Client) Download(ctx context.Context, rel Release, fetch func(ctx context.Context, url string) ([]byte, error)) (body []byte, err error) {
	ix, ok := c.ByTitle(rel.Indexer)
	if !ok {
		return nil, fmt.Errorf("indexer %q is not configured any more", rel.Indexer)
	}
	if err := c.allow(ctx, ix, KindGrab, false); err != nil {
		return nil, err
	}
	g := c.gate(ctx, ix.Name)
	if err := c.wait(ctx, ix, g); err != nil {
		return nil, err
	}
	start := c.now()
	defer func() {
		g.last = c.now()
		g.mu.Unlock()
		c.record(ctx, ix, KindGrab, start, err)
	}()
	key := c.key(ix)
	body, err = fetch(ctx, WithKey(rel.DownloadURL, key))
	return body, redact.Err(err, key)
}

// noteRSS keeps an indexer's last RSS read for the Status page.
func (c *Client) noteRSS(ctx context.Context, ix Indexer, n int, start time.Time) {
	run := &RSSRun{At: start, Releases: n, MS: c.now().Sub(start).Milliseconds()}
	c.updateStatus(ctx, ix.Name, func(st *status) { st.LastRSS = run })
}

// Configured are the indexers of cfg.
func Configured(cfg *config.Config) []Indexer {
	out := make([]Indexer, 0, len(cfg.Indexers.List))
	for _, ix := range cfg.Indexers.List {
		out = append(out, Indexer{Name: ix.Name, Title: ix.Title, URL: ix.URL, Priority: ix.Priority, NoKey: ix.NoKey,
			KeyEnv: config.IndexerEnv(ix.Name), Limits: Limits(ix.Limits), Libraries: ix.Libraries, Mode: ix.Mode})
	}
	return out
}
