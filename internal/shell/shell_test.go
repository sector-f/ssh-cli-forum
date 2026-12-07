package shell

import (
	"context"
	"reflect"
	"strings"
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

func TestServeRunsCommandsUntilExitAndSavesOnlyCommandsToHistory(t *testing.T) {
	f := newTestForum(t, "alice")
	m := f.model("alice")
	check(t, f.store.CreateBoard(context.Background(), "general", "General", ""))
	// "new" asks for a title and a body, which must not reach history.
	m.readLine = typing("cd /boards/general", "", "new", "Title", "Body", ".", "pwd", "exit", "pwd")
	var history []string
	m.serve(context.Background(), func(line string) { history = append(history, line) })

	if want := []string{"cd /boards/general", "new", "pwd", "exit"}; !reflect.DeepEqual(history, want) {
		t.Errorf("history = %q, want %q", history, want)
	}
	out := take(m)
	for _, want := range []string{"Welcome, alice.", "Thread created: [1]", "Disconnecting."} {
		if !strings.Contains(out, want) {
			t.Errorf("session output is missing %q:\n%s", want, out)
		}
	}
}

func TestServeEndsWhenInputEnds(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	m.readLine = typing("pwd") // then Ctrl-D
	m.serve(context.Background(), func(string) {})
	if !strings.Contains(take(m), "/") {
		t.Error("the command before the end of input did not run")
	}
}
