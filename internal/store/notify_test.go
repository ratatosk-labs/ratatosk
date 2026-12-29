package store

import (
	"context"
	"path/filepath"
	"testing"

	"ratatosk/internal/store/db"
)

func TestNotify(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	closed := func(ch <-chan struct{}) bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
	row := db.InsertHistoryParams{At: "2026-12-29T00:00:00Z", Actor: "system", Action: "test", DataJson: "{}"}

	a, b := s.Changed(), s.Changed()
	if closed(a) {
		t.Fatal("closed before any change")
	}
	if err := s.InsertHistory(ctx, row); err != nil {
		t.Fatal(err)
	}
	if !closed(a) || !closed(b) {
		t.Fatal("an insert did not wake every waiter")
	}

	// in a transaction, only the commit wakes: the row is not readable before it
	c := s.Changed()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Q.WithTx(tx).InsertHistory(ctx, row); err != nil {
		t.Fatal(err)
	}
	if closed(c) {
		t.Fatal("woken before the commit")
	}
	if err := s.Commit(tx); err != nil {
		t.Fatal(err)
	}
	if !closed(c) {
		t.Fatal("the commit did not wake")
	}
	if closed(s.Changed()) {
		t.Fatal("a new waiter starts woken")
	}
}
