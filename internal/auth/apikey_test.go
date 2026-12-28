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
		}
	}))
	req := httptest.NewRequest("GET", "/api/requests/options", nil)
	if key != "" {
		req.Header.Set(HeaderAPIKey, key)
	}
	h.ServeHTTP(httptest.NewRecorder(), req)
	return got
}

func newKeyAuth(t *testing.T, st memStore, env string, mode string) *Auth {
	t.Helper()
	a, err := New(context.Background(), &config.Config{Auth: config.Auth{Mode: mode}, Secrets: config.Secrets{APIKey: env}}, make([]byte, 32), st)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAPIKeyFromStatusPage(t *testing.T) {
	ctx := context.Background()
	st := memStore{AdminSecret: "x"}
	a := newKeyAuth(t, st, "", config.AuthLocal)
	if a.APIKeySource() != "" || who(t, a, "rtk_anything") != "" {
		t.Fatal("a key works before one was created")
	}
	key, err := a.CreateAPIKey(ctx)
	if err != nil || !strings.HasPrefix(key, "rtk_") {
		t.Fatalf("create: %q %v", key, err)
	}
	if st[APIKeySecret] == key || st[APIKeySecret] != keyHash(key) {
		t.Fatalf("stored %q: the hash only", st[APIKeySecret])
	}
	if got := who(t, a, key); got != "api:silo/machine" {
		t.Fatalf("with the key: %q", got)
	}
	if who(t, a, key+"x") != "" || who(t, a, "") != "" {
		t.Error("a wrong or missing key signs in")
	}
	if b := newKeyAuth(t, st, "", config.AuthLocal); who(t, b, key) == "" || b.APIKeySource() != "ui" {
		t.Error("the key does not survive a restart")
	}

	again, _ := a.CreateAPIKey(ctx)
	if who(t, a, key) != "" || who(t, a, again) == "" {
		t.Error("recreating keeps the old key or refuses the new one")
	}
	if err := a.RemoveAPIKey(ctx); err != nil || who(t, a, again) != "" || st[APIKeySecret] != "" {
		t.Errorf("remove: %v", err)
	}
}

func TestAPIKeyFromEnv(t *testing.T) {
	st := memStore{}
	a := newKeyAuth(t, st, "from-the-env", config.AuthNone)
	if a.APIKeySource() != "env" {
		t.Errorf("source %q", a.APIKeySource())
	}
	if _, err := a.CreateAPIKey(context.Background()); err != ErrAPIKeyEnv {
		t.Errorf("create with the env key: %v", err)
	}
	if err := a.RemoveAPIKey(context.Background()); err != ErrAPIKeyEnv {
		t.Errorf("remove with the env key: %v", err)
	}
	if who(t, a, "from-the-env") != "api:silo/machine" {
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
