package store

import (
	"context"
	"database/sql"
	"sync"

	"ratatosk/internal/store/db"
)

// changed wakes whoever follows the history (live updates, webhooks) once a row is committed.
type changed struct {
	mu sync.Mutex
	ch chan struct{}
}

// Changed returns a channel closed by the next Notify. Take it before reading the history, so a row
// committed during the read still wakes the reader.
func (s *Store) Changed() <-chan struct{} {
	s.changed.mu.Lock()
	defer s.changed.mu.Unlock()
	if s.changed.ch == nil {
		s.changed.ch = make(chan struct{})
	}
	return s.changed.ch
}

// Notify wakes everyone waiting on Changed: call it after committing a history row.
func (s *Store) Notify() {
	s.changed.mu.Lock()
	defer s.changed.mu.Unlock()
	if s.changed.ch != nil {
		close(s.changed.ch)
		s.changed.ch = nil
	}
}

// Commit commits tx and, when it worked, wakes the history's followers.
func (s *Store) Commit(tx *sql.Tx) error {
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Notify()
	return nil
}

// InsertHistory writes a history row outside a transaction and wakes the history's followers.
func (s *Store) InsertHistory(ctx context.Context, p db.InsertHistoryParams) error {
	if err := s.Q.InsertHistory(ctx, p); err != nil {
		return err
	}
	s.Notify()
	return nil
}
