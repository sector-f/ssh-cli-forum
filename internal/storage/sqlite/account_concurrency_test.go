package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// openHandles opens n independent stores on one database file so the tests
// exercise real cross-connection contention.
func openHandles(t *testing.T, n int) []*Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "forum.db")
	stores := make([]*Store, n)
	for i := range stores {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		stores[i] = s
	}
	if err := stores[0].Migrate(); err != nil {
		t.Fatal(err)
	}
	return stores
}

// race runs fn(i) for i in [0,n) concurrently and returns the errors.
func race(n int, fn func(i int) error) []error {
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = fn(i)
		}(i)
	}
	close(start)
	wg.Wait()
	return errs
}

func countErrs(errs []error, target error) (matched, nilCount int) {
	for _, err := range errs {
		switch {
		case err == nil:
			nilCount++
		case errors.Is(err, target):
			matched++
		}
	}
	return
}

func TestConcurrentBootstrapAdmin(t *testing.T) {
	stores := openHandles(t, 2)
	ctx := context.Background()
	errs := race(2, func(i int) error {
		return stores[i].BootstrapAdmin(ctx, []string{"alice", "bob"}[i], []byte{byte(i + 1)})
	})
	if exists, ok := countErrs(errs, service.ErrAdminExists); exists != 1 || ok != 1 {
		t.Fatalf("errs = %v, want one success and one ErrAdminExists", errs)
	}
	var admins int
	if err := stores[0].db.QueryRow("SELECT COUNT(*) FROM users WHERE role = 'admin'").Scan(&admins); err != nil || admins != 1 {
		t.Fatalf("admins = %d, err = %v", admins, err)
	}
}

func TestConcurrentLastAdminSuspension(t *testing.T) {
	stores := openHandles(t, 2)
	ctx := context.Background()
	for i, name := range []string{"alice", "bob"} {
		code := "inv" + name
		if _, err := stores[0].db.Exec("INSERT INTO invites(code, created_at, expires_at) VALUES(?, ?, ?)", code, now(), farFuture.Unix()); err != nil {
			t.Fatal(err)
		}
		if _, err := stores[0].db.Exec(`INSERT INTO users(username, pubkey, invite_code, role, status, created_at)
			VALUES(?, ?, ?, 'admin', 'active', ?)`, name, []byte{byte(i + 1)}, code, now()); err != nil {
			t.Fatal(err)
		}
	}
	errs := race(2, func(i int) error {
		return stores[i].SetUserStatus(ctx, []string{"alice", "bob"}[i], service.StatusSuspended)
	})
	if last, ok := countErrs(errs, service.ErrLastAdmin); last != 1 || ok != 1 {
		t.Fatalf("errs = %v, want one success and one ErrLastAdmin", errs)
	}
	var active int
	if err := stores[0].db.QueryRow("SELECT COUNT(*) FROM users WHERE role = 'admin' AND status = 'active'").Scan(&active); err != nil || active != 1 {
		t.Fatalf("active admins = %d, err = %v", active, err)
	}
}

func TestConcurrentInviteRedemption(t *testing.T) {
	stores := openHandles(t, 2)
	ctx := context.Background()
	if err := stores[0].CreateInvite(ctx, "shared", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	errs := race(2, func(i int) error {
		return stores[i].CreateUser(ctx, []string{"alice", "bob"}[i], []byte{byte(i + 1)}, "shared", service.RoleMember)
	})
	if used, ok := countErrs(errs, service.ErrInviteUsed); used != 1 || ok != 1 {
		t.Fatalf("errs = %v, want one success and one ErrInviteUsed", errs)
	}
}

// A revoke and a registration racing on the same invite must not leave it both
// redeemed and revoked. _txlock=immediate serializes the two transactions, so
// whichever commits second reads the first's result and is cleanly refused.
func TestConcurrentRevokeVsRegister(t *testing.T) {
	stores := openHandles(t, 2)
	ctx := context.Background()
	if err := stores[0].CreateInvite(ctx, "shared", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	errs := race(2, func(i int) error {
		if i == 0 {
			return stores[0].RevokeInvite(ctx, "shared")
		}
		return stores[1].CreateUser(ctx, "alice", []byte{1}, "shared", service.RoleMember)
	})
	revokeErr, registerErr := errs[0], errs[1]

	switch {
	case revokeErr == nil && errors.Is(registerErr, service.ErrInviteRevoked):
		// The revoke committed first, so the store correctly refused the
		// registration.
	case registerErr == nil && errors.Is(revokeErr, service.ErrInviteRedeemed):
		// The registration committed first, so the store correctly refused the
		// revoke.
	default:
		t.Fatalf("inconsistent outcome: revoke err = %v, register err = %v", revokeErr, registerErr)
	}

	inv, err := loadInvite(ctx, stores[0].db, "shared")
	if err != nil {
		t.Fatal(err)
	}
	if redeemed, revoked := inv.RedeemedBy != "", !inv.RevokedAt.IsZero(); redeemed == revoked {
		t.Fatalf("invite must be exactly one of redeemed or revoked, got redeemedBy=%q revoked=%v", inv.RedeemedBy, revoked)
	}
}

func TestCreateUserRejectsBadInvites(t *testing.T) {
	store := openHandles(t, 1)[0]
	ctx := context.Background()
	if err := store.CreateInvite(ctx, "old", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateInvite(ctx, "revoked", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := store.RevokeInvite(ctx, "revoked"); err != nil {
		t.Fatal(err)
	}
	for code, want := range map[string]error{
		"missing": service.ErrInviteInvalid,
		"old":     service.ErrInviteExpired,
		"revoked": service.ErrInviteRevoked,
	} {
		if err := store.CreateUser(ctx, "carol", []byte{1}, code, service.RoleMember); !errors.Is(err, want) {
			t.Errorf("invite %q: err = %v, want %v", code, err, want)
		}
	}
}
