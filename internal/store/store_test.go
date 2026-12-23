package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenMigratesAndReopens(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ratatosk.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := s.DB.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal_mode = %q, %v", mode, err)
	}
	var fk int
	if err := s.DB.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign_keys = %d, %v", fk, err)
	}
	// the container has no writable temp dir: big statements failed with disk I/O error (6410)
	var temp int
	if err := s.DB.QueryRowContext(ctx, "PRAGMA temp_store").Scan(&temp); err != nil || temp != 2 {
		t.Errorf("temp_store = %d, %v; want 2 (memory)", temp, err)
	}
	for _, table := range []string{"items", "seasons", "episodes", "movie_meta", "files", "downloads", "history", "blocklist", "metadata_cache"} {
		var n int
		if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s missing", table)
		}
	}
	s.Close()

	s, err = Open(ctx, path) // already migrated: must be a no-op
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}

func TestSchemaConstraints(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exec := func(q string, args ...any) error { _, err := s.DB.ExecContext(ctx, q, args...); return err }

	const item = `INSERT INTO items (kind, series_type, tvdb_id, title, sort_title, profile, path, added_at, added_by)
		VALUES (?, ?, ?, 'T', 't', 'hd', ?, '2026-01-01T00:00:00Z', 'system')`
	if err := exec(item, "series", "standard", 1, "/a"); err != nil {
		t.Fatal(err)
	}
	if exec(item, "movie", "anime", nil, "/b") == nil {
		t.Error("movie with series_type accepted")
	}
	if exec(item, "series", "standard", 1, "/c") == nil {
		t.Error("duplicate tvdb_id accepted")
	}
	// series on TMDB keep TMDB's tvdb id, which TMDB may give two series
	const tmdbItem = `INSERT INTO items (kind, series_type, tvdb_id, tmdb_id, provider, title, sort_title, profile, path, added_at, added_by)
		VALUES ('series', 'standard', 1, ?, 'tmdb', 'T', 't', 'hd', ?, '2026-01-01T00:00:00Z', 'system')`
	if err := exec(tmdbItem, 10, "/d"); err != nil {
		t.Errorf("tmdb series sharing a tvdb id: %v", err)
	}
	if exec(tmdbItem, 10, "/e") == nil {
		t.Error("duplicate tmdb_id of series accepted")
	}
	if exec(`INSERT INTO episodes (item_id, season, number, monitored) VALUES (1, 1, 1, 1)`) == nil {
		t.Error("episode without season row accepted")
	}
	if err := exec(`INSERT INTO seasons (item_id, number, monitored) VALUES (1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO episodes (item_id, season, number, monitored) VALUES (1, 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`DELETE FROM items WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	var n int
	s.DB.QueryRowContext(ctx, `SELECT count(*) FROM episodes`).Scan(&n)
	if n != 0 {
		t.Errorf("episodes not cascaded: %d left", n)
	}
}

func TestSecrets(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	k1, err := st.SessionKey(ctx)
	if err != nil || len(k1) != 32 {
		t.Fatalf("key %d bytes, %v", len(k1), err)
	}
	if k2, _ := st.SessionKey(ctx); string(k2) != string(k1) {
		t.Error("session key changed")
	}
	if v, err := st.Secret(ctx, "admin"); v != "" || err != nil {
		t.Errorf("unset secret: %q %v", v, err)
	}
	st.SetSecret(ctx, "admin", "a")
	st.SetSecret(ctx, "admin", "b")
	if v, _ := st.Secret(ctx, "admin"); v != "b" {
		t.Errorf("secret %q", v)
	}
	st.SetSecret(ctx, "admin", "")
	if v, _ := st.Secret(ctx, "admin"); v != "" {
		t.Errorf("deleted secret %q", v)
	}
}

func TestState(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, err := s.State(ctx, "job/wanted/last"); v != "" || err != nil {
		t.Fatalf("unset: %q %v", v, err)
	}
	for _, want := range []string{"a", "b"} {
		if err := s.SetState(ctx, "job/wanted/last", want); err != nil {
			t.Fatal(err)
		}
		if v, err := s.State(ctx, "job/wanted/last"); v != want || err != nil {
			t.Errorf("got %q %v, want %q", v, err, want)
		}
	}
}

func TestIndexerRequests(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	for _, r := range []IndexerRequest{
		{Indexer: "main", Kind: "rss", At: now.Add(-8 * 24 * time.Hour), OK: true},
		{Indexer: "main", Kind: "rss", At: now.Add(-2 * time.Hour), OK: true},
		{Indexer: "main", Kind: "search", At: now.Add(-30 * time.Minute), Error: "boom"},
		{Indexer: "main", Kind: "grab", At: now.Add(-10 * time.Minute), OK: true},
		{Indexer: "backup", Kind: "rss", At: now, OK: true},
	} {
		if err := s.RecordIndexerRequest(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	n, oldest, err := s.IndexerRequests(ctx, "main", []string{"rss", "search"}, now.Add(-24*time.Hour))
	if err != nil || n != 2 || !oldest.Equal(now.Add(-2*time.Hour)) {
		t.Errorf("queries: %d %v %v", n, oldest, err)
	}
	if n, _, _ := s.IndexerRequests(ctx, "main", []string{"grab"}, now.Add(-time.Hour)); n != 1 {
		t.Errorf("grabs: %d", n)
	}
	var all int
	s.DB.QueryRow(`SELECT count(*) FROM indexer_requests`).Scan(&all)
	if all != 4 {
		t.Errorf("not pruned after 7 days: %d rows", all)
	}
	if n, oldest, err := s.IndexerRequests(ctx, "none", []string{"rss"}, now.Add(-time.Hour)); n != 0 || !oldest.IsZero() || err != nil {
		t.Errorf("none: %d %v %v", n, oldest, err)
	}
	// within one second: a request on the second is before one half a second later
	sec := now.Truncate(time.Second)
	s.RecordIndexerRequest(ctx, IndexerRequest{Indexer: "sub", Kind: "rss", At: sec, OK: true})
	if n, _, _ := s.IndexerRequests(ctx, "sub", []string{"rss"}, sec.Add(500*time.Millisecond)); n != 0 {
		t.Errorf("sub-second order: %d", n)
	}
}
