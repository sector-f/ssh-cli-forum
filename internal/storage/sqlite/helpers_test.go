package sqlite

import (
	"context"
	"testing"
	"time"
)

// addTestUser registers a member with a fresh invite, through insertUser so
// that the member gets a room as in production.
func addTestUser(t *testing.T, store *Store, username, role string) {
	t.Helper()
	ctx := context.Background()
	code := username + "-invite"
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT INTO invites (code, created_at, expires_at) VALUES (?, ?, ?)",
		code, now(), farFuture.Unix()); err != nil {
		t.Fatal(err)
	}
	if err := insertUser(ctx, tx, username, []byte{1}, code, role); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// farFuture is an invite expiry that never passes during a test.
var farFuture = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
