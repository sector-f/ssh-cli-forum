package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/token"
)

// CreateUser registers a user against an invite. The invite's validity
// (existing, not revoked, not expired, not redeemed) is checked in the same
// transaction as the insert, so a concurrent revoke or redemption cannot slip
// in between the check and the write.
func (s *Store) CreateUser(ctx context.Context, username string, pubKey []byte, inviteCode, role string) error {
	if len(pubKey) == 0 {
		return fmt.Errorf("public key is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var expires string
	var revoked sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT expires_at, revoked_at FROM invites WHERE code = ?", inviteCode).Scan(&expires, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrInviteInvalid
	}
	if err != nil {
		return fmt.Errorf("load invitation: %w", err)
	}
	if revoked.Valid && revoked.String != "" {
		return service.ErrInviteRevoked
	}
	if time.Now().After(parseTime(expires)) {
		return service.ErrInviteExpired
	}
	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE invite_code = ?)", inviteCode).Scan(&exists); err != nil {
		return fmt.Errorf("check redeemed invitation: %w", err)
	}
	if exists != 0 {
		return service.ErrInviteUsed
	}

	_, err = tx.ExecContext(ctx, `INSERT INTO users (username, pubkey, invite_code, role, status, created_at)
		VALUES (?, ?, ?, ?, 'active', ?)`,
		username, pubKey, inviteCode, role, nowText())
	if err != nil {
		if isUniqueConstraint(err) {
			if lookupErr := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE username = ? COLLATE NOCASE)", username).Scan(&exists); lookupErr != nil {
				return fmt.Errorf("check conflicting username: %w", lookupErr)
			}
			if exists != 0 {
				return service.ErrUserExists
			}
		}
		return err
	}
	return tx.Commit()
}

// BootstrapAdmin creates the first administrator. The "no admin yet" check runs
// inside the same transaction as the inserts, so concurrent bootstraps cannot
// both succeed.
func (s *Store) BootstrapAdmin(ctx context.Context, username string, pubKey []byte) error {
	if len(pubKey) == 0 {
		return fmt.Errorf("public key is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var adminExists int
	// "Administrator" here must stay in step with
	// service.User.HasCapability(service.CapabilityAdmin), which is currently
	// just Role == RoleAdmin; TestAdminCapabilityMatchesStoredAdminRole guards it.
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE role = ?)", service.RoleAdmin).Scan(&adminExists); err != nil {
		return fmt.Errorf("check existing administrator: %w", err)
	}
	if adminExists != 0 {
		return service.ErrAdminExists
	}
	code, err := token.New(24)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO invites (code, created_at, expires_at) VALUES (?, ?, ?)", code, nowText(), "9999-12-31T23:59:59Z"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO users (username, pubkey, invite_code, role, status, created_at)
		VALUES (?, ?, ?, 'admin', 'active', ?)`, username, pubKey, code, nowText()); err != nil {
		if isUniqueConstraint(err) {
			var exists int
			if lookupErr := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE username = ? COLLATE NOCASE)", username).Scan(&exists); lookupErr != nil {
				return fmt.Errorf("check conflicting username: %w", lookupErr)
			}
			if exists != 0 {
				return service.ErrUserExists
			}
		}
		return err
	}
	return tx.Commit()
}

func (s *Store) GetUserByID(ctx context.Context, id int) (service.User, error) {
	return scanUser(s.db.QueryRowContext(ctx, userSelect+" WHERE id = ?", id))
}

func (s *Store) GetUserByUsername(ctx context.Context, username string) (service.User, error) {
	return scanUser(s.db.QueryRowContext(ctx, userSelect+" WHERE username = ? COLLATE NOCASE", username))
}

const userSelect = `SELECT id, username, display_name, role, status, created_at, last_seen_at FROM users`

func scanUser(row rowScanner) (service.User, error) {
	var u service.User
	var created, last sql.NullString
	if err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.Status, &created, &last); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.User{}, service.ErrUserNotFound
		}
		return service.User{}, err
	}
	u.CreatedAt, u.LastSeenAt = parseTime(created.String), parseTime(last.String)
	return u, nil
}

// AuthenticateUser verifies the supplied public key and returns the persisted account.
// Whether the account may establish a session is an application-layer decision.
func (s *Store) AuthenticateUser(ctx context.Context, username string, givenKey []byte) (service.User, bool, error) {
	if len(givenKey) == 0 {
		return service.User{}, false, nil
	}
	var keyBytes []byte
	var user service.User
	var created, last sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT pubkey, id, username, display_name, role, status, created_at, last_seen_at
		FROM users WHERE username = ? COLLATE NOCASE`, username).Scan(
		&keyBytes, &user.ID, &user.Username, &user.DisplayName, &user.Role, &user.Status, &created, &last,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return service.User{}, false, nil
	}
	if err != nil {
		return service.User{}, false, fmt.Errorf("load account for authentication: %w", err)
	}
	if !bytes.Equal(keyBytes, givenKey) {
		return service.User{}, false, nil
	}
	user.CreatedAt, user.LastSeenAt = parseTime(created.String), parseTime(last.String)
	return user, true, nil
}

// UpdateLastSeen records activity after the application has accepted the account.
func (s *Store) UpdateLastSeen(ctx context.Context, userID int) error {
	res, err := s.db.ExecContext(ctx, "UPDATE users SET last_seen_at = ? WHERE id = ?", nowText(), userID)
	if err != nil {
		return fmt.Errorf("update last-seen timestamp: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check updated account activity: %w", err)
	}
	if n == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

func (s *Store) ListUsers(ctx context.Context) ([]service.User, error) {
	rows, err := s.db.QueryContext(ctx, userSelect+" ORDER BY username COLLATE NOCASE")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []service.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// SetUserStatus updates an account's status. Suspending the last active
// administrator is refused; the count and the update share one transaction so
// concurrent suspensions cannot leave the forum with no active admin.
func (s *Store) SetUserStatus(ctx context.Context, username, status string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int
	var role, current string
	err = tx.QueryRowContext(ctx, "SELECT id, role, status FROM users WHERE username = ? COLLATE NOCASE", username).Scan(&id, &role, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrUserNotFound
	}
	if err != nil {
		return err
	}
	if role == service.RoleAdmin && current == service.StatusActive && status == service.StatusSuspended {
		var activeAdmins int
		// "Administrator" here must stay in step with
		// service.User.HasCapability(service.CapabilityAdmin), which is currently
		// just Role == RoleAdmin; TestAdminCapabilityMatchesStoredAdminRole guards it.
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE role = ? AND status = ?", service.RoleAdmin, service.StatusActive).Scan(&activeAdmins); err != nil {
			return fmt.Errorf("count active administrators: %w", err)
		}
		if activeAdmins <= 1 {
			return service.ErrLastAdmin
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE users SET status = ? WHERE id = ?", status, id); err != nil {
		return err
	}
	return tx.Commit()
}

func isUniqueConstraint(err error) bool {
	var sqliteErr sqlite3.Error
	return errors.As(err, &sqliteErr) && sqliteErr.ExtendedCode == sqlite3.ErrConstraintUnique
}
