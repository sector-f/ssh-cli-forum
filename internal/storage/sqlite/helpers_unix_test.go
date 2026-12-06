package sqlite

import (
	"database/sql"
	"testing"
	"time"
)

func TestFromUnix(t *testing.T) {
	if got := fromUnix(sql.NullInt64{}); !got.IsZero() {
		t.Errorf("fromUnix(NULL) = %v, want the zero time", got)
	}
	want := time.Date(2026, time.December, 6, 12, 34, 56, 0, time.UTC)
	got := fromUnix(sql.NullInt64{Int64: want.Unix(), Valid: true})
	if !got.Equal(want) || got.Location() != time.UTC {
		t.Errorf("fromUnix(%d) = %v, want %v in UTC", want.Unix(), got, want)
	}
}
