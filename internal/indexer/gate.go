package indexer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"ratatosk/internal/store"
)

// States of an indexer (SPEC M9).
const (
	StateOK        = "ok"
	StateLimited   = "limited"    // at its query or grab limit until the oldest counted request leaves the window
	StatePaused    = "paused"     // backing off after failures
	StateBadConfig = "bad config" // the indexer refused the key, or the url is wrong
	StateNotSetUp  = "not set up" // no API key
)

// Request kinds; RSS and searches count as queries.
const (
	KindRSS    = "rss"
	KindSearch = "search"
	KindGrab   = "grab"
	KindCaps   = "caps"
)

var queryKinds = []string{KindRSS, KindSearch}

// Skipped is returned instead of asking an indexer that is limited, paused,
// set up wrongly or not at all: a state, not a failure.
type Skipped struct {
	Indexer, State, Reason string
	Until                  time.Time
}

func (e *Skipped) Error() string {
	s := e.Indexer + ": " + e.State
	if !e.Until.IsZero() {
		s += " until " + e.Until.Local().Format("Jan 2 15:04")
	}
	if e.Reason != "" {
		s += ": " + e.Reason
	}
	return s
}

// IsSkipped reports whether err only says an indexer was left out.
func IsSkipped(err error) bool {
	var s *Skipped
	return errors.As(err, &s)
}

// Requests is where requests are counted (the store).
type Requests interface {
	RecordIndexerRequest(ctx context.Context, r store.IndexerRequest) error
	IndexerRequests(ctx context.Context, indexer string, kinds []string, since time.Time) (int, time.Time, error)
}

// backoff is Prowlarr's EscalationBackOff.Periods.
var backoff = []time.Duration{0, time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour,
	3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour}

const (
	startupGrace = 15 * time.Minute // ProviderStatusServiceBase.MinimumTimeSinceStartup
	limitPause   = time.Hour        // HttpIndexerBase: "Request limit reached" or 429 without Retry-After
)

// status is an indexer's backoff state, kept across restarts.
type status struct {
	Level        int       `json:"level"`
	DisabledTill time.Time `json:"disabledTill"`
	LastError    string    `json:"lastError,omitempty"`
	BadConfig    bool      `json:"badConfig,omitempty"`
	LastSuccess  time.Time `json:"lastSuccess"`
	LastRSS      *RSSRun   `json:"lastRss,omitempty"`
}

// RSSRun is an indexer's last RSS read.
type RSSRun struct {
	At       time.Time `json:"at"`
	Releases int       `json:"releases"`
	MS       int64     `json:"ms"`
}

// gate holds one indexer's request spacing and status.
type gate struct {
	mu     sync.Mutex // spacing: one request at a time
	last   time.Time
	st     status
	loaded bool
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *Client) gate(ctx context.Context, name string) *gate {
	c.mu.Lock()
	if c.gates == nil {
		c.gates = map[string]*gate{}
		if c.started.IsZero() {
			c.started = c.now()
		}
	}
	g := c.gates[name]
	if g == nil {
		g = &gate{}
		c.gates[name] = g
	}
	if !g.loaded {
		g.loaded = true
		if c.State != nil {
			if v, err := c.State.State(ctx, "indexer/"+name); err == nil && v != "" {
				json.Unmarshal([]byte(v), &g.st)
			}
		}
	}
	c.mu.Unlock()
	return g
}

func (c *Client) saveStatus(ctx context.Context, name string, st status) {
	if c.State == nil {
		return
	}
	b, _ := json.Marshal(st)
	if err := c.State.SetState(context.WithoutCancel(ctx), "indexer/"+name, string(b)); err != nil {
		slog.Warn("indexer status not saved", "indexer", name, "err", err)
	}
}

func (c *Client) status(ctx context.Context, name string) status {
	g := c.gate(ctx, name)
	c.mu.Lock()
	defer c.mu.Unlock()
	return g.st
}

func (c *Client) updateStatus(ctx context.Context, name string, f func(*status)) {
	g := c.gate(ctx, name)
	c.mu.Lock()
	f(&g.st)
	st := g.st
	c.mu.Unlock()
	c.saveStatus(ctx, name, st)
}

// count is an indexer's requests of the kinds in its window, and when the
// oldest of them leaves it.
func (c *Client) count(ctx context.Context, ix Indexer, kinds []string) (int, time.Time) {
	if c.Requests == nil {
		return 0, time.Time{}
	}
	n, oldest, err := c.Requests.IndexerRequests(ctx, ix.Name, kinds, c.now().Add(-ix.Limits.Window))
	if err != nil {
		slog.Warn("indexer requests not counted", "indexer", ix.Name, "err", err)
		return 0, time.Time{}
	}
	return n, oldest.Add(ix.Limits.Window)
}

// rssReserve is how many queries the RSS runs due in a window need: automatic
// searches leave them, so RSS never runs dry because of a backlog.
func (c *Client) rssReserve(ix Indexer) int {
	every := 15 * time.Minute
	if c.RSSInterval != nil && c.RSSInterval() > 0 {
		every = c.RSSInterval()
	}
	return int(math.Ceil(float64(ix.Limits.Window) / float64(every)))
}

