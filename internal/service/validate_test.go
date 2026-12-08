package service

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateUsername(t *testing.T) {
	tests := []struct {
		username string
		valid    bool
	}{
		{"foobar", true},
		{"foo bar", false},
		{"", false},
		{"    ", false},
		{"FOOBAR", true},
		{"foo_bar", true},
		{"foo-bar", true},
		{"-foobar_", true},
		{"123456789", true},
		{"0123456789abcdef0123", true}, // 20 characters, the longest allowed
		{"12", false},
		{"123", true},
		{"0123456789abcdef01234", false}, // 21 characters
	}
	for _, test := range tests {
		if err := ValidateUsername(test.username); (err == nil) != test.valid {
			t.Errorf("ValidateUsername(%q) = %v, want valid=%t", test.username, err, test.valid)
		}
	}
}

func TestValidateTitle(t *testing.T) {
	for _, test := range []struct {
		title string
		want  error
	}{
		{"A title", nil},
		{"  padded  ", nil},
		{strings.Repeat("a", MaxTitleLength) + "   ", nil}, // spaces don't count
		{strings.Repeat("a", MaxTitleLength+1), ErrTitleTooLong},
		{"", ErrEmptyThreadTitle},
		{"   ", ErrEmptyThreadTitle},
	} {
		if err := ValidateTitle(test.title); !errors.Is(err, test.want) {
			t.Errorf("ValidateTitle(%.20q) = %v, want %v", test.title, err, test.want)
		}
	}
}

func TestLocationFallsBackToUTCForAnUnknownName(t *testing.T) {
	if got := (User{Timezone: "No/Such_Zone"}).Location(); got.String() != "UTC" {
		t.Errorf("Location() = %s, want UTC", got)
	}
}
