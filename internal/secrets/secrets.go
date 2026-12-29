// Package secrets keeps the service secrets set on the Status page:
// used when their environment variable is not set, encrypted in the
// database, applied like a config reload.
package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ratatosk/internal/auth"
	"ratatosk/internal/config"
	"ratatosk/internal/library"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

const prefix = "service:" // auth_secrets rows: service:<variable>

// ErrDeclared: the secret's variable is set, so it cannot be set here (409).
var ErrDeclared = errors.New("set by its environment variable")

// ErrUnknown: no configured service needs a secret of that name (400).
var ErrUnknown = errors.New("no configured service has that secret")

type Manager struct {
	Store *store.Store
	Cur   *config.Current // set once the config is loaded

	aead cipher.AEAD
	vals atomic.Pointer[map[string]string] // variable -> value
	mu   sync.Mutex
}

// New loads the stored secrets, decrypted with a key derived from the
// session key. One that no longer decrypts (the session key changed) is
// dropped with a warning: it has to be set again.
func New(ctx context.Context, st *store.Store, sessionKey []byte) (*Manager, error) {
	aead, err := auth.NewAEAD(sessionKey, "ratatosk service secrets")
	if err != nil {
		return nil, err
	}
	// secrets sealed before the key came from HKDF are sealed again below
	old := sha256.Sum256(append([]byte("ratatosk service secrets\x00"), sessionKey...))
	block, err := aes.NewCipher(old[:])
	if err != nil {
		return nil, err
	}
	legacy, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	m := &Manager{Store: st, aead: aead}
	type row struct{ name, sealed string }
	var stored []row
	rows, err := st.DB.QueryContext(ctx, `SELECT name, value FROM auth_secrets WHERE name LIKE ?`, prefix+"%")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.name, &r.sealed); err != nil {
			rows.Close()
			return nil, err
		}
		stored = append(stored, row{strings.TrimPrefix(r.name, prefix), r.sealed})
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	vals := map[string]string{}
	for _, r := range stored {
		v, err := open(m.aead, r.name, r.sealed)
		if err != nil {
			if v, err = open(legacy, r.name, r.sealed); err == nil {
				if _, uerr := st.DB.ExecContext(ctx, `UPDATE auth_secrets SET value = ? WHERE name = ?`, m.seal(r.name, v), prefix+r.name); uerr != nil {
					slog.Warn("secrets: not sealed again under the new key", "name", r.name, "err", uerr)
				}
			}
		}
		if err != nil {
			slog.Warn("secrets: cannot decrypt a stored secret (the session key changed?): set it again", "name", r.name)
			continue
		}
		vals[r.name] = v
	}
	m.vals.Store(&vals)
	return m, nil
}

func (m *Manager) seal(name, v string) string {
	nonce := make([]byte, m.aead.NonceSize())
	rand.Read(nonce)
	return base64.StdEncoding.EncodeToString(m.aead.Seal(nonce, nonce, []byte(v), []byte(name)))
}

func open(aead cipher.AEAD, name, sealed string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(b) < aead.NonceSize() {
		return "", errors.New("malformed")
	}
	n := aead.NonceSize()
	v, err := aead.Open(nil, b[:n], b[n:], []byte(name))
	return string(v), err
}

// Overlay fills in the service secrets their variables leave unset.
func (m *Manager) Overlay(c *config.Config) error {
	apply(c, *m.vals.Load())
	return nil
}

// apply sets every secret its variable leaves unset, "" when none is stored
// (so a removal also clears what an earlier overlay filled in).
func apply(c *config.Config, vals map[string]string) {
	for _, s := range c.ServiceSecrets() {
		if v := vals[s.Name]; !c.Secrets.Env[s.Name] {
			c.Secret(s, &v)
		}
	}
}

// Source says where a service secret comes from: "env", "ui" or "" (missing).
func Source(c *config.Config, s config.ServiceSecret) string {
	switch {
	case c.Secrets.Env[s.Name]:
		return "env"
	case c.Secret(s, nil) != "":
		return "ui"
	}
	return ""
}

// Set stores a service secret for a configured service whose variable is
// not set; "" removes it. It applies at once, like a config reload.
func (m *Manager) Set(ctx context.Context, a library.Actor, name, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg := m.Cur.Get()
	known := false
	for _, s := range cfg.ServiceSecrets() {
		known = known || s.Name == name
	}
	switch {
	case !known:
		return ErrUnknown
	case cfg.Secrets.Env[name]:
		return fmt.Errorf("%s is %w", name, ErrDeclared)
	}
	value = strings.TrimSpace(value)
	next := maps.Clone(*m.vals.Load())
	action := "secret.set"
	if value == "" {
		delete(next, name)
		action = "secret.removed"
	} else {
		next[name] = value
	}
	return m.Cur.Reapply(func(c *config.Config) error { apply(c, next); return nil }, func() error {
		if err := m.save(ctx, a, action, name, value); err != nil {
			return err
		}
		m.vals.Store(&next)
		return nil
	})
}

func (m *Manager) save(ctx context.Context, a library.Actor, action, name, value string) error {
	tx, err := m.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if value == "" {
		_, err = tx.ExecContext(ctx, `DELETE FROM auth_secrets WHERE name = ?`, prefix+name)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO auth_secrets (name, value) VALUES (?, ?)
			ON CONFLICT (name) DO UPDATE SET value = excluded.value`, prefix+name, m.seal(name, value))
	}
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"name": name}) // never the value
	if err := m.Store.Q.WithTx(tx).InsertHistory(ctx, db.InsertHistoryParams{
		At: time.Now().UTC().Format(time.RFC3339), Actor: a.ID, ActorName: a.Name, Action: action, DataJson: string(body),
	}); err != nil {
		return err
	}
	return m.Store.Commit(tx)
}
