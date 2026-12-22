package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
)

// Secret returns a stored secret, "" when there is none.
func (s *Store) Secret(ctx context.Context, name string) (string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM auth_secrets WHERE name = ?`, name).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetSecret stores a secret; "" deletes it.
func (s *Store) SetSecret(ctx context.Context, name, value string) error {
	if value == "" {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM auth_secrets WHERE name = ?`, name)
		return err
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO auth_secrets (name, value) VALUES (?, ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, name, value)
	return err
}

// SessionKey returns the session key ratatosk generated for itself, making it
// on first use (when RATATOSK_SESSION_KEY is unset).
func (s *Store) SessionKey(ctx context.Context) ([]byte, error) {
	v, err := s.Secret(ctx, "session_key")
	if err != nil {
		return nil, err
	}
	if v == "" {
		key := make([]byte, 32)
		rand.Read(key)
		v = base64.StdEncoding.EncodeToString(key)
		if err := s.SetSecret(ctx, "session_key", v); err != nil {
			return nil, err
		}
	}
	return base64.StdEncoding.DecodeString(v)
}
