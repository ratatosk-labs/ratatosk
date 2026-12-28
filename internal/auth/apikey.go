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
	"time"

	"ratatosk/internal/config"
)

// Machine is the role of a request with an API key: it reaches only the
// routes the API registers for keys, within the key's scope.
const Machine Role = "machine"

// apiKeyPrefix names a made key's SHA-256 in the store (the key itself is
// shown once and never kept): api_key:<name>.
const apiKeyPrefix = "api_key:"

// usedPrefix keeps when each key was last used, in the state table.
const usedPrefix = "apikey/used/"

// HeaderAPIKey carries the key; never a query string, which ends up in logs.
const HeaderAPIKey = "X-Api-Key"

// ErrKeyEnv: the key's variable is set, so it cannot change in the UI.
var ErrKeyEnv = errors.New("this key comes from its environment variable")

// ErrKeyUnknown: no key of that name is declared in the config.
var ErrKeyUnknown = errors.New("no API key of that name is declared (apiKeys in the config)")

// stateStore keeps the last use of each key, when the store has a state table.
type stateStore interface {
	State(ctx context.Context, key string) (string, error)
	SetState(ctx context.Context, key, value string) error
}

func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// KeyInfo is a declared key as the Integrations page shows it.
type KeyInfo struct {
	Name     string `json:"name"`
	Scope    string `json:"scope"`
	Env      string `json:"env"`                // its variable
	Source   string `json:"source"`             // env, ui or "" (none yet)
	LastUsed string `json:"lastUsed,omitempty"` // RFC 3339
}

// APIKeys lists the declared keys.
func (a *Auth) APIKeys(ctx context.Context) ([]KeyInfo, error) {
	c := a.conf()
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []KeyInfo{}
	for _, k := range c.APIKeys {
		h, err := a.hashOf(ctx, k.Name)
		if err != nil {
			return nil, err
		}
		ki := KeyInfo{Name: k.Name, Scope: k.Scope, Env: config.APIKeyEnv(k.Name)}
		switch {
		case c.Secrets.APIKeys[k.Name] != "":
			ki.Source = "env"
		case h != "":
			ki.Source = "ui"
		}
		if t := a.used[k.Name]; !t.IsZero() {
			ki.LastUsed = t.UTC().Format(time.RFC3339)
		}
		out = append(out, ki)
	}
	return out, nil
}

// hashOf is a made key's hash, read from the store once (a.mu held).
func (a *Auth) hashOf(ctx context.Context, name string) (string, error) {
	if h, ok := a.keyHashes[name]; ok {
		return h, nil
	}
	h, err := a.store.Secret(ctx, apiKeyPrefix+name)
	if err != nil {
		return "", err
	}
	a.keyHashes[name] = h
	if st, ok := a.store.(stateStore); ok {
		v, _ := st.State(ctx, usedPrefix+name)
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			a.used[name] = t
		}
	}
	return h, nil
}

// declared checks a key may be made or removed in the UI.
func (a *Auth) declared(name string) error {
	c := a.conf()
	if _, ok := c.Key(name); !ok {
		return ErrKeyUnknown
	}
	if c.Secrets.APIKeys[name] != "" {
		return ErrKeyEnv
	}
	return nil
}

// CreateAPIKey makes a new key for a declared name, replacing its old one at
// once, and returns it: the only time it is readable.
func (a *Auth) CreateAPIKey(ctx context.Context, name string) (string, error) {
	if err := a.declared(name); err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	key := "rtk_" + rand.Text()
	h := keyHash(key)
	if err := a.store.SetSecret(ctx, apiKeyPrefix+name, h); err != nil {
		return "", err
	}
	a.keyHashes[name] = h
	return key, nil
}

// RemoveAPIKey turns a made key off.
func (a *Auth) RemoveAPIKey(ctx context.Context, name string) error {
	if err := a.declared(name); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.store.SetSecret(ctx, apiKeyPrefix+name, ""); err != nil {
		return err
	}
	a.keyHashes[name] = ""
	return nil
}

// keyFor finds the declared key whose secret is key, comparing hashes in
// constant time.
func (a *Auth) keyFor(ctx context.Context, key string) (config.APIKey, bool) {
	c := a.conf()
	got := []byte(keyHash(key))
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, k := range c.APIKeys {
		want := ""
		if env := c.Secrets.APIKeys[k.Name]; env != "" {
			want = keyHash(env)
		} else if h, err := a.hashOf(ctx, k.Name); err != nil {
			slog.Warn("api key: not read", "key", k.Name, "err", err)
			continue
		} else {
			want = h
		}
		if want == "" || subtle.ConstantTimeCompare(got, []byte(want)) != 1 {
			continue
		}
		if now := a.now(); now.Sub(a.used[k.Name]) >= time.Minute { // stored at most once a minute
			a.used[k.Name] = now
			if st, ok := a.store.(stateStore); ok {
				if err := st.SetState(context.WithoutCancel(ctx), usedPrefix+k.Name, now.UTC().Format(time.RFC3339)); err != nil {
					slog.Warn("api key: last use not stored", "key", k.Name, "err", err)
				}
			}
		}
		return k, true
	}
	return config.APIKey{}, false
}

// machine handles a request that sends an API key: it acts as the key, or as
// nobody when the key is wrong (logged with the address).
func (a *Auth) machine(r *http.Request) (*http.Request, bool) {
	key := strings.TrimSpace(r.Header.Get(HeaderAPIKey))
	if key == "" {
		return r, false
	}
	k, ok := a.keyFor(r.Context(), key)
	if !ok {
		slog.Warn("api key refused", "addr", r.RemoteAddr, "path", r.URL.Path)
		return r, true
	}
	u := User{Sub: "api:" + k.Name, Name: k.Name, Role: Machine, Scope: k.Scope}
	return r.WithContext(WithUser(r.Context(), u)), true
}
