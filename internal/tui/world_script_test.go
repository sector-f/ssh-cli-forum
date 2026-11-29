package tui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// scriptWorld records scripting calls and returns canned results.
type scriptWorld struct {
	service.WorldAccess
	room  service.WorldRoom
	items []service.WorldItem

	verbs       []string
	examined    []string
	examineItem service.WorldItem
	setErr      error
	source      string
	enabled     bool
	logLines    []string
	usedSlug    string
	usedVerb    string
	usedArgs    []string
	setCalls    []scriptSave
	roomSaves   []scriptSave
}

type scriptSave struct {
	slug, source string
	enabled      bool
}

func (w *scriptWorld) GetRoomBySlug(context.Context, string) (service.WorldRoom, error) {
	return w.room, nil
}
func (w *scriptWorld) ListItems(context.Context, int) ([]service.WorldItem, error) {
	return w.items, nil
}
func (w *scriptWorld) ListDoors(context.Context, int) ([]service.WorldDoor, error) { return nil, nil }
func (w *scriptWorld) Occupants(context.Context, int) ([]service.WorldOccupant, error) {
	return nil, nil
}
func (w *scriptWorld) ExamineItem(_ context.Context, _ int, slug string) (service.WorldItem, error) {
	w.examined = append(w.examined, slug)
	return w.examineItem, nil
}
func (w *scriptWorld) ItemVerbs(context.Context, int, string) ([]string, error) { return w.verbs, nil }
func (w *scriptWorld) UseItem(_ context.Context, _ int, slug, verb string, args []string) error {
	w.usedSlug, w.usedVerb, w.usedArgs = slug, verb, args
	return nil
}
func (w *scriptWorld) ItemScript(context.Context, int, string) (string, bool, error) {
	return w.source, w.enabled, nil
}
func (w *scriptWorld) RoomScript(context.Context, int) (string, bool, error) {
	return w.source, w.enabled, nil
}
func (w *scriptWorld) SetItemScript(_ context.Context, _ int, slug, source string, enabled bool) error {
	w.setCalls = append(w.setCalls, scriptSave{slug, source, enabled})
	return w.setErr
}
func (w *scriptWorld) SetRoomScript(_ context.Context, _ int, source string, enabled bool) error {
	w.roomSaves = append(w.roomSaves, scriptSave{"", source, enabled})
	return w.setErr
}
func (w *scriptWorld) ItemScriptLog(context.Context, int, string) ([]string, error) {
	return w.logLines, nil
}

func newScriptModel(world *scriptWorld) *sessionModel {
	root := rootNode()
	worldDir := &pathNode{name: "world", object: worldDirectory{}, parent: root}
	rooms := &pathNode{name: "rooms", object: roomsDirectory{}, parent: worldDir}
	room := &pathNode{name: "workshop", object: roomObject{id: 1, slug: "workshop"}, parent: rooms}
	return &sessionModel{
		ctx:      context.Background(),
		world:    world,
		user:     service.User{ID: 1, Username: "alice", Role: service.RoleMember},
		location: room,
		input:    textinput.New(),
	}
}

func (m *sessionModel) outputText() string { return strings.Join(m.output, "\n") }

func TestVerbsCommandListsVerbs(t *testing.T) {
	m := newScriptModel(&scriptWorld{verbs: []string{"buy", "sign"}})
	m.execute("verbs guestbook")
	if !strings.Contains(m.outputText(), "Verbs: buy, sign") {
		t.Fatalf("output = %q", m.output)
	}

	m = newScriptModel(&scriptWorld{})
	m.execute("verbs rock")
	if !strings.Contains(m.outputText(), "This item has no verbs.") {
		t.Fatalf("output = %q", m.output)
	}
}

func TestUseCommandPassesVerbAndArguments(t *testing.T) {
	w := &scriptWorld{}
	m := newScriptModel(w)
	m.execute("use guestbook sign a b c")
	if w.usedSlug != "guestbook" || w.usedVerb != "sign" || !reflect.DeepEqual(w.usedArgs, []string{"a", "b", "c"}) {
		t.Fatalf("UseItem(%q, %q, %q)", w.usedSlug, w.usedVerb, w.usedArgs)
	}
	if len(m.output) != 0 {
		t.Fatalf("use printed %q, want nothing (output arrives as world events)", m.output)
	}
}

func TestProgramComposesAndSavesScript(t *testing.T) {
	w := &scriptWorld{}
	m := newScriptModel(w)
	m.execute("program parrot")
	if m.compose != composeScript {
		t.Fatalf("program did not enter script compose mode; output = %q", m.output)
	}
	if got := m.currentPrompt(); got != "| " {
		t.Fatalf("compose prompt = %q", got)
	}
	for _, line := range []string{"tick = 30", "function on_tick()", "  room.say(\"hi\")", "end", "..", "."} {
		m.handleComposition(line)
	}
	if m.compose != composeNone {
		t.Fatal("a lone '.' did not finish composition")
	}
	want := []scriptSave{{"parrot", "tick = 30\nfunction on_tick()\n  room.say(\"hi\")\nend\n.", true}}
	if !reflect.DeepEqual(w.setCalls, want) {
		t.Fatalf("SetItemScript calls = %#v, want %#v", w.setCalls, want)
	}
	if !strings.Contains(m.outputText(), "Script saved") {
		t.Fatalf("output = %q", m.output)
	}
}

