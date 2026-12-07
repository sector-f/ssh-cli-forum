package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestSetTimezone(t *testing.T) {
	store := openTestStore(t) // 1 alice, 2 bob, 3 admin
	defer store.Close()
	ctx := context.Background()
	alice := service.NewForum(store).Session(1)

	user, err := store.GetUserByID(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if user.Timezone != "UTC" || user.Location().String() != "UTC" {
		t.Errorf("a new member's time zone = %q (%s), want UTC", user.Timezone, user.Location())
	}

	if err := alice.SetTimezone(ctx, "  America/New_York "); err != nil {
		t.Fatal(err)
	}
	user, err = store.GetUserByID(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if user.Timezone != "America/New_York" || user.Location().String() != "America/New_York" {
		t.Errorf("stored time zone = %q (%s), want America/New_York", user.Timezone, user.Location())
	}
	if other, err := store.GetUserByID(ctx, 2); err != nil || other.Timezone != "UTC" {
		t.Errorf("another member's time zone = %q (error %v), want UTC", other.Timezone, err)
	}

	for _, name := range []string{"", "   ", "Local", "Mars/Olympus_Mons", "../etc/passwd"} {
		if err := alice.SetTimezone(ctx, name); !errors.Is(err, service.ErrUnknownTimezone) {
			t.Errorf("SetTimezone(%q) = %v, want %v", name, err, service.ErrUnknownTimezone)
		}
	}
	if user, _ := store.GetUserByID(ctx, 1); user.Timezone != "America/New_York" {
		t.Errorf("a refused change replaced the time zone: %q", user.Timezone)
	}
}

func TestLocationFallsBackToUTCForAnUnknownName(t *testing.T) {
	if got := (service.User{Timezone: "No/Such_Zone"}).Location(); got.String() != "UTC" {
		t.Errorf("Location() = %s, want UTC", got)
	}
}
