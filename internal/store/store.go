// Package store owns the SQLite database: opening it, migrating its schema,
// and every query the web server runs. Handlers never write SQL themselves.
package store

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// Store wraps the database connection pool.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) the database at path and brings its schema up to date.
func Open(ctx context.Context, path string) (*Store, error) {
	conn, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, err
	}
	// One connection: SQLite allows a single writer, and this keeps the app
	// simple. The catch: never start a query while another rows cursor is
	// still open on the same request, or it will wait forever.
	conn.SetMaxOpenConns(1)

	if err := migrate(ctx, conn); err != nil {
		conn.Close()
		return nil, err
	}
	return &Store{db: conn}, nil
}

// dsn builds a "file:" URL with the pragmas every connection needs.
func dsn(path string) string {
	databasePath := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" && !strings.HasPrefix(databasePath, "/") {
		databasePath = "/" + databasePath // file:/C:/... on Windows
	}
	u := url.URL{Scheme: "file", Path: databasePath}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(5000)") // wait up to 5s for a lock instead of failing
	q.Add("_pragma", "journal_mode(WAL)")  // readers don't block the writer
	q.Add("_pragma", "foreign_keys(ON)")   // enforce REFERENCES / ON DELETE CASCADE
	u.RawQuery = q.Encode()
	return u.String()
}

// DB exposes the raw connection for packages that manage their own tables
// (the catalog scanner).
func (s *Store) DB() *sql.DB { return s.db }

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }
