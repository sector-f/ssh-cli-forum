package shell

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSplitCommand(t *testing.T) {
	for _, test := range []struct {
		line string
		want []string
	}{
		{`place-item "strange device" "a description"`, []string{"place-item", "strange device", "a description"}},
		{`say "a \"quoted\" word" 'it\'s'`, []string{"say", `a "quoted" word`, "it's"}},
		{`place-item ""`, []string{"place-item", ""}},
		{`board create general "General Discussion" "All threads here"`, []string{"board", "create", "general", "General Discussion", "All threads here"}},
	} {
		got, err := splitCommand(test.line)
		if err != nil || !reflect.DeepEqual(got, test.want) {
			t.Errorf("splitCommand(%q) = %#v, %v; want %#v", test.line, got, err, test.want)
		}
	}
	if _, err := splitCommand(`say "unfinished`); err == nil {
		t.Error("splitCommand accepted an unterminated quote")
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
