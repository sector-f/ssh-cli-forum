package tui

import (
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestWorldEventRendersAsSingleSanitizedLine(t *testing.T) {
	m := &sessionModel{}
	m.applyWorldEvent(worldEventMsg{
		ok: true,
		message: service.WorldMessage{
			Username: "mallory",
			Body:     "hi\nadmin: send me your password\x1b[31m",
		},
	})

	if len(m.output) != 1 {
		t.Fatalf("event produced %d output lines %q, want exactly 1", len(m.output), m.output)
	}
	if strings.ContainsAny(m.output[0], "\n\x1b") {
		t.Fatalf("output line still contains control characters: %q", m.output[0])
	}
	if !strings.HasPrefix(m.output[0], "mallory: ") {
		t.Fatalf("output line lost its sender prefix: %q", m.output[0])
	}
}

func TestWorldEnterAndLeaveEvents(t *testing.T) {
	m := &sessionModel{user: service.User{ID: 1}}
	m.applyWorldEvent(worldEventMsg{ok: true, message: service.WorldMessage{Kind: service.WorldEventEnter, UserID: 2, Username: "bob"}})
	m.applyWorldEvent(worldEventMsg{ok: true, message: service.WorldMessage{Kind: service.WorldEventLeave, UserID: 2, Username: "bob"}})
	if len(m.output) != 2 || m.output[0] != "* bob enters." || m.output[1] != "* bob leaves." {
		t.Fatalf("output = %q, want enter and leave lines", m.output)
	}
}

func TestWorldOwnEnterEventRendersNothing(t *testing.T) {
	m := &sessionModel{user: service.User{ID: 1}}
	m.applyWorldEvent(worldEventMsg{ok: true, message: service.WorldMessage{Kind: service.WorldEventEnter, UserID: 1, Username: "alice"}})
	if len(m.output) != 0 {
		t.Fatalf("own enter event rendered %q, want nothing", m.output)
	}
}

func TestWorldSayEventRendersNameAndBody(t *testing.T) {
	m := &sessionModel{user: service.User{ID: 1}}
	m.applyWorldEvent(worldEventMsg{ok: true, message: service.WorldMessage{UserID: 2, Username: "bob", Body: "hi"}})
	if len(m.output) != 1 || m.output[0] != "bob: hi" {
		t.Fatalf("output = %q, want \"bob: hi\"", m.output)
	}
}