// allow says whether a request of kind may go to ix now (auto: an automatic
// search, which leaves the RSS reserve), or why not.
func (c *Client) allow(ctx context.Context, ix Indexer, kind string, auto bool) error {
	if !ix.NoKey && c.key(ix) == "" {
		return &Skipped{Indexer: ix.Title, State: StateNotSetUp, Reason: "no API key (" + ix.KeyEnv + " or the Status page)"}
	}
	st := c.status(ctx, ix.Name)
	now := c.now()
	switch {
	case st.BadConfig && kind != KindCaps:
		return &Skipped{Indexer: ix.Title, State: StateBadConfig, Reason: st.LastError}
	case st.DisabledTill.After(now) && kind != KindCaps:
		return &Skipped{Indexer: ix.Title, State: StatePaused, Reason: st.LastError, Until: st.DisabledTill}
	}
	switch kind {
	case KindRSS, KindSearch:
		if ix.Limits.Queries == 0 {
			return nil
		}
		n, until := c.count(ctx, ix, queryKinds)
		if n >= ix.Limits.Queries {
			return &Skipped{Indexer: ix.Title, State: StateLimited, Until: until,
				Reason: fmt.Sprintf("%d of %d queries in %s", n, ix.Limits.Queries, window(ix))}
		}
		if auto && ix.Limits.Queries-n <= c.rssReserve(ix) {
			return &Skipped{Indexer: ix.Title, State: StateLimited, Until: until,
				Reason: fmt.Sprintf("the %d queries left in %s are kept for RSS", ix.Limits.Queries-n, window(ix))}
		}
	case KindGrab:
		if ix.Limits.Grabs == 0 {
			return nil
		}
		if n, until := c.count(ctx, ix, []string{KindGrab}); n >= ix.Limits.Grabs {
			return &Skipped{Indexer: ix.Title, State: StateLimited, Until: until,
				Reason: fmt.Sprintf("%d of %d grabs in %s", n, ix.Limits.Grabs, window(ix))}
		}
	}
	return nil
}

func window(ix Indexer) string {
	if ix.Limits.Window == time.Hour {
		return "the last hour"
	}
	return "the last 24h"
}

// wait spaces requests to one indexer; the caller holds g.mu until its
// request is done.
func (c *Client) wait(ctx context.Context, ix Indexer, g *gate) error {
	g.mu.Lock()
	if d := g.last.Add(ix.Limits.Spacing).Sub(c.now()); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			g.mu.Unlock()
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}

// failure is why a request failed: how the indexer is treated after it.
type failure struct {
	err       error
	badConfig bool          // the key or url is wrong: no retries until it changes
	min       time.Duration // pause at least this long
	exact     bool          // pause exactly min (the indexer said when)
}

func (f *failure) Error() string { return f.err.Error() }

func (f *failure) wrap(title string) *failure {
	f.err = fmt.Errorf("%s: %w", title, f.err)
	return f
}
func (f *failure) Unwrap() error { return f.err }

// statusFailure classifies an HTTP status without a Newznab error body.
func statusFailure(resp *http.Response, err error) *failure {
	f := &failure{err: err}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		f.badConfig = true
	case http.StatusTooManyRequests:
		f.min = limitPause
		if s, perr := strconv.Atoi(resp.Header.Get("Retry-After")); perr == nil && s > 0 {
			f.min, f.exact = time.Duration(s)*time.Second, true
		} else if t, perr := http.ParseTime(resp.Header.Get("Retry-After")); perr == nil && t.After(time.Now()) {
			f.min, f.exact = time.Until(t), true
		}
	}
	return f
}

// newznabFailure classifies a Newznab error document (NewznabRssParser).
func newznabFailure(code int, desc string) *failure {
	f := &failure{err: fmt.Errorf("newznab error %d: %s", code, desc)}
	switch {
	case code >= 100 && code <= 199:
		f.badConfig = true
	case strings.EqualFold(desc, "Request limit reached"), code == 429:
		f.min = limitPause
	}
	return f
}

// record logs a finished request and moves the backoff (Prowlarr's
// RecordSuccess and RecordFailure). Grabs are counted but do not pause.
func (c *Client) record(ctx context.Context, ix Indexer, kind string, start time.Time, err error) {
	now := c.now()
	if c.Requests != nil {
		r := store.IndexerRequest{Indexer: ix.Name, Kind: kind, At: start, OK: err == nil, MS: now.Sub(start).Milliseconds()}
		if err != nil {
			r.Error = err.Error()
		}
		if rerr := c.Requests.RecordIndexerRequest(context.WithoutCancel(ctx), r); rerr != nil {
			slog.Warn("indexer request not recorded", "indexer", ix.Name, "err", rerr)
		}
	}
	requestsTotal.Add(1)
	if err != nil {
		failuresTotal.Add(1)
	}
	if errors.Is(err, context.Canceled) || kind == KindGrab {
		return
	}
	c.updateStatus(ctx, ix.Name, func(st *status) {
		if err == nil {
			st.LastSuccess, st.BadConfig = now, false
			if st.Level > 0 {
				st.Level--
				st.DisabledTill = time.Time{}
			}
			return
		}
		st.LastError = strings.TrimPrefix(err.Error(), ix.Title+": ")
		var f *failure
		if !errors.As(err, &f) {
			f = &failure{err: err}
		}
		if f.badConfig {
			st.BadConfig = true
			return
		}
		escalate := st.Level > 0
		if st.Level == 0 {
			st.Level = 1
		}
		inGrace := now.Before(c.started.Add(startupGrace))
		if escalate && !inGrace {
			st.Level = min(st.Level+1, len(backoff)-1)
		}
		if f.min > 0 && !f.exact {
			for st.Level < len(backoff)-1 && backoff[st.Level] < f.min {
				st.Level++
			}
		}
		switch {
		case f.exact:
			st.DisabledTill = now.Add(f.min)
		default:
			st.DisabledTill = now.Add(backoff[st.Level])
			if inGrace && f.min == 0 {
				st.DisabledTill = minTime(st.DisabledTill, now.Add(backoff[2]))
			}
		}
		slog.Warn("indexer paused", "indexer", ix.Title, "until", st.DisabledTill, "err", err)
	})
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
