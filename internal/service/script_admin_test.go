package service

import (
	"errors"
	"testing"
)

func TestParseScriptTarget(t *testing.T) {
	good := map[string]ScriptTarget{
		"workshop":              {RoomSlug: "workshop"},
		"workshop/lamp":         {RoomSlug: "workshop", ItemSlug: "lamp"},
		"  Workshop / Big Lamp": {RoomSlug: "workshop", ItemSlug: "big-lamp"},
		"Community Lounge":      {RoomSlug: "community-lounge"},
	}
	for in, want := range good {
		got, err := ParseScriptTarget(in)
		if err != nil || got != want {
			t.Errorf("ParseScriptTarget(%q) = %+v, %v; want %+v", in, got, err, want)
		}
		if _, err := ParseScriptTarget(got.String()); err != nil {
			t.Errorf("%q does not round trip: %v", got.String(), err)
		}
	}
	for _, in := range []string{"", "  ", "/", "workshop/", "/lamp", "a/b/c", "!!!", "workshop/???"} {
		if _, err := ParseScriptTarget(in); !errors.Is(err, ErrScriptTargetInvalid) {
			t.Errorf("ParseScriptTarget(%q) = %v, want ErrScriptTargetInvalid", in, err)
		}
	}
}
