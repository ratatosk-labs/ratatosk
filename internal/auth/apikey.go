package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
)

// Machine is the role of a request with the API key (the Silo plugin): it
// reaches only the routes the API registers for it.
const Machine Role = "machine"

// APIKeySecret is the store name of the API key's SHA-256 (the key itself is
// shown once and never kept).
const APIKeySecret = "api_key"

// HeaderAPIKey carries the key; never a query string, which ends up in logs.
const HeaderAPIKey = "X-Api-Key"

var silo = User{Sub: "api:silo", Name: "Silo", Role: Machine}

// ErrAPIKeyEnv: RATATOSK_API_KEY is set, so the key cannot change in the UI.
var ErrAPIKeyEnv = errors.New("the API key comes from RATATOSK_API_KEY")

func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// APIKeySource says where the key comes from: "env", "ui" or "" (none).
func (a *Auth) APIKeySource() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.apiEnv != "":
		return "env"
	case a.apiHash != "":
		return "ui"
	}
	return ""
}

// CreateAPIKey makes a new key, replacing the old one at once, and returns
// it: the only time it is readable.
func (a *Auth) CreateAPIKey(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.apiEnv != "" {
		return "", ErrAPIKeyEnv
	}
	key := "rtk_" + rand.Text()
	h := keyHash(key)
	if err := a.store.SetSecret(ctx, APIKeySecret, h); err != nil {
		return "", err
	}
	a.apiHash = h
	return key, nil
}

// RemoveAPIKey turns the key off.
func (a *Auth) RemoveAPIKey(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.apiEnv != "" {
		return ErrAPIKeyEnv
	}
	if err := a.store.SetSecret(ctx, APIKeySecret, ""); err != nil {
		return err
	}
	a.apiHash = ""
	return nil
}

// validKey compares the key's hash, in constant time, with the one in effect.
func (a *Auth) validKey(key string) bool {
	a.mu.Lock()
	want := a.apiHash
	if a.apiEnv != "" {
		want = keyHash(a.apiEnv)
	}
	a.mu.Unlock()
	return want != "" && subtle.ConstantTimeCompare([]byte(keyHash(key)), []byte(want)) == 1
}

// machine handles a request that sends the API key: it acts as Silo, or as
// nobody when the key is wrong (logged with the address).
func (a *Auth) machine(r *http.Request) (*http.Request, bool) {
	key := strings.TrimSpace(r.Header.Get(HeaderAPIKey))
	if key == "" {
		return r, false
	}
	if !a.validKey(key) {
		slog.Warn("api key refused", "addr", r.RemoteAddr, "path", r.URL.Path)
		return r, true
	}
	return r.WithContext(WithUser(r.Context(), silo)), true
}
