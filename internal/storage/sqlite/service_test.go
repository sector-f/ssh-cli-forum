package sqlite

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestMigrateIsIdempotent(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "initial.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	versions, err := store.MigrationVersions()
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) == 0 {
		t.Fatal("Migrate applied no migrations")
	}
	if err := store.Migrate(); err != nil {
		t.Fatalf("second migrate should be a no-op: %v", err)
	}
	again, err := store.MigrationVersions()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(again, versions) {
		t.Fatalf("applied migration versions after a second migrate = %v, want %v", again, versions)
	}
}

func TestOpenDoesNotApplyMigrations(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "unmigrated.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var tables int
	err = store.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'users'").Scan(&tables)
	if err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatal("Open created application tables before Migrate")
	}
}
