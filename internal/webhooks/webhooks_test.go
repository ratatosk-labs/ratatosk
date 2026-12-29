package webhooks

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ratatosk/internal/library"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

var ada = library.Actor{ID: "ada", Name: "Ada"}

type receiver struct {
	*httptest.Server
	mu   sync.Mutex
	got  []map[string]any
	fail bool
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.fail {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		b, _ := io.ReadAll(req.Body)
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil || req.Header.Get("Content-Type") != "application/json" {
			t.Errorf("body %s", b)
		}
		r.got = append(r.got, m)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) take() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	got := r.got
	r.got = nil
	return got
}

type env struct {
	t   *testing.T
	ctx context.Context
	st  *store.Store
	m   *Manager
	now time.Time
}

func newEnv(t *testing.T) *env {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m, err := New(st, make([]byte, 32), http.DefaultClient, "test")
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, ctx: ctx, st: st, m: m, now: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)}
	m.now = func() time.Time { return e.now }
	return e
}

func (e *env) item(kind, path string) int64 {
	e.t.Helper()
	id, err := e.st.Q.InsertItem(e.ctx, db.InsertItemParams{Kind: kind, Title: "T " + kind, Path: path, Status: "ended",
		TvdbID: sql.NullInt64{Int64: 7, Valid: kind == "series"}, TmdbID: sql.NullInt64{Int64: 603, Valid: true},
		Monitored: true, Profile: "p", AddedAt: "2026-12-28T00:00:00Z", MetadataJson: "{}", Provider: "tmdb"})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) row(action string, item int64, data map[string]any) {
	e.t.Helper()
	b, _ := json.Marshal(data)
	if err := e.st.Q.InsertHistory(e.ctx, db.InsertHistoryParams{At: e.now.Format(time.RFC3339), Actor: "system", Action: action,
		ItemID: sql.NullInt64{Int64: item, Valid: item != 0}, FileID: sql.NullInt64{Int64: 9, Valid: true}, DataJson: string(b)}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) deliver() {
	e.t.Helper()
	if err := e.m.Deliver(e.ctx); err != nil {
		e.t.Fatal(err)
	}
}

func dig(m map[string]any, keys ...string) any {
	var v any = m
	for _, k := range keys {
		mm, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = mm[k]
	}
	return v
}

// The events carry what a Sonarr/Radarr webhook receiver reads.
func TestEvents(t *testing.T) {
	e := newEnv(t)
	rcv := newReceiver(t)
	show, movie := e.item("series", "/media/tv/Show"), e.item("movie", "/media/movies/Film (1999)")
	e.row("file.recorded", show, map[string]any{"path": "early.mkv"}) // before the webhook: never sent
	if _, err := e.m.Create(e.ctx, ada, Input{Name: "app", URL: rcv.URL + "/webhooks/secret", Events: Triggers}); err != nil {
		t.Fatal(err)
	}
	e.row("download.imported", show, map[string]any{"path": "Season 01/S01E01.mkv"})
	e.row("file.removed", show, map[string]any{"path": "Season 01/old.mkv", "reason": "upgrade"}) // told by the upgrade below
	e.row("download.imported", movie, map[string]any{"path": "Film.mkv", "replaced": []string{"Film.old.mkv"}})
	e.row("file.renamed", show, map[string]any{"from": "Season 01/a.mkv", "to": "Season 01/b.mkv"})
	e.row("file.removed", movie, map[string]any{"path": "Film.mkv", "reason": "deleted by Ada"})
	e.row("file.recorded", show, map[string]any{"path": "found.mkv"}) // a disk scan: no event
	e.row("series.deleted", 99, map[string]any{"title": "Gone", "path": "/media/tv/Gone", "deleteFiles": true})
	e.row("movie.deleted", 98, map[string]any{"title": "Kept", "path": "/media/movies/Kept", "deleteFiles": false})
	e.deliver()

	got := rcv.take()
	types := []string{}
	for _, g := range got {
		types = append(types, g["eventType"].(string))
	}
	if strings.Join(types, " ") != "Download Download Rename MovieFileDelete SeriesDelete MovieDelete" {
		t.Fatalf("events %v", types)
	}
	if dig(got[0], "series", "path") != "/media/tv/Show" || dig(got[0], "episodeFile", "path") != "/media/tv/Show/Season 01/S01E01.mkv" || got[0]["isUpgrade"] != false {
		t.Errorf("import %v", got[0])
	}
	if dig(got[1], "movie", "folderPath") != "/media/movies/Film (1999)" || dig(got[1], "movieFile", "path") != "/media/movies/Film (1999)/Film.mkv" ||
		got[1]["isUpgrade"] != true || dig(got[1]["deletedFiles"].([]any)[0].(map[string]any), "path") != "/media/movies/Film (1999)/Film.old.mkv" {
		t.Errorf("upgrade %v", got[1])
	}
	if r := got[2]["renamedEpisodeFiles"].([]any)[0].(map[string]any); r["path"] != "/media/tv/Show/Season 01/b.mkv" || r["previousPath"] != "/media/tv/Show/Season 01/a.mkv" {
		t.Errorf("rename %v", got[2])
	}
	if dig(got[3], "movieFile", "path") != "/media/movies/Film (1999)/Film.mkv" || got[3]["deleteReason"] != "manual" {
		t.Errorf("file delete %v", got[3])
	}
	if dig(got[4], "series", "path") != "/media/tv/Gone" || got[4]["deletedFiles"] != true || got[5]["deletedFiles"] != false {
		t.Errorf("deletes %v %v", got[4], got[5])
	}

	e.deliver()
	if again := rcv.take(); len(again) != 0 {
		t.Errorf("sent again: %v", again)
	}
}

func TestTriggersAndFailures(t *testing.T) {
	e := newEnv(t)
	rcv := newReceiver(t)
	show := e.item("series", "/media/tv/Show")
	id, err := e.m.Create(e.ctx, ada, Input{Name: "imports", URL: rcv.URL, Events: []string{OnImport}})
	if err != nil {
		t.Fatal(err)
	}
	e.row("file.renamed", show, map[string]any{"from": "a.mkv", "to": "b.mkv"})
	e.row("download.imported", show, map[string]any{"path": "c.mkv"})
	rcv.mu.Lock()
	rcv.fail = true
	rcv.mu.Unlock()
	e.deliver()
	hooks, _ := e.m.List(e.ctx)
	if len(rcv.take()) != 0 || hooks[0].LastError == "" || hooks[0].RetryAt == "" {
		t.Fatalf("a failure is not shown: %+v", hooks[0])
	}
	if strings.Contains(hooks[0].LastError, rcv.URL) || hooks[0].Site != rcv.URL {
		t.Errorf("the URL shows: %+v", hooks[0])
	}
	rcv.mu.Lock()
	rcv.fail = false
	rcv.mu.Unlock()
	e.deliver() // still backing off
	if len(rcv.take()) != 0 {
		t.Error("sent during the backoff")
	}
	e.now = e.now.Add(2 * time.Minute)
	e.deliver()
	if got := rcv.take(); len(got) != 1 || dig(got[0], "episodeFile", "path") != "/media/tv/Show/c.mkv" {
		t.Errorf("after the backoff, only the import: %v", got)
	}

	// rows older than a day are dropped, not sent late
	e.row("download.imported", show, map[string]any{"path": "d.mkv"})
	e.now = e.now.Add(25 * time.Hour)
	e.deliver()
	if got := rcv.take(); len(got) != 0 {
		t.Errorf("an old row was sent: %v", got)
	}

	// an edit keeps the URL when none is given
	if err := e.m.Update(e.ctx, ada, id, Input{Name: "all", Events: Triggers}); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Test(e.ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	if got := rcv.take(); len(got) != 1 || got[0]["eventType"] != "Test" {
		t.Errorf("test %v", got)
	}
	if err := e.m.Delete(e.ctx, ada, id); err != nil {
		t.Fatal(err)
	}
	if hooks, _ := e.m.List(e.ctx); len(hooks) != 0 {
		t.Error("not deleted")
	}
}

func TestChecks(t *testing.T) {
	e := newEnv(t)
	for _, in := range []Input{
		{Name: "", URL: "http://x", Events: Triggers},
		{Name: "a", URL: "ftp://x", Events: Triggers},
		{Name: "a", URL: "http://x", Events: nil},
		{Name: "a", URL: "http://x", Events: []string{"grab"}},
	} {
		if _, err := e.m.Create(e.ctx, ada, in); err == nil {
			t.Errorf("accepted %+v", in)
		}
	}
	if _, err := e.m.Create(e.ctx, ada, Input{Name: "a", URL: "http://x", Events: Triggers}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Create(e.ctx, ada, Input{Name: "a", URL: "http://y", Events: Triggers}); err != ErrName {
		t.Errorf("a second webhook named a: %v", err)
	}
	var stored string
	e.st.DB.QueryRow(`SELECT url FROM webhooks`).Scan(&stored)
	if strings.Contains(stored, "http") {
		t.Error("the URL is stored in the clear")
	}
}

// Run sends a committed row at once, not at its next 5 s round.
func TestRunWakes(t *testing.T) {
	e := newEnv(t)
	rcv := newReceiver(t)
	show := e.item("series", "/media/tv/Show")
	if _, err := e.m.Create(e.ctx, ada, Input{Name: "app", URL: rcv.URL, Events: Triggers}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { e.m.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	if err := e.st.InsertHistory(e.ctx, db.InsertHistoryParams{At: e.now.Format(time.RFC3339), Actor: "system",
		Action: "download.imported", ItemID: sql.NullInt64{Int64: show, Valid: true}, FileID: sql.NullInt64{Int64: 9, Valid: true},
		DataJson: `{"path": "Season 01/S01E01.mkv"}`}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		rcv.mu.Lock()
		n := len(rcv.got)
		rcv.mu.Unlock()
		if n > 0 {
			return
		}
	}
	t.Fatal("not delivered within 2 s")
}
