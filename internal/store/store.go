// Package store owns the SQLite database and its schema migrations.
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"time"

	"ratatosk/internal/store/db"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Store struct {
	DB *sql.DB
	Q  *db.Queries

	changed changed
}

// Open opens (creating if needed) the database file and applies pending
// migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	q := url.Values{}
	for _, p := range []string{"journal_mode(WAL)", "foreign_keys(1)", "busy_timeout(5000)", "synchronous(NORMAL)",
		"temp_store(MEMORY)"} { // no writable temp dir in the container
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	sqldb, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, sqldb); err != nil {
		sqldb.Close()
		return nil, err
	}
	return &Store{DB: sqldb, Q: db.New(sqldb)}, nil
}

func migrate(ctx context.Context, db *sql.DB) error {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}

func (s *Store) Close() error { return s.DB.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.DB.PingContext(ctx) }

// Cache is the metadata_cache table, for the metadata package.
type Cache struct{ Q *db.Queries }

func (c Cache) Get(ctx context.Context, key string) ([]byte, time.Time, bool) {
	row, err := c.Q.GetCache(ctx, key)
	if err != nil {
		return nil, time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, row.FetchedAt)
	return row.Body, at, err == nil
}

func (c Cache) Put(ctx context.Context, key string, body []byte, fetched time.Time) {
	_ = c.Q.PutCache(ctx, db.PutCacheParams{Key: key, FetchedAt: fetched.UTC().Format(time.RFC3339), Body: body})
}

// NullInt is n as a nullable column, NULL for 0.
func NullInt(n int) sql.NullInt64 { return sql.NullInt64{Int64: int64(n), Valid: n != 0} }
