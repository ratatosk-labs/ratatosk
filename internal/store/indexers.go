package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// atLayout keeps request times fixed-width, so comparing them as text is
// comparing them as times (RFC3339Nano drops trailing zeros).
const atLayout = "2006-01-02T15:04:05.000000000Z07:00"

// IndexerRequest is one request ratatosk made to an indexer.
type IndexerRequest struct {
	Indexer, Kind, Error string
	At                   time.Time
	OK                   bool
	MS                   int64
}

// RecordIndexerRequest logs a request, and drops those older than 7 days.
func (s *Store) RecordIndexerRequest(ctx context.Context, r IndexerRequest) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO indexer_requests (indexer, at, kind, ok, error, ms) VALUES (?, ?, ?, ?, ?, ?)`,
		r.Indexer, r.At.UTC().Format(atLayout), r.Kind, r.OK, r.Error, r.MS)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM indexer_requests WHERE at < ?`, r.At.Add(-7*24*time.Hour).UTC().Format(atLayout))
	return err
}

// IndexerRequests counts an indexer's requests of the kinds since a time, and
// says when the oldest of them was made.
func (s *Store) IndexerRequests(ctx context.Context, indexer string, kinds []string, since time.Time) (int, time.Time, error) {
	args := []any{indexer, since.UTC().Format(atLayout)}
	for _, k := range kinds {
		args = append(args, k)
	}
	var n int
	var oldest sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT count(*), min(at) FROM indexer_requests WHERE indexer = ? AND at >= ? AND kind IN (?`+
		strings.Repeat(", ?", len(kinds)-1)+`)`, args...).Scan(&n, &oldest)
	if err != nil {
		return 0, time.Time{}, err
	}
	var at time.Time
	if oldest.Valid {
		if at, err = time.Parse(time.RFC3339Nano, oldest.String); err != nil {
			return 0, time.Time{}, errors.New("indexer_requests: " + err.Error())
		}
	}
	return n, at, nil
}
