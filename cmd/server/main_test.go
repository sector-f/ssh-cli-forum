package main

import "testing"

func TestParseFlagsRejectsPositionalArguments(t *testing.T) {
	if _, err := parseFlags([]string{"unexpected"}); err == nil {
		t.Fatal("parseFlags() error = nil, want error")
	}
}
