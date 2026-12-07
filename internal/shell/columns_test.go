package shell

import (
	"reflect"
	"testing"
)

func TestColumnsLineUpRowsOfDifferentLengths(t *testing.T) {
	got := columns([][]string{
		{"ID", "THREAD", "REPLIES"},
		{"1", "A much longer title", "3"},
		{"22", "Short"},
		{"333", "Mid", "10"},
	})
	want := []string{
		"ID   THREAD               REPLIES",
		"1    A much longer title  3",
		"22   Short",
		"333  Mid                  10",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("columns() =\n%q\nwant\n%q", got, want)
	}
}

func TestColumnsKeepsAligningAcrossAHeadingRow(t *testing.T) {
	got := columns([][]string{
		{"  say <text>", "Say something."},
		{"Rooms:"},
		{""},
		{"  look", "See the room."},
		{"  place-item <name>", "Put an item here."},
	})
	want := []string{
		"  say <text>         Say something.",
		"Rooms:",
		"",
		"  look               See the room.",
		"  place-item <name>  Put an item here.",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("columns() =\n%q\nwant\n%q", got, want)
	}
}

func TestColumnsReplacesTabsInCells(t *testing.T) {
	got := columns([][]string{{"a\tb", "x"}, {"cc", "y"}})
	want := []string{"a b  x", "cc   y"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("columns() = %q, want %q", got, want)
	}
}

func TestColumnsCountsCharactersNotBytes(t *testing.T) {
	got := columns([][]string{{"é", "x"}, {"ab", "y"}})
	want := []string{"é   x", "ab  y"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("columns() = %q, want %q", got, want)
	}
}

func TestColumnsWithNoRows(t *testing.T) {
	if got := columns(nil); len(got) != 0 {
		t.Errorf("columns(nil) = %q, want nothing", got)
	}
}
