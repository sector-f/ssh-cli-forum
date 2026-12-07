// Package sqlite stores the forum in a SQLite database. Store implements
// service.Store. The schema lives in migrations/ and is applied with goose by
// Migrate.
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/pressly/goose/v3"
	"github.com/sector-f/ssh-cli-forum/internal/service"
)

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	// _txlock=immediate makes every transaction take SQLite's write lock when it
	// begins, rather than upgrading from a read lock at its first write. The
	// account invariants (single bootstrap admin, never suspending the last
	// active admin, one redemption per invite) read and then write inside one
	// transaction. With the default deferred locking, a concurrent writer that
	// commits in between makes that upgrade fail with SQLITE_BUSY_SNAPSHOT
	// instead of waiting out _busy_timeout. Do not remove this option without
	// re-checking those transactions.
	db, err := sql.Open("sqlite3", path+"?_foreign_keys=on&_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

//go:embed migrations/*.sql
var migrationFiles embed.FS

func (s *Store) migrationProvider() (*goose.Provider, error) {
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return nil, fmt.Errorf("open embedded migrations: %w", err)
	}
	provider, err := goose.NewProvider(
		goose.DialectSQLite3,
		s.db,
		files,
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return nil, fmt.Errorf("configure migrations: %w", err)
	}
	return provider, nil
}

// Migrate applies all pending embedded SQL migrations.
func (s *Store) Migrate() error {
	if _, err := s.db.Exec("PRAGMA journal_mode = WAL"); err != nil {
		return fmt.Errorf("enable WAL: %w", err)
	}
	provider, err := s.migrationProvider()
	if err != nil {
		return err
	}
	if _, err := provider.Up(context.Background()); err != nil {
		return fmt.Errorf("apply database migrations: %w", err)
	}
	return nil
}

// MigrationVersions returns the versions Goose has already applied.
func (s *Store) MigrationVersions() ([]int, error) {
	provider, err := s.migrationProvider()
	if err != nil {
		return nil, err
	}
	statuses, err := provider.Status(context.Background())
	if err != nil {
		return nil, fmt.Errorf("read migration status: %w", err)
	}
	versions := make([]int, 0, len(statuses))
	for _, status := range statuses {
		if status.State == goose.StateApplied {
			versions = append(versions, int(status.Source.Version))
		}
	}
	return versions, nil
}

func (s *Store) Backup(destination string) error {
	if strings.TrimSpace(destination) == "" {
		return fmt.Errorf("backup destination is required")
	}
	_, err := s.db.Exec("VACUUM INTO ?", destination)
	if err != nil {
		return fmt.Errorf("create backup: %w", err)
	}
	return nil
}

func now() int64 { return time.Now().Unix() }

var _ service.Store = (*Store)(nil)
