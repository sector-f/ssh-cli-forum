package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// Every forumctl error is printed exactly once, on stderr, with a non-zero exit
// code: cobra's own printing is silenced so main's is the only one.
func TestEveryErrorIsPrintedOnceOnStderr(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forum.db")
	var out, errOut bytes.Buffer
	if code := execute([]string{"--db", path, "db", "migrate"}, &out, &errOut); code != 0 || errOut.Len() != 0 {
		t.Fatalf("migrate = %d, stderr %q", code, errOut.String())
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"an error from a command", []string{"world", "scripts", "disable", "nowhere"}, "room not found"},
		{"an unknown flag", []string{"world", "scripts", "status", "--nope"}, "unknown flag: --nope"},
		{"too many arguments", []string{"world", "scripts", "status", "extra"}, "unknown command"},
		{"an unknown command", []string{"frobnicate"}, "unknown command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := execute(append([]string{"--db", path}, tc.args...), &stdout, &stderr)
			if code == 0 {
				t.Fatal("exit code 0 for a failing command")
			}
			if got := strings.Count(stderr.String(), "Error:"); got != 1 {
				t.Fatalf("stderr has %d error lines, want exactly one:\n%s", got, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr.String(), tc.want)
			}
			if strings.Count(stderr.String()+stdout.String(), tc.want) != 1 {
				t.Fatalf("the message %q appears more than once:\nstdout %q\nstderr %q", tc.want, stdout.String(), stderr.String())
			}
			if strings.Contains(stdout.String()+stderr.String(), "Usage:") {
				t.Fatalf("usage was printed:\n%s", stderr.String())
			}
		})
	}
}
