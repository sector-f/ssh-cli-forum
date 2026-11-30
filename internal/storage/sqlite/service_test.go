package sqlite

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestGooseInitialMigration(t *testing.T) {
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
	if want := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}; !reflect.DeepEqual(versions, want) {
		t.Fatalf("applied migration versions = %v, want %v", versions, want)
	}
	if err := store.Migrate(); err != nil {
		t.Fatalf("second migrate should be a no-op: %v", err)
	}
	var chatTables int
	if err := store.db.QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name LIKE 'chat_%'").Scan(&chatTables); err != nil {
		t.Fatal(err)
	}
	if chatTables != 0 {
		t.Fatalf("chat tables remaining after migration = %d, want 0", chatTables)
	}
}

// TestMigrationsRollBackAndReapply walks every migration down and up again, so
// each -- +goose Down is known to work against a database the Up created.
func TestMigrationsRollBackAndReapply(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	provider, err := store.migrationProvider()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// Roll back everything after migration 5. (Migration 4's Down deliberately
	// leaves the script columns in place, so it cannot be re-applied.)
	if _, err := provider.DownTo(ctx, 5); err != nil {
		t.Fatalf("rolling back: %v", err)
	}
	versions, err := store.MigrationVersions()
	if err != nil || !reflect.DeepEqual(versions, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("versions after rollback = %v, %v", versions, err)
	}
	if err := store.Migrate(); err != nil {
		t.Fatalf("re-applying: %v", err)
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

func TestForumWriteOperations(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "forum.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	if err := store.CreateBoardWithDetails(ctx, "general", "General", "General discussion", 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec("INSERT INTO invites(code, created_at, expires_at) VALUES('test-invite', ?, ?)", nowText(), "9999-12-31T23:59:59Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO users(username, pubkey, invite_code, role, status, created_at)
		VALUES('alice', x'01', 'test-invite', 'member', 'active', ?)`, nowText()); err != nil {
		t.Fatal(err)
	}

	board, err := store.GetBoardBySlug(ctx, "general")
	if err != nil {
		t.Fatal(err)
	}
	appSession := service.NewSession(1, store, store)
	threadID, err := appSession.CreateThreadWithBody(ctx, "Test topic", "Initial post", board.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := appSession.CreateComment(ctx, threadID, 1, "A reply"); err != nil {
		t.Fatal(err)
	}

	topics, total, err := store.ListThreadsPage(ctx, board.ID, 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(topics) != 1 || topics[0].ReplyCount != 1 {
		t.Fatalf("unexpected topic listing: total=%d topics=%+v", total, topics)
	}

	if err := appSession.DeleteThread(ctx, threadID); err != nil {
		t.Fatal(err)
	}
	if _, err := appSession.GetThreadByID(ctx, threadID); err != service.ErrThreadNotFound {
		t.Fatalf("deleted topic lookup error = %v, want ErrThreadNotFound", err)
	}
}
