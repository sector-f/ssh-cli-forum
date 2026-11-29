package sqlite

import (
	"context"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func (s *Store) CreateInvite(ctx context.Context, code string, expiresAt time.Time) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO invites (code, created_at, expires_at) VALUES (?, ?, ?)", code, nowText(), expiresAt.UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Store) ListInvites(ctx context.Context) ([]service.Invite, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.code, i.created_at, i.expires_at, COALESCE(u.username, ''),
		COALESCE(u.created_at, ''), COALESCE(i.revoked_at, '')
		FROM invites i LEFT JOIN users u ON u.invite_code = i.code ORDER BY i.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var invites []service.Invite
	for rows.Next() {
		var i service.Invite
		var created, expires, redeemed, revoked string
		if err := rows.Scan(&i.Code, &created, &expires, &i.RedeemedBy, &redeemed, &revoked); err != nil {
			return nil, err
		}
		i.CreatedAt, i.ExpiresAt = parseTime(created), parseTime(expires)
		i.RedeemedAt, i.RevokedAt = parseTime(redeemed), parseTime(revoked)
		invites = append(invites, i)
	}
	return invites, rows.Err()
}

func (s *Store) RevokeInvite(ctx context.Context, code string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE invites SET revoked_at = ? WHERE code = ? AND revoked_at IS NULL", nowText(), code)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		var exists int
		if e := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM invites WHERE code = ?", code).Scan(&exists); e != nil {
			return e
		}
		if exists == 0 {
			return service.ErrInviteInvalid
		}
	}
	return err
}
