package secrets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ratatosk/internal/config"
	"ratatosk/internal/library"
	"ratatosk/internal/store"
)

var admin = library.Actor{ID: "a", Name: "ada"}

func TestServiceSecrets(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	min, _ := os.ReadFile("../../testdata/config/valid/minimal.yaml")
	path := filepath.Join(dir, "ratatosk.yaml")
	os.WriteFile(path, min, 0o600)
	env := map[string]string{config.EnvOIDCClientSecret: "o", "RATATOSK_CLIENT_SAB_API_KEY": "from-env"} // no indexer key
	key := []byte("0123456789abcdef0123456789abcdef")
	start := func(key []byte) (*Manager, *config.Current) {
		m, err := New(ctx, st, key)
		if err != nil {
			t.Fatal(err)
		}
		cur, err := config.NewCurrent(path, func(k string) string { return env[k] }, nil, m.Overlay)
		if err != nil {
			t.Fatal(err)
		}
		m.Cur = cur
		return m, cur
	}
	m, cur := start(key)
	main := cur.Get().ServiceSecrets()[0]
	if Source(cur.Get(), main) != "" {
		t.Fatal("indexer key not missing")
	}

	// set: in use at once, encrypted at rest, history without the value
	if err := m.Set(ctx, admin, config.IndexerEnv("main"), " pk-123 "); err != nil {
		t.Fatal(err)
	}
	if c := cur.Get(); c.Secrets.Indexers["main"] != "pk-123" || Source(c, main) != "ui" {
		t.Errorf("after set: %q %q", c.Secrets.Indexers["main"], Source(c, main))
	}
	var stored, hist string
	st.DB.QueryRow(`SELECT value FROM auth_secrets WHERE name = ?`, prefix+config.IndexerEnv("main")).Scan(&stored)
	st.DB.QueryRow(`SELECT data_json FROM history WHERE action = 'secret.set'`).Scan(&hist)
	if stored == "" || strings.Contains(stored, "pk-123") || strings.Contains(hist, "pk-123") || !strings.Contains(hist, config.IndexerEnv("main")) {
		t.Errorf("stored %q, history %q", stored, hist)
	}

	// declared or unknown: refused
	if err := m.Set(ctx, admin, "RATATOSK_CLIENT_SAB_API_KEY", "x"); !errors.Is(err, ErrDeclared) {
		t.Errorf("env-set secret: %v", err)
	}
	if err := m.Set(ctx, admin, "RATATOSK_CLIENT_NOPE_API_KEY", "x"); !errors.Is(err, ErrUnknown) {
		t.Errorf("unknown secret: %v", err)
	}
	if cur.Get().Secrets.Clients["sab"].APIKey != "from-env" {
		t.Error("env secret replaced")
	}

	// a restart reads it back; another session key cannot
	_, cur = start(key)
	if cur.Get().Secrets.Indexers["main"] != "pk-123" {
		t.Errorf("after restart %q", cur.Get().Secrets.Indexers["main"])
	}
	_, other := start([]byte("another session key, 32 bytes!!!"))
	if other.Get().Secrets.Indexers["main"] != "" {
		t.Error("decrypted with another session key")
	}

	// removed
	m, cur = start(key)
	if err := m.Set(ctx, admin, config.IndexerEnv("main"), ""); err != nil {
		t.Fatal(err)
	}
	if cur.Get().Secrets.Indexers["main"] != "" {
		t.Error("not removed")
	}
	if v, _ := st.Secret(ctx, prefix+config.IndexerEnv("main")); v != "" {
		t.Errorf("still stored: %q", v)
	}
}
