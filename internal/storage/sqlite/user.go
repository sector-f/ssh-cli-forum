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
// (existing and passing service.Invite.RedeemableAt) is checked in the same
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

	inv, err := loadInvite(ctx, tx, inviteCode)
	if err != nil {
		return err
	}
	if err := inv.RedeemableAt(time.Now()); err != nil {
		return err
	}

	if err := insertUser(ctx, tx, username, pubKey, inviteCode, role); err != nil {
		return err
	}
	return tx.Commit()
}

// insertUser adds a member and their room in the caller's transaction. A room
// is created together with its member, so every member always has one.
func insertUser(ctx context.Context, tx *sql.Tx, username string, pubKey []byte, inviteCode, role string) error {
	at := now()
	res, err := tx.ExecContext(ctx, `INSERT INTO users (username, pubkey, invite_code, role, status, created_at)
		VALUES (?, ?, ?, ?, 'active', ?)`, username, pubKey, inviteCode, role, at)
	if err != nil {
		if isUniqueConstraint(err) {
			var exists int
			if lookupErr := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE username = ?)", username).Scan(&exists); lookupErr != nil {
				return fmt.Errorf("check conflicting username: %w", lookupErr)
			}
			if exists != 0 {
				return service.ErrUserExists
			}
		}
		return err
	}
	userID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	res, err = tx.ExecContext(ctx, "INSERT INTO rooms (owner_id, created_at) VALUES (?, ?)", userID, at)
	if err != nil {
		return err
	}
	roomID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	// A new room starts closed to other people's items, and the owner can open
	// it with `access place everyone`.
	_, err = tx.ExecContext(ctx, `INSERT INTO permission_rules (object_type, object_id, permission, base)
		VALUES ('room', ?, 'place', 'nobody')`, roomID)
	return err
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
	// An administrator is a user with Role == RoleAdmin (service.User.IsAdmin).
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
	if _, err := tx.ExecContext(ctx, "INSERT INTO invites (code, created_at, expires_at) VALUES (?, ?, ?)", code, now(), time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC).Unix()); err != nil {
		return err
	}
	if err := insertUser(ctx, tx, username, pubKey, code, service.RoleAdmin); err != nil {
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

// userColumns is the column list that every query that loads a service.User
// selects. The query must alias the users table as "u". Scan the columns with
// userScan, so that the column list and its conversion stay in one place. To add
// a column to service.User, edit userColumns, dest, and finish, and nothing
// else.
const userColumns = `u.id, u.username, u.role, u.status, u.created_at, u.last_seen_at, u.timezone, u.bio`

const userSelect = `SELECT ` + userColumns + ` FROM users u`

// userScan scans userColumns into a service.User. The nullable timestamp columns
// are held until finish converts them.
type userScan struct{ created, last sql.NullInt64 }

func (s *userScan) dest(u *service.User) []any {
	return []any{&u.ID, &u.Username, &u.Role, &u.Status, &s.created, &s.last, &u.Timezone, &u.Bio}
}

func (s *userScan) finish(u *service.User) {
	u.CreatedAt, u.LastSeenAt = fromUnix(s.created), fromUnix(s.last)
}

func scanUser(row rowScanner) (service.User, error) {
	var u service.User
	var scan userScan
	if err := row.Scan(scan.dest(&u)...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.User{}, service.ErrUserNotFound
		}
		return service.User{}, err
	}
	scan.finish(&u)
	return u, nil
}

// AuthenticateUser verifies the supplied public key and returns the stored
// account. The service layer, not the store, decides whether the account may
// start a session.
func (s *Store) AuthenticateUser(ctx context.Context, username string, givenKey []byte) (service.User, bool, error) {
	if len(givenKey) == 0 {
		return service.User{}, false, nil
	}
	var keyBytes []byte
	var user service.User
	var scan userScan
	err := s.db.QueryRowContext(ctx, `SELECT u.pubkey, `+userColumns+`
		FROM users u WHERE u.username = ? COLLATE NOCASE`, username).Scan(
		append([]any{&keyBytes}, scan.dest(&user)...)...,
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
	scan.finish(&user)
	return user, true, nil
}

// UpdateLastSeen records activity after the application has accepted the
// account. It returns the time the member was last seen before this call, or the
// zero time if the member was never seen.
func (s *Store) UpdateLastSeen(ctx context.Context, userID int) (time.Time, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, fmt.Errorf("update last-seen timestamp: %w", err)
	}
	defer tx.Rollback()
	var previous sql.NullInt64
	err = tx.QueryRowContext(ctx, "SELECT last_seen_at FROM users WHERE id = ?", userID).Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, service.ErrUserNotFound
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read last-seen timestamp: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE users SET last_seen_at = ? WHERE id = ?", now(), userID); err != nil {
		return time.Time{}, fmt.Errorf("update last-seen timestamp: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return time.Time{}, fmt.Errorf("update last-seen timestamp: %w", err)
	}
	return fromUnix(previous), nil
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

// SetUserKey replaces an account's public key.
func (s *Store) SetUserKey(ctx context.Context, username string, pubKey []byte) error {
	if len(pubKey) == 0 {
		return errors.New("public key cannot be empty")
	}
	res, err := s.db.ExecContext(ctx, "UPDATE users SET pubkey = ? WHERE username = ? COLLATE NOCASE", pubKey, username)
	if err != nil {
		return err
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

// SetUserBio stores the text shown on a member's profile.
func (s *Store) SetUserBio(ctx context.Context, userID int, bio string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE users SET bio = ? WHERE id = ?", bio, userID)
	if err != nil {
		return err
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

// SetUserTimezone stores the name of the time zone a member's times are shown in.
func (s *Store) SetUserTimezone(ctx context.Context, userID int, name string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE users SET timezone = ? WHERE id = ?", name, userID)
	if err != nil {
		return err
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

// SetUserStatus updates an account's status. It refuses to suspend the last
// active administrator. The count and the update share one transaction, so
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
		// An administrator is a user with Role == RoleAdmin (service.User.IsAdmin).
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
