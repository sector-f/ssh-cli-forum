package tui

import (
	"reflect"
	"testing"
	"unicode/utf8"
)

func TestSplitCommandQuotedArguments(t *testing.T) {
	got, err := splitCommand(`board create general "General Discussion" "All threads here"`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"board", "create", "general", "General Discussion", "All threads here"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("splitCommand() = %#v, want %#v", got, want)
	}
}

func TestSplitCommandRejectsUnterminatedQuote(t *testing.T) {
	if _, err := splitCommand(`board create general "General Discussion`); err == nil {
		t.Fatal("expected unterminated quote error")
	}
}

func TestTruncateCountsRunes(t *testing.T) {
	tests := []struct {
		in   string
		max  int
		want string
	}{
		{"short", 10, "short"},
		{"exactly10!", 10, "exactly10!"},
		{"this is too long", 10, "this is..."},
		{"ééééééééééé", 10, "ééééééé..."}, // 11 two-byte runes; a byte slice would split one
		{"日本語日本語日本語日本", 10, "日本語日本語日..."},
	}
	for _, tc := range tests {
		got := truncate(tc.in, tc.max)
		if got != tc.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("truncate(%q, %d) = %q is not valid UTF-8", tc.in, tc.max, got)
		}
	}
}
