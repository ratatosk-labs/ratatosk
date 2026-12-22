package api

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// Without indexers and clients ratatosk manages the library only: the UI is
// told searching is off, and everything that would search or grab is refused.
func TestLibraryOnly(t *testing.T) {
	e := newEnv(t)
	cfg := *e.cfg
	cfg.Indexers.List, cfg.Clients, cfg.Paths.Downloads = nil, nil, ""
	e.cfg = &cfg
	id := e.addSeries()

	var me struct {
		Downloads bool `json:"downloads"`
	}
	e.ok("GET", "/api/me", nil, &me)
	if me.Downloads {
		t.Error("/api/me says searching is on without indexers")
	}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/search", map[string]any{"itemId": id}},
		{"POST", "/api/search/interactive", map[string]any{"itemId": id}},
		{"POST", "/api/search/grab", map[string]any{"key": "x"}},
		{"POST", "/api/items/bulk", map[string]any{"ids": []int64{id}, "search": true}},
	} {
		if code := e.do("admin", c.method, c.path, c.body, nil); code != http.StatusConflict {
			t.Errorf("%s %s: %d, want 409", c.method, c.path, code)
		}
	}
	// the jobs that read indexers do nothing, without failing
	if err := e.srv.Search.Wanted(context.Background()); err != nil {
		t.Errorf("wanted job: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.srv.Search.Redownload(ctx, id, nil); err != nil {
		t.Errorf("redownload: %v", err)
	}
}
