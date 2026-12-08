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
	// Read the base and the exceptions in one query, so that a concurrent
	// SetRule cannot pair a base with another rule's exceptions. If no row
	// exists, Rule returns the zero Rule, which is open to everyone.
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
		// OR IGNORE makes naming the same user twice harmless instead of an error.
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO permission_exceptions (object_type, object_id, permission, user_id)
			VALUES (?, ?, ?, ?)`, objectType, objectID, permission, userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
