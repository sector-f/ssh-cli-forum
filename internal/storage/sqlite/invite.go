package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func (s *Store) CreateInvite(ctx context.Context, code string, expiresAt time.Time) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO invites (code, created_at, expires_at) VALUES (?, ?, ?)", code, nowText(), expiresAt.UTC().Format(time.RFC3339Nano))
	return err
}

// inviteSelect projects an invite together with its redeeming user, if any.
const inviteSelect = `SELECT i.code, i.created_at, i.expires_at, COALESCE(u.username, ''),
	COALESCE(u.created_at, ''), COALESCE(i.revoked_at, '')
	FROM invites i LEFT JOIN users u ON u.invite_code = i.code`

func scanInvite(row rowScanner) (service.Invite, error) {
	var i service.Invite
	var created, expires, redeemed, revoked string
	if err := row.Scan(&i.Code, &created, &expires, &i.RedeemedBy, &redeemed, &revoked); err != nil {
		return service.Invite{}, err
	}
	i.CreatedAt, i.ExpiresAt = parseTime(created), parseTime(expires)
	i.RedeemedAt, i.RevokedAt = parseTime(redeemed), parseTime(revoked)
	return i, nil
}

func (s *Store) ListInvites(ctx context.Context) ([]service.Invite, error) {
	rows, err := s.db.QueryContext(ctx, inviteSelect+" ORDER BY i.created_at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var invites []service.Invite
	for rows.Next() {
		i, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		invites = append(invites, i)
	}
	return invites, rows.Err()
}

// loadInvite loads one invite through q (a *sql.DB or *sql.Tx), returning
// service.ErrInviteInvalid if the code does not exist.
func loadInvite(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, code string) (service.Invite, error) {
	i, err := scanInvite(q.QueryRowContext(ctx, inviteSelect+" WHERE i.code = ?", code))
	if errors.Is(err, sql.ErrNoRows) {
		return service.Invite{}, service.ErrInviteInvalid
	}
	if err != nil {
		return service.Invite{}, fmt.Errorf("load invitation: %w", err)
	}
	return i, nil
}

// RevokeInvite revokes an unredeemed invite. The redemption check and the update
// share a transaction, so a concurrent registration cannot slip in between.
func (s *Store) RevokeInvite(ctx context.Context, code string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	inv, err := loadInvite(ctx, tx, code)
	if err != nil {
		return err
	}
	if inv.RedeemedBy != "" {
		return service.ErrInviteRedeemed
	}
	if _, err := tx.ExecContext(ctx, "UPDATE invites SET revoked_at = ? WHERE code = ? AND revoked_at IS NULL", nowText(), code); err != nil {
		return err
	}
	return tx.Commit()
}
