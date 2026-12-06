package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// The stored forms of service.Audience.
const (
	baseEveryone = "everyone"
	baseNobody   = "nobody"
)

func (s *Store) Rule(ctx context.Context, objectType string, objectID int, key string) (service.Rule, error) {
	// One query, so a concurrent SetRule can't pair a base with another rule's
	// exceptions. No row is the zero Rule: open to everyone.
	rows, err := s.db.QueryContext(ctx, `SELECT r.base, e.user_id
		FROM permission_rules r
		LEFT JOIN permission_exceptions e USING (object_type, object_id, permission)
		WHERE r.object_type = ? AND r.object_id = ? AND r.permission = ?
		ORDER BY e.user_id`, objectType, objectID, key)
	if err != nil {
		return service.Rule{}, err
	}
	defer rows.Close()
	var rule service.Rule
	for rows.Next() {
		var base string
		var userID sql.NullInt64
		if err := rows.Scan(&base, &userID); err != nil {
			return service.Rule{}, err
		}
		switch base {
		case baseEveryone:
			rule.Base = service.AudienceEveryone
		case baseNobody:
			rule.Base = service.AudienceNobody
		default:
			return service.Rule{}, fmt.Errorf("unknown permission base %q", base)
		}
		if userID.Valid {
			rule.Exceptions = append(rule.Exceptions, int(userID.Int64))
		}
	}
	return rule, rows.Err()
}

func (s *Store) SetRule(ctx context.Context, objectType string, objectID int, permission string, rule service.Rule) error {
	base := baseEveryone
	if rule.Base == service.AudienceNobody {
		base = baseNobody
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO permission_rules (object_type, object_id, permission, base)
		VALUES (?, ?, ?, ?)`, objectType, objectID, permission, base); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM permission_exceptions WHERE object_type = ? AND object_id = ? AND permission = ?",
		objectType, objectID, permission); err != nil {
		return err
	}
	for _, userID := range rule.Exceptions {
		// OR IGNORE: naming the same user twice is not an error.
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO permission_exceptions (object_type, object_id, permission, user_id)
			VALUES (?, ?, ?, ?)`, objectType, objectID, permission, userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteRules(ctx context.Context, objectType string, objectID int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, query := range []string{
		"DELETE FROM permission_exceptions WHERE object_type = ? AND object_id = ?",
		"DELETE FROM permission_rules WHERE object_type = ? AND object_id = ?",
	} {
		if _, err := tx.ExecContext(ctx, query, objectType, objectID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
