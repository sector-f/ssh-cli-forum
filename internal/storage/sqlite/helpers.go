package sqlite

import (
	"database/sql"
	"time"
)

// fromUnix converts a nullable Unix-seconds column; NULL becomes the zero time.
func fromUnix(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.Unix(v.Int64, 0).UTC()
}

// rowScanner is satisfied by both *sql.Row and *sql.Rows.
type rowScanner interface{ Scan(...any) error }
