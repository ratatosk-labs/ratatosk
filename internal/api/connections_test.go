package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/config"
	"ratatosk/internal/indexer"
	"ratatosk/internal/scheduler"
)

// With a yggdrasil server, the Status page shows one connection for TMDB and
// TheTVDB, named after what it serves and checked with one call; secrets are
// a list, never null (the page went blank on null).
func TestConnectionsYggdrasil(t *testing.T) {
	cfg := &config.Config{Metadata: config.Metadata{URL: "http://yggdrasil:8080"}}
	cfg.Secrets.Env = map[string]bool{}
	calls := 0
	st, stErr := &metadata.Status{TMDB: true, TVDB: true}, error(nil)
	s := &Server{Config: func() *config.Config { return cfg }, Search: &scheduler.Searcher{Indexer: &indexer.Client{}},
		Yggdrasil: func(context.Context) (*metadata.Status, error) { calls++; return st, stErr }}

	cs := s.Connections(context.Background())
	b, _ := json.Marshal(cs)
	if strings.Contains(string(b), `"secrets":null`) {
		t.Errorf("null secrets: %s", b)
	}
	if len(cs) != 1 || cs[0].Name != "yggdrasil (tmdb & tvdb)" || !cs[0].OK || calls != 1 {
		t.Errorf("connections %s, %d calls", b, calls)
	}

	// TheTVDB off on the server; orange, not red
	st = &metadata.Status{TMDB: true, TMDBError: "401 Unauthorized"}
	if c := s.Connections(context.Background())[0]; c.Name != "yggdrasil (tmdb)" || c.OK || !c.Degraded || c.Error != "upstream failing: tmdb: 401 Unauthorized" || s.conns.level != "degraded" {
		t.Errorf("failing key: %+v", c)
	}
	stErr = errors.New("connection refused")
	if c := s.Connections(context.Background())[0]; c.OK || c.Degraded || c.Error != "connection refused" || s.conns.level != "down" {
		t.Errorf("server down: %+v", c)
	}
}
