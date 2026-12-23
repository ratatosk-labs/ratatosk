package indexer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ratatosk/internal/store"
)

type memRequests struct {
	mu sync.Mutex
	rs []store.IndexerRequest
}

func (m *memRequests) RecordIndexerRequest(_ context.Context, r store.IndexerRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rs = append(m.rs, r)
	return nil
}

func (m *memRequests) IndexerRequests(_ context.Context, name string, kinds []string, since time.Time) (int, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int
	var oldest time.Time
	for _, r := range m.rs {
		if r.Indexer == name && !r.At.Before(since) && slices.Contains(kinds, r.Kind) {
			if n++; oldest.IsZero() || r.At.Before(oldest) {
				oldest = r.At
			}
		}
	}
	return n, oldest, nil
}

// fakeIndexer is a Newznab endpoint; answer decides each feed request.
func fakeIndexer(t *testing.T, answer func(w http.ResponseWriter, r *http.Request) bool) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("apikey") != "k":
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `<error code="100" description="Incorrect user credentials"/>`)
		case answer != nil && answer(w, r):
		case q.Get("t") == "caps":
			fmt.Fprint(w, caps)
		case r.URL.Path == "/getnzb":
			fmt.Fprint(w, "nzb")
		default:
			fmt.Fprint(w, feed(item(1, time.Now())))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func testClient(srv *httptest.Server, clk *clock, ixs ...Indexer) (*Client, *memRequests) {
	reqs := &memRequests{}
	c := &Client{HTTP: srv.Client(), Key: func(string) string { return "k" }, State: memState{}, Requests: reqs,
		List: func() []Indexer { return ixs }, Now: clk.now, RSSInterval: func() time.Duration { return 15 * time.Minute }}
	return c, reqs
}

var q = Query{Type: "movie", TmdbID: 1, ImdbID: "tt0133093", Year: 1999, Titles: []string{"M"}}

// Failures back off: 1m after the first, escalating after
// the startup grace, cleared step by step by successes.
func TestBackoff(t *testing.T) {
	fail := true
	srv := fakeIndexer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if fail && r.URL.Query().Get("t") != "caps" {
			http.Error(w, "down", http.StatusBadGateway)
			return true
		}
		return false
	})
	clk := &clock{time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	ix := Indexer{Name: "main", Title: "Main", URL: srv.URL + "/api", Limits: Limits{Window: 24 * time.Hour}}
	c, _ := testClient(srv, clk, ix)
	ctx := context.Background()
	if _, err := c.Search(ctx, ix, q, false); err == nil || IsSkipped(err) {
		t.Fatalf("first failure: %v", err)
	}
	if _, err := c.Search(ctx, ix, q, false); !IsSkipped(err) || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("while paused: %v", err)
	}
	if st := c.Statuses(ctx)[0]; st.State != StatePaused || !st.Until.Equal(clk.t.Add(time.Minute)) {
		t.Errorf("status %+v", st)
	}
	clk.t = clk.t.Add(20 * time.Minute) // past the grace: the next failure escalates to 5m
	c.Search(ctx, ix, q, false)
	if st := c.status(ctx, "main"); st.Level != 2 || !st.DisabledTill.Equal(clk.t.Add(5*time.Minute)) {
		t.Errorf("escalated %+v", st)
	}
	clk.t = clk.t.Add(5 * time.Minute)
	fail = false
	if _, err := c.Search(ctx, ix, q, false); err != nil {
		t.Fatal(err)
	}
	if st := c.status(ctx, "main"); st.Level != 1 || !st.DisabledTill.IsZero() {
		t.Errorf("after a success %+v", st)
	}
}

// A 429 is paused for exactly its Retry-After; "Request limit reached" an hour.
func TestRateLimited(t *testing.T) {
	mode := "retry-after"
	srv := fakeIndexer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("t") == "caps" {
			return false
		}
		if mode == "retry-after" {
			w.Header().Set("Retry-After", "600")
			w.WriteHeader(http.StatusTooManyRequests)
			return true
		}
		fmt.Fprint(w, `<error code="500" description="Request limit reached"/>`)
		return true
	})
	clk := &clock{time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	ix := Indexer{Name: "backup", Title: "Backup", URL: srv.URL + "/api", Limits: Limits{Window: 24 * time.Hour}}
	c, _ := testClient(srv, clk, ix)
	ctx := context.Background()
	c.Search(ctx, ix, q, false)
	if st := c.status(ctx, "backup"); !st.DisabledTill.Equal(clk.t.Add(10 * time.Minute)) {
		t.Errorf("retry-after: %+v", st)
	}
	clk.t, mode = clk.t.Add(11*time.Minute), "newznab"
	c.Search(ctx, ix, q, false)
	if st := c.status(ctx, "backup"); !st.DisabledTill.Equal(clk.t.Add(time.Hour)) {
		t.Errorf("request limit reached: %+v", st)
	}
}

