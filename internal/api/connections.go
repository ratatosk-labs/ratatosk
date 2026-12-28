package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"ratatosk/internal/auth"
	"ratatosk/internal/config"
	"ratatosk/internal/indexer"
	"ratatosk/internal/scheduler"
	"ratatosk/internal/secrets"

	"github.com/ratatosk-labs/yggdrasil/metadata"
)

// conn is a service ratatosk talks to: does it answer, and where do its
// secrets come from.
type conn struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Missing bool   `json:"missing,omitempty"` // a secret is not set: not set up
	Off     bool   `json:"off,omitempty"`     // an optional service without its key (TheTVDB)
	// Degraded: it answers, but a service behind it fails (yggdrasil up, TMDB or TheTVDB not)
	Degraded bool          `json:"degraded,omitempty"`
	Error    string        `json:"error,omitempty"`
	Secrets  []secretState `json:"secrets"`
}

type secretState struct {
	Name   string `json:"name"` // its variable
	Label  string `json:"label"`
	Source string `json:"source"` // env, ui or "" (missing)
}

// conns caches the last check for the sidebar's Status dot.
type conns struct {
	mu    sync.Mutex
	level string // "", "missing" (a secret is not set), "degraded" (a service behind yggdrasil fails), "down" (a set-up service does not answer) or "disk" (low on space)
}

// Connections checks the metadata services and every client; one without its
// secrets is not asked. The worst result, the indexers' included, or low disk
// space is kept for the activity poll.
func (s *Server) Connections(ctx context.Context) []conn {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cfg := s.Config()
	byService := map[string]*conn{"tmdb": {Name: "tmdb", Secrets: []secretState{}},
		"tvdb": {Name: "tvdb", Secrets: []secretState{}}, "yggdrasil": {Name: "yggdrasil", Secrets: []secretState{}}}
	order := []string{"tmdb", "tvdb"}
	ygg := cfg.Metadata.URL != "" // TMDB and TheTVDB through yggdrasil: its status is what is checked
	if ygg {
		order = []string{"yggdrasil"}
	}
	for _, c := range cfg.Clients {
		byService[c.Name] = &conn{Name: c.Name, Secrets: []secretState{}}
		order = append(order, c.Name)
	}
	for _, sec := range cfg.ServiceSecrets() {
		c := byService[sec.Service]
		if c == nil { // an indexer's: in the Indexers table
			continue
		}
		src := secrets.Source(cfg, sec)
		c.Secrets = append(c.Secrets, secretState{sec.Name, sec.Label, src})
		switch {
		case src == "" && sec.Optional:
			c.Off = c.Off || sec.Label == "API key"
		case src == "":
			c.Missing = true
			c.Error = "not set up: secret missing"
		}
	}
	answers := s.clientItems(ctx, cfg)
	check := func(c *conn, err error) {
		if !c.Missing {
			c.OK = err == nil
			if err != nil {
				c.Error = err.Error()
			}
		}
	}
	for i, c := range cfg.Clients {
		check(byService[c.Name], answers[i].err)
	}
	switch {
	case ygg && s.Yggdrasil != nil:
		st, err := s.Yggdrasil(ctx)
		yggdrasilConn(byService["yggdrasil"], st, err)
	case !ygg:
		if c := byService["tmdb"]; !c.Missing && s.TMDBCheck != nil {
			check(c, s.TMDBCheck(ctx))
		}
		if c := byService["tvdb"]; c.Off {
			c.Error = "off: series use TMDB (set " + config.EnvTVDBAPIKey + " to offer TheTVDB)"
		} else if s.TVDBCheck != nil {
			check(c, s.TVDBCheck(ctx))
		}
	}
	out, level := []conn{}, ""
	for _, name := range order {
		c := byService[name]
		switch {
		case c.Off:
		case c.Degraded:
			if level == "" {
				level = "degraded"
			}
		case !c.OK && !c.Missing:
			level = "down" // red wins
		case c.Missing && level == "":
			level = "missing"
		}
		out = append(out, *c)
	}
	for _, ix := range s.Search.Indexer.Statuses(ctx) {
		switch ix.State {
		case indexer.StateBadConfig:
			level = "down"
		case indexer.StatePaused:
			if level == "" || level == "missing" {
				level = "degraded"
			}
		case indexer.StateNotSetUp:
			if level == "" {
				level = "missing"
			}
		}
	}
	if level == "" && slices.ContainsFunc(Disks(cfg), func(d disk) bool { return d.Low }) {
		level = "disk"
	}
	s.conns.mu.Lock()
	s.conns.level = level
	s.conns.mu.Unlock()
	return out
}

