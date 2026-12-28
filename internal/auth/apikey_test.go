package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ratatosk/internal/config"
)

// who answers with the request's user, as the middleware sets it.
func who(t *testing.T, a *Auth, key string) string {
	t.Helper()
	var got string
	h := a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, ok := FromContext(r.Context()); ok {
			got = u.Sub + "/" + string(u.Role)
			if u.Scope != "" {
				got += "/" + u.Scope
			}
		}
	}))
	req := httptest.NewRequest("GET", "/api/requests/options", nil)
	if key != "" {
		req.Header.Set(HeaderAPIKey, key)
	}
	h.ServeHTTP(httptest.NewRecorder(), req)
	return got
}

func keyConfig(mode string, env map[string]string) *config.Config {
	return &config.Config{Auth: config.Auth{Mode: mode},
		APIKeys: []config.APIKey{{Name: "silo", Scope: config.ScopeRequests}, {Name: "scan", Scope: config.ScopeRead}},
		Secrets: config.Secrets{APIKeys: env}}
}

func newKeyAuth(t *testing.T, st memStore, c *config.Config) *Auth {
	t.Helper()
	a, err := New(context.Background(), c, make([]byte, 32), st)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func source(t *testing.T, a *Auth, name string) string {
	t.Helper()
	keys, err := a.APIKeys(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.Name == name {
			return k.Source
		}
	}
	return "undeclared"
}

func TestAPIKeysMadeInUI(t *testing.T) {
	ctx := context.Background()
	st := memStore{AdminSecret: "x"}
	c := keyConfig(config.AuthLocal, nil)
	a := newKeyAuth(t, st, c)
	if source(t, a, "silo") != "" || who(t, a, "rtk_anything") != "" {
		t.Fatal("a key works before one was made")
	}
	silo, err := a.CreateAPIKey(ctx, "silo")
	if err != nil || !strings.HasPrefix(silo, "rtk_") {
		t.Fatalf("create: %q %v", silo, err)
	}
	if st[apiKeyPrefix+"silo"] != keyHash(silo) {
		t.Fatalf("stored %q: the hash only", st[apiKeyPrefix+"silo"])
	}
	scan, _ := a.CreateAPIKey(ctx, "scan")
	if got := who(t, a, silo); got != "api:silo/machine/requests" {
		t.Fatalf("silo key: %q", got)
	}
	if got := who(t, a, scan); got != "api:scan/machine/read" {
		t.Fatalf("scan key: %q", got)
	}
	if who(t, a, silo+"x") != "" || who(t, a, "") != "" {
		t.Error("a wrong or missing key signs in")
	}
	if b := newKeyAuth(t, st, c); who(t, b, silo) == "" || source(t, b, "silo") != "ui" {
		t.Error("the key does not survive a restart")
	}
	if _, err := a.CreateAPIKey(ctx, "other"); err != ErrKeyUnknown {
		t.Errorf("an undeclared key: %v", err)
	}

	again, _ := a.CreateAPIKey(ctx, "silo")
	if who(t, a, silo) != "" || who(t, a, again) == "" || who(t, a, scan) == "" {
		t.Error("recreating one key keeps its old secret, refuses the new one or ends another key")
	}
	if err := a.RemoveAPIKey(ctx, "silo"); err != nil || who(t, a, again) != "" || st[apiKeyPrefix+"silo"] != "" || who(t, a, scan) == "" {
		t.Errorf("remove: %v", err)
	}

	// a key left out of the config stops working at once (hot reload)
	a.UseConfig(func() *config.Config { return &config.Config{Auth: c.Auth} })
	if who(t, a, scan) != "" {
		t.Error("an undeclared key still works")
	}
}

func TestAPIKeyFromEnv(t *testing.T) {
	st := memStore{}
	a := newKeyAuth(t, st, keyConfig(config.AuthNone, map[string]string{"silo": "from-the-env"}))
	if source(t, a, "silo") != "env" || source(t, a, "scan") != "" {
		t.Errorf("sources %q %q", source(t, a, "silo"), source(t, a, "scan"))
	}
	if _, err := a.CreateAPIKey(context.Background(), "silo"); err != ErrKeyEnv {
		t.Errorf("create with the env key: %v", err)
	}
	if err := a.RemoveAPIKey(context.Background(), "silo"); err != ErrKeyEnv {
		t.Errorf("remove with the env key: %v", err)
	}
	if who(t, a, "from-the-env") != "api:silo/machine/requests" {
		t.Error("env key refused")
	}
	// auth.mode none makes everyone admin, but a wrong key is nobody.
	if who(t, a, "wrong") != "" {
		t.Error("a wrong key is the anonymous admin")
	}
	if who(t, a, "") != "anonymous/admin" {
		t.Error("auth.mode none without a key")
	}
}