func TestProgramReportsCompileErrorsAndLeavesComposeMode(t *testing.T) {
	w := &scriptWorld{setErr: errors.New("script error: script:1: unexpected symbol")}
	m := newScriptModel(w)
	m.execute("program parrot")
	m.handleComposition("function (")
	m.handleComposition(".")
	if m.compose != composeNone {
		t.Fatal("compose mode was not left after a compile error")
	}
	if !strings.Contains(m.outputText(), "Error: script error: script:1: unexpected symbol") {
		t.Fatalf("compile error was not shown: %q", m.output)
	}
}

func TestProgramCancelDiscardsDraft(t *testing.T) {
	w := &scriptWorld{}
	m := newScriptModel(w)
	m.execute("program-room")
	m.handleComposition("x = 1")
	m.handleComposition("/cancel")
	if m.compose != composeNone || len(w.setCalls)+len(w.roomSaves) != 0 {
		t.Fatalf("cancel saved or stayed composing: compose=%v saves=%v/%v", m.compose, w.setCalls, w.roomSaves)
	}
}

func TestProgramRoomSavesRoomScript(t *testing.T) {
	w := &scriptWorld{}
	m := newScriptModel(w)
	m.execute("program-room")
	m.handleComposition("tick = 60")
	m.handleComposition(".")
	if !reflect.DeepEqual(w.roomSaves, []scriptSave{{"", "tick = 60", true}}) {
		t.Fatalf("SetRoomScript calls = %#v", w.roomSaves)
	}
}

func TestUnprogramDisablesButKeepsSource(t *testing.T) {
	w := &scriptWorld{source: "tick = 5", enabled: true}
	m := newScriptModel(w)
	m.execute("unprogram parrot")
	if !reflect.DeepEqual(w.setCalls, []scriptSave{{"parrot", "tick = 5", false}}) {
		t.Fatalf("SetItemScript calls = %#v", w.setCalls)
	}
}

func TestShowScriptAndLog(t *testing.T) {
	w := &scriptWorld{source: "tick = 5\nlog('x')", enabled: true, logLines: []string{"12:00:00 boom"}}
	m := newScriptModel(w)
	m.execute("show-script parrot")
	if out := m.outputText(); !strings.Contains(out, "(enabled)") || !strings.Contains(out, "tick = 5") {
		t.Fatalf("show-script output = %q", out)
	}
	m = newScriptModel(w)
	m.execute("script-log parrot")
	if !strings.Contains(m.outputText(), "12:00:00 boom") {
		t.Fatalf("script-log output = %q", m.output)
	}
}

func TestScriptCommandsAreRoomScopedAndComplete(t *testing.T) {
	m := newScriptModel(&scriptWorld{
		room:  service.WorldRoom{ID: 1, Slug: "workshop", Name: "Workshop"},
		items: []service.WorldItem{{ID: 1, Slug: "guestbook", Name: "Guestbook"}, {ID: 2, Slug: "parrot", Name: "Parrot"}},
	})
	names := commandNamesForContext(m)
	for _, name := range []string{"verbs", "use", "program", "program-room", "unprogram", "show-script", "script-log"} {
		if !contains(names, name) {
			t.Errorf("room commands are missing %q", name)
		}
	}
	atRoot := &sessionModel{user: service.User{Role: service.RoleMember}, location: rootNode()}
	if contains(commandNamesForContext(atRoot), "program") {
		t.Error("program is available outside a room")
	}

	cmd, ok := m.lookupContextCommand("program")
	if !ok || cmd.Arguments[0].Completer == nil {
		t.Fatalf("program's item argument has no completion provider: %+v", cmd.Arguments)
	}
	candidates, err := cmd.Arguments[0].Completer(m, "g")
	if err != nil || len(candidates) != 2 || candidates[0].Value != "guestbook" || candidates[1].Value != "parrot" {
		t.Fatalf("completion for %q = %+v, %v", "g", candidates, err)
	}
}

func TestExamineCommandUsesExamineItem(t *testing.T) {
	w := &scriptWorld{examineItem: service.WorldItem{Name: "Guestbook", Slug: "guestbook", Description: "A big book.", Creator: "bob", ScriptEnabled: true}}
	m := newScriptModel(w)
	m.execute("examine guestbook")
	if !reflect.DeepEqual(w.examined, []string{"guestbook"}) {
		t.Fatalf("ExamineItem calls = %v", w.examined)
	}
	out := m.outputText()
	for _, want := range []string{"Guestbook", "A big book.", "Placed by bob."} {
		if !strings.Contains(out, want) {
			t.Errorf("examine output missing %q:\n%s", want, out)
		}
	}
}