// A refused key is bad config until the key changes (a reload or Retry now).
func TestBadKey(t *testing.T) {
	srv := fakeIndexer(t, nil)
	clk := &clock{time.Now().UTC()}
	ix := Indexer{Name: "main", Title: "Main", URL: srv.URL + "/api", Limits: Limits{Window: 24 * time.Hour}}
	c, _ := testClient(srv, clk, ix)
	key := "wrong"
	c.Key = func(string) string { return key }
	ctx := context.Background()
	c.Reloaded(ctx)
	if _, err := c.Search(ctx, ix, q, false); err == nil || !strings.Contains(err.Error(), "Incorrect user credentials") || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("bad key: %v", err)
	}
	if st := c.Statuses(ctx)[0]; st.State != StateBadConfig {
		t.Fatalf("status %+v", st)
	}
	key = "k"
	c.Reloaded(ctx)
	if st := c.Statuses(ctx)[0]; st.State != StateOK {
		t.Errorf("after a new key %+v", st)
	}
	c.Key = func(string) string { return "" }
	if st := c.Statuses(ctx)[0]; st.State != StateNotSetUp || !IsSkipped(func() error { _, err := c.Search(ctx, ix, q, false); return err }()) {
		t.Errorf("no key %+v", st)
	}
}

// At its query limit an indexer is limited; automatic searches leave the
// queries RSS needs, RSS and interactive searches may use them.
func TestQueryLimits(t *testing.T) {
	srv := fakeIndexer(t, nil)
	clk := &clock{time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	// 1h window, RSS every 15m: a reserve of 4
	ix := Indexer{Name: "main", Title: "Main", URL: srv.URL + "/api", Limits: Limits{Queries: 6, Window: time.Hour}}
	c, reqs := testClient(srv, clk, ix)
	ctx := context.Background()
	for i := range 2 {
		if _, err := c.Search(ctx, ix, q, true); err != nil {
			t.Fatalf("auto %d: %v", i, err)
		}
	}
	if _, err := c.Search(ctx, ix, q, true); !IsSkipped(err) || !strings.Contains(err.Error(), "kept for RSS") {
		t.Fatalf("auto in the reserve: %v", err)
	}
	for range 3 {
		if _, _, err := c.Recent(ctx, ix); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Search(ctx, ix, q, false); err != nil {
		t.Fatalf("interactive: %v", err)
	}
	if _, _, err := c.Recent(ctx, ix); !IsSkipped(err) || !strings.Contains(err.Error(), "6 of 6 queries") {
		t.Fatalf("at the limit: %v", err)
	}
	st := c.Statuses(ctx)[0]
	if st.State != StateLimited || st.Queries != 6 || !st.Until.Equal(reqs.rs[1].At.Add(time.Hour)) {
		t.Errorf("status %+v", st)
	}
	clk.t = clk.t.Add(61 * time.Minute)
	if _, _, err := c.Recent(ctx, ix); err != nil {
		t.Errorf("after the window: %v", err)
	}
}

// Downloads add the key back, count against the grab limit and say when an
// indexer is at it, so the grab moves on to another release.
func TestDownload(t *testing.T) {
	srv := fakeIndexer(t, nil)
	clk := &clock{time.Now().UTC()}
	ix := Indexer{Name: "main", Title: "Main", URL: srv.URL + "/api", Limits: Limits{Grabs: 1, Window: 24 * time.Hour}}
	c, _ := testClient(srv, clk, ix)
	ctx := context.Background()
	get := func(ctx context.Context, u string) ([]byte, error) {
		resp, err := srv.Client().Get(u)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("%s", resp.Status)
		}
		return []byte("ok"), nil
	}
	rel := Release{Indexer: "Main", DownloadURL: srv.URL + "/getnzb?id=1&apikey=" + KeyMark}
	if _, err := c.Download(ctx, rel, get); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Download(ctx, rel, get); !IsSkipped(err) || !strings.Contains(err.Error(), "1 of 1 grabs") {
		t.Fatalf("over the grab limit: %v", err)
	}
	if _, err := c.Download(ctx, Release{Indexer: "Gone"}, get); err == nil {
		t.Error("a release from an indexer no longer configured")
	}
}

// A request cancelled by its caller (a stopped search, a shutdown) says
// nothing about the indexer: no backoff.
func TestCancelledNoBackoff(t *testing.T) {
	block := make(chan struct{})
	srv := fakeIndexer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("t") != "caps" {
			<-block
			return true
		}
		return false
	})
	defer close(block)
	clk := &clock{time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	ix := Indexer{Name: "main", Title: "Main", URL: srv.URL + "/api", Limits: Limits{Window: 24 * time.Hour}}
	c, _ := testClient(srv, clk, ix)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := c.Search(ctx, ix, q, false); err == nil {
		t.Fatal("no error")
	}
	if st := c.status(context.Background(), "main"); st.Level != 0 || !st.DisabledTill.IsZero() {
		t.Errorf("backed off after a cancel: %+v", st)
	}
}

func TestRedact(t *testing.T) {
	key := "a+b/c"
	err := redact(fmt.Errorf("get: %w", &url.Error{Op: "Get", URL: "http://x/api?apikey=" + url.QueryEscape(key), Err: context.Canceled}), key)
	if strings.Contains(err.Error(), "a+b") || strings.Contains(err.Error(), url.QueryEscape(key)) || !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}
