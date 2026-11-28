package main

import (
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/app"
)

func TestParseFlagsDefaults(t *testing.T) {
	got, err := parseFlags(nil)
	if err != nil {
		t.Fatalf("parseFlags() error = %v", err)
	}

	want := app.Config{
		ListenAddress: "127.0.0.1:2222",
		DatabasePath:  "./forum.db",
		HostKeyPath:   "id_ed25519",
	}
	if got != want {
		t.Fatalf("parseFlags() = %#v, want %#v", got, want)
	}
}

func TestParseFlagsOverrides(t *testing.T) {
	got, err := parseFlags([]string{
		"--listen", "0.0.0.0:2222",
		"--db", "/var/lib/forum/forum.db",
		"--host-key-path", "/var/lib/forum/id_ed25519",
	})
	if err != nil {
		t.Fatalf("parseFlags() error = %v", err)
	}

	want := app.Config{
		ListenAddress: "0.0.0.0:2222",
		DatabasePath:  "/var/lib/forum/forum.db",
		HostKeyPath:   "/var/lib/forum/id_ed25519",
	}
	if got != want {
		t.Fatalf("parseFlags() = %#v, want %#v", got, want)
	}
}

func TestParseFlagsRejectsPositionalArguments(t *testing.T) {
	if _, err := parseFlags([]string{"unexpected"}); err == nil {
		t.Fatal("parseFlags() error = nil, want error")
	}
}
