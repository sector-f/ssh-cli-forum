package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// The stored forms of service.DefaultAudience.
const (
	baseEveryone = "everyone"
	baseNobody   = "nobody"
)

func (s *Store) RulesFor(ctx context.Context, objectType string, objectID int) (map[string]service.AudienceRule, error) {
	// One query, so a concurrent SetRule can't pair a base with another rule's
	// exceptions.
	rows, err := s.db.QueryContext(ctx, `SELECT r.permission, r.base, e.user_id
		FROM permission_rules r
		LEFT JOIN permission_exceptions e USING (object_type, object_id, permission)
		WHERE r.object_type = ? AND r.object_id = ?
		ORDER BY r.permission, e.user_id`, objectType, objectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rules := make(map[string]service.AudienceRule)
	for rows.Next() {
		var permission, base string
		var userID sql.NullInt64
		if err := rows.Scan(&permission, &base, &userID); err != nil {
			return nil, err
		}
		rule := rules[permission]
		switch base {
		case baseEveryone:
			rule.Base = service.AudienceEveryone
		case baseNobody:
			rule.Base = service.AudienceNobody
		default:
			return nil, fmt.Errorf("unknown permission base %q", base)
		}
		if userID.Valid {
			rule.Exceptions = append(rule.Exceptions, int(userID.Int64))
		}
		rules[permission] = rule
	}
	return rules, rows.Err()
}

func (s *Store) SetRule(ctx context.Context, objectType string, objectID int, permission string, rule service.AudienceRule) error {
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

var _ service.PermissionStore = (*Store)(nil)