func (s *Server) connLevel() string {
	s.conns.mu.Lock()
	defer s.conns.mu.Unlock()
	return s.conns.level
}

// status reports jobs, the connections and free disk space.
func (s *Server) status(r *http.Request, _ auth.User) (any, error) {
	return map[string]any{"version": s.Version, "jobs": scheduler.Statuses(), "connections": s.Connections(r.Context()), "disks": Disks(s.Config()), "apiKey": s.apiKeySource()}, nil
}

// setSecret sets ("" removes) a service secret its variable leaves unset,
// then checks the connections again.
func (s *Server) setSecret(r *http.Request, u auth.User) (any, error) {
	var req struct {
		Value string `json:"value"`
	}
	if r.Method == http.MethodPut {
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if strings.TrimSpace(req.Value) == "" {
			return nil, bad("value is required")
		}
	}
	if err := s.Secrets.Set(r.Context(), actor(u), r.PathValue("name"), req.Value); err != nil {
		return nil, err
	}
	return s.Connections(r.Context()), nil
}

// indexerRow is an indexer on the Status page, with where its key comes from.
type indexerRow struct {
	indexer.Status
	Secret *secretState `json:"secret,omitempty"` // nil: it takes no key
}

// indexers reports every configured indexer.
func (s *Server) indexers(r *http.Request, _ auth.User) (any, error) {
	return s.indexerRows(r.Context()), nil
}

func (s *Server) indexerRows(ctx context.Context) []indexerRow {
	cfg := s.Config()
	keys := map[string]*secretState{}
	for _, sec := range cfg.ServiceSecrets() {
		if name, ok := strings.CutPrefix(sec.Service, config.IndexerService); ok {
			keys[name] = &secretState{sec.Name, sec.Label, secrets.Source(cfg, sec)}
		}
	}
	out := []indexerRow{}
	for _, st := range s.Search.Indexer.Statuses(ctx) {
		out = append(out, indexerRow{st, keys[st.Name]})
	}
	return out
}

// retryIndexer clears an indexer's pause and asks it again at once; how it
// answered shows in its row.
func (s *Server) retryIndexer(r *http.Request, _ auth.User) (any, error) {
	name := r.PathValue("name")
	if !slices.ContainsFunc(s.Search.Indexer.Indexers(), func(ix indexer.Indexer) bool { return ix.Name == name }) {
		return nil, &Error{http.StatusNotFound, "no indexer " + name}
	}
	s.Search.Indexer.Retry(r.Context(), name)
	return s.indexerRows(r.Context()), nil
}

// yggdrasilConn names the yggdrasil connection after the services it serves,
// "yggdrasil (tmdb & tvdb)". The server not answering is down; it answering
// while TMDB or TheTVDB fails behind it is degraded.
func yggdrasilConn(c *conn, st *metadata.Status, err error) {
	if err != nil {
		c.Name, c.Error = "yggdrasil (tmdb & tvdb)", err.Error()
		return
	}
	served := []string{"tmdb"}
	if st.TVDB {
		served = append(served, "tvdb")
	}
	c.Name = "yggdrasil (" + strings.Join(served, " & ") + ")"
	var errs []string
	switch {
	case !st.TMDB:
		errs = append(errs, "tmdb: the server has no key")
	case st.TMDBError != "":
		errs = append(errs, "tmdb: "+st.TMDBError)
	}
	if st.TVDBError != "" {
		errs = append(errs, "tvdb: "+st.TVDBError)
	}
	c.OK = len(errs) == 0
	if !c.OK {
		c.Degraded, c.Error = true, "upstream failing: "+strings.Join(errs, "; ")
	}
}
