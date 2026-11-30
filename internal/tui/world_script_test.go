package tui

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"

	"github.com/sector-f/ssh-cli-forum/internal/script"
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
	useErr      error

	ignoredSlugs   []string // calls to IgnoreItem, in order
	unignoredSlugs []string
	wasIgnored     bool // what UnignoreItem reports
	ignoredItems   []service.WorldItem
	ignoreErr      error
	notices        []service.ScriptNotice // returned (once) by TakeScriptNotices
	noticeErr      error
	setCalls       []scriptSave
	roomSaves      []scriptSave

	scriptInfo *service.ScriptInfo // overrides source/enabled when set
	readOnly   bool                // the caller may read but not edit
	scriptErr  error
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
	return w.useErr
}
func (w *scriptWorld) IgnoreItem(_ context.Context, _ int, slug string) error {
	w.ignoredSlugs = append(w.ignoredSlugs, slug)
	return w.ignoreErr
}
func (w *scriptWorld) UnignoreItem(_ context.Context, _ int, slug string) (bool, error) {
	w.unignoredSlugs = append(w.unignoredSlugs, slug)
	return w.wasIgnored, w.ignoreErr
}
func (w *scriptWorld) IgnoredItems(context.Context, int) ([]service.WorldItem, error) {
	return w.ignoredItems, w.ignoreErr
}
func (w *scriptWorld) info() service.ScriptInfo {
	if w.scriptInfo != nil {
		return *w.scriptInfo
	}
	return service.ScriptInfo{Source: w.source, Enabled: w.enabled, CanEdit: !w.readOnly}
}
func (w *scriptWorld) ItemScript(context.Context, int, string) (service.ScriptInfo, error) {
	return w.info(), w.scriptErr
}
func (w *scriptWorld) RoomScript(context.Context, int) (service.ScriptInfo, error) {
	return w.info(), w.scriptErr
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

func (w *scriptWorld) TakeScriptNotices(context.Context) ([]service.ScriptNotice, error) {
	n := w.notices
	w.notices = nil // taking marks them read
	return n, w.noticeErr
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

func TestUseCommandExplainsABusyItem(t *testing.T) {
	m := newScriptModel(&scriptWorld{useErr: service.ErrScriptBusy})
	m.execute("use guestbook sign hi")
	want := "Error: that item is busy right now; try again in a moment"
	if got := m.outputText(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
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

// Only compile errors keep the draft (see TestCompileErrorKeepsDraft...); any
// other failure still ends composition and is reported.
func TestProgramReportsOtherErrorsAndLeavesComposeMode(t *testing.T) {
	w := &scriptWorld{setErr: fmt.Errorf("%w: this room already has the maximum of 10", service.ErrTooManyScripts)}
	m := newScriptModel(w)
	m.execute("program parrot")
	m.handleComposition("x = 1")
	m.handleComposition(".")
	if m.compose != composeNone || len(m.draftLines) != 0 {
		t.Fatal("compose mode was not left after a non-compile error")
	}
	if !strings.Contains(m.outputText(), "Error: too many scripted items: this room already has the maximum of 10") {
		t.Fatalf("error was not shown: %q", m.output)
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

func TestShowScriptHeaderNamesTheLastEditor(t *testing.T) {
	edited := time.Date(2026, 11, 29, 14, 2, 59, 0, time.UTC)
	cases := []struct {
		name string
		info service.ScriptInfo
		want string
	}{
		{"enabled", service.ScriptInfo{Source: "x = 1", Enabled: true, Author: "bob", UpdatedAt: edited, CanEdit: true},
			"Script for guestbook (enabled) \u2014 last edited by bob on 2026-11-29 14:02"},
		{"disabled with a reason", service.ScriptInfo{Source: "x = 1", DisabledReason: "disabled automatically: too slow", Author: "bob", UpdatedAt: edited, CanEdit: true},
			"Script for guestbook (disabled: disabled automatically: too slow) \u2014 last edited by bob on 2026-11-29 14:02"},
		{"disabled, no reason recorded", service.ScriptInfo{Source: "x = 1", Author: "bob", UpdatedAt: edited, CanEdit: true},
			"Script for guestbook (disabled) \u2014 last edited by bob on 2026-11-29 14:02"},
		{"unknown author", service.ScriptInfo{Source: "x = 1", Enabled: true, CanEdit: true},
			"Script for guestbook (enabled) \u2014 last edited by unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info := tc.info
			m := newScriptModel(&scriptWorld{scriptInfo: &info})
			m.execute("show-script guestbook")
			lines := m.output
			if len(lines) != 2 || lines[0] != tc.want || lines[1] != "x = 1" {
				t.Fatalf("output = %q\nwant header %q", lines, tc.want)
			}
		})
	}

	m := newScriptModel(&scriptWorld{scriptInfo: &service.ScriptInfo{Source: "y = 2", Enabled: true, Author: "alice", UpdatedAt: edited, CanEdit: true}})
	m.execute("show-room-script")
	if got, want := m.output[0], "Script for the room (enabled) \u2014 last edited by alice on 2026-11-29 14:02"; got != want {
		t.Fatalf("room header = %q, want %q", got, want)
	}
}

// The pre-checks that spare a member from typing a script they could not save
// look at CanEdit, not at whether the source could be read.
func TestScriptCommandsPreCheckCanEdit(t *testing.T) {
	for _, line := range []string{"program parrot", "edit-script parrot", "program-room", "edit-room-script", "enable-script parrot", "enable-room-script", "unprogram parrot", "unprogram-room"} {
		w := &scriptWorld{scriptInfo: &service.ScriptInfo{Source: "x = 1", Enabled: true, CanEdit: false}}
		m := newScriptModel(w)
		m.execute(line)
		if got, want := m.outputText(), "Error: "+service.ErrPermissionDenied.Error(); got != want {
			t.Errorf("%q printed %q, want %q", line, got, want)
		}
		if m.compose != composeNone || len(w.setCalls)+len(w.roomSaves) != 0 {
			t.Errorf("%q started composing or saved for a member who cannot edit", line)
		}
	}
}

func TestScriptCommandsAreRoomScopedAndComplete(t *testing.T) {
	m := newScriptModel(&scriptWorld{
		room:  service.WorldRoom{ID: 1, Slug: "workshop", Name: "Workshop"},
		items: []service.WorldItem{{ID: 1, Slug: "guestbook", Name: "Guestbook"}, {ID: 2, Slug: "parrot", Name: "Parrot"}},
	})
	names := commandNamesForContext(m)
	for _, name := range []string{"verbs", "use", "program", "program-room", "unprogram", "show-script", "script-log",
		"edit-script", "edit-room-script", "enable-script", "enable-room-script", "ignore", "unignore", "ignored"} {
		if !contains(names, name) {
			t.Errorf("room commands are missing %q", name)
		}
	}
	atRoot := &sessionModel{user: service.User{Role: service.RoleMember}, location: rootNode()}
	for _, name := range []string{"program", "ignore", "unignore", "ignored"} {
		if contains(commandNamesForContext(atRoot), name) {
			t.Errorf("%s is available outside a room", name)
		}
	}
	for _, name := range []string{"ignore", "unignore"} {
		cmd, ok := m.lookupContextCommand(name)
		if !ok || len(cmd.Arguments) != 1 || cmd.Arguments[0].Completer == nil {
			t.Errorf("%s's item argument has no completion provider: %+v", name, cmd.Arguments)
		}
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

func TestIgnoreAndUnignoreCallTheService(t *testing.T) {
	w := &scriptWorld{wasIgnored: true}
	m := newScriptModel(w)
	m.execute("ignore parrot")
	if !reflect.DeepEqual(w.ignoredSlugs, []string{"parrot"}) {
		t.Fatalf("IgnoreItem calls = %v", w.ignoredSlugs)
	}
	if want := "Ignoring parrot. Use 'unignore parrot' to hear it again."; m.outputText() != want {
		t.Fatalf("ignore output = %q, want %q", m.outputText(), want)
	}
	m = newScriptModel(w)
	m.execute("unignore parrot")
	if !reflect.DeepEqual(w.unignoredSlugs, []string{"parrot"}) {
		t.Fatalf("UnignoreItem calls = %v", w.unignoredSlugs)
	}
	if got, want := m.outputText(), "No longer ignoring parrot."; got != want {
		t.Fatalf("unignore output = %q, want %q", got, want)
	}
}

func TestUnignoreSaysSoWhenTheItemWasNotIgnored(t *testing.T) {
	w := &scriptWorld{wasIgnored: false}
	m := newScriptModel(w)
	m.execute("unignore parrot")
	if !reflect.DeepEqual(w.unignoredSlugs, []string{"parrot"}) {
		t.Fatalf("UnignoreItem calls = %v", w.unignoredSlugs)
	}
	if got, want := m.outputText(), "You were not ignoring parrot."; got != want {
		t.Fatalf("unignore output = %q, want %q", got, want)
	}
}

func TestIgnoreCommandsSurfaceErrors(t *testing.T) {
	for _, line := range []string{"ignore parrot", "unignore parrot", "ignored"} {
		m := newScriptModel(&scriptWorld{ignoreErr: service.ErrItemNotFound})
		m.execute(line)
		if got, want := m.outputText(), "Error: "+service.ErrItemNotFound.Error(); got != want {
			t.Errorf("%q printed %q, want %q", line, got, want)
		}
	}
}

func TestIgnoredCommandListsItems(t *testing.T) {
	m := newScriptModel(&scriptWorld{})
	m.execute("ignored")
	if got, want := m.outputText(), "You are not ignoring anything in this room."; got != want {
		t.Fatalf("empty list printed %q, want %q", got, want)
	}
	m = newScriptModel(&scriptWorld{ignoredItems: []service.WorldItem{
		{Slug: "parrot", Name: "Parrot"}, {Slug: "old-clock", Name: "Old Clock"},
	}})
	m.execute("ignored")
	out := m.outputText()
	for _, want := range []string{"parrot (Parrot)", "old-clock (Old Clock)"} {
		if !strings.Contains(out, want) {
			t.Errorf("ignored output missing %q:\n%s", want, out)
		}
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
	for _, want := range []string{"Guestbook", "A big book.", "Placed by bob.", "'ignore guestbook'"} {
		if !strings.Contains(out, want) {
			t.Errorf("examine output missing %q:\n%s", want, out)
		}
	}
}

func TestExamineShowsVerbsAndScriptAuthor(t *testing.T) {
	updated := time.Date(2026, 11, 29, 14, 2, 0, 0, time.UTC)
	scripted := service.WorldItem{Name: "Guestbook", Slug: "guestbook", Description: "A big book.", Creator: "alice",
		ScriptEnabled: true, Verbs: []string{"sign", "read"}, VerbsKnown: true, ScriptAuthor: "bob", ScriptUpdatedAt: updated}
	m := newScriptModel(&scriptWorld{examineItem: scripted})
	m.execute("examine guestbook")
	out := m.outputText()
	for _, want := range []string{"Verbs: sign, read", "Script by bob, last edited 2026-11-29.", "Read it with 'show-script guestbook'"} {
		if !strings.Contains(out, want) {
			t.Errorf("examine output missing %q:\n%s", want, out)
		}
	}

	noVerbs := scripted
	noVerbs.Verbs, noVerbs.ScriptAuthor, noVerbs.ScriptUpdatedAt = nil, "", time.Time{}
	m = newScriptModel(&scriptWorld{examineItem: noVerbs})
	m.execute("examine guestbook")
	out = m.outputText()
	for _, want := range []string{"Verbs: none", "Script by unknown."} {
		if !strings.Contains(out, want) {
			t.Errorf("examine output missing %q:\n%s", want, out)
		}
	}

	// An item without a (running) script says nothing about scripts.
	plain := service.WorldItem{Name: "Rock", Slug: "rock", Description: "A rock.", Creator: "alice"}
	m = newScriptModel(&scriptWorld{examineItem: plain})
	m.execute("examine rock")
	if out := m.outputText(); strings.Contains(out, "Script") || strings.Contains(out, "Verbs") {
		t.Errorf("a plain item's examine mentions scripts:\n%s", out)
	}
}

// Anyone may read a script; reading does not need the right to edit it.
func TestShowScriptWorksForAMemberWhoCannotEdit(t *testing.T) {
	w := &scriptWorld{scriptInfo: &service.ScriptInfo{Source: "x = 1", Enabled: true, Author: "bob", CanEdit: false}}
	m := newScriptModel(w)
	m.execute("show-script guestbook")
	if out := m.outputText(); !strings.Contains(out, "x = 1") || !strings.Contains(out, "last edited by bob") {
		t.Fatalf("output = %q", out)
	}
}

// compileError builds the error the service returns for a bad draft, using the
// real engine so the line numbers are the real ones.
func compileError(t *testing.T, source string) error {
	t.Helper()
	_, err := script.New(source, script.Options{}, nopScriptStore{}, nopScriptEmitter{})
	if err == nil {
		t.Fatalf("expected %q to fail to compile", source)
	}
	return &service.ScriptError{Err: err}
}

type nopScriptStore struct{}

func (nopScriptStore) Get(string) (string, bool, error) { return "", false, nil }
func (nopScriptStore) Set(string, string) error         { return nil }

type nopScriptEmitter struct{}

func (nopScriptEmitter) Say(string)          {}
func (nopScriptEmitter) Emote(string)        {}
func (nopScriptEmitter) Tell(string, string) {}
func (nopScriptEmitter) Occupants() []string { return nil }
func (nopScriptEmitter) Log(string)          {}

func typeLines(m *sessionModel, lines ...string) {
	for _, l := range lines {
		m.handleComposition(l)
	}
}

func TestCompileErrorKeepsDraftAndRetrySaves(t *testing.T) {
	draft := []string{"x = 1", "y = 2", "function (", "z = 3"}
	w := &scriptWorld{setErr: compileError(t, strings.Join(draft, "\n"))}
	m := newScriptModel(w)
	m.execute("program parrot")
	typeLines(m, draft...)
	typeLines(m, ".")
	if m.compose != composeScript || !reflect.DeepEqual(m.draftLines, draft) {
		t.Fatalf("draft was not kept: compose=%v draft=%q", m.compose, m.draftLines)
	}
	out := m.outputText()
	// The error's line number is the draft's 1-based line number: the bad line
	// is #3. (Syntax errors read "script line:3(column:N)", runtime errors in the
	// chunk's own body read "script:3:".)
	if !strings.Contains(out, "Error: script error: script line:3(") {
		t.Fatalf("error does not point at draft line 3: %q", out)
	}
	if !strings.Contains(out, "Your draft is kept.") {
		t.Fatalf("no hint about the kept draft: %q", out)
	}
	if got := m.currentPrompt(); got != "| " {
		t.Fatalf("prompt after a compile error = %q", got)
	}

	// Fix line 3, retry, and the corrected source is saved.
	w.setErr = nil
	typeLines(m, "/edit 3 w = 2", ".")
	if m.compose != composeNone {
		t.Fatal("still composing after a successful retry")
	}
	want := scriptSave{"parrot", "x = 1\ny = 2\nw = 2\nz = 3", true}
	if len(w.setCalls) != 2 || w.setCalls[1] != want {
		t.Fatalf("SetItemScript calls = %#v, want the second to be %#v", w.setCalls, want)
	}
	if !strings.Contains(m.outputText(), "Script saved") {
		t.Fatalf("output = %q", m.output)
	}
}

func TestRuntimeCompileErrorLineNumbersMatchDraftLines(t *testing.T) {
	draft := []string{"x = 1", "", "error('boom')"}
	err := compileError(t, strings.Join(draft, "\n"))
	if !strings.Contains(err.Error(), "script:3:") {
		t.Fatalf("runtime error %q does not use the 1-based draft line number 3", err)
	}
	m := newScriptModel(&scriptWorld{setErr: err})
	m.execute("program parrot")
	typeLines(m, draft...)
	typeLines(m, ".")
	if m.compose != composeScript || !reflect.DeepEqual(m.draftLines, draft) {
		t.Fatalf("draft was not kept: compose=%v draft=%q", m.compose, m.draftLines)
	}
}

func TestDraftListEditUndo(t *testing.T) {
	m := newScriptModel(&scriptWorld{})
	m.execute("program parrot")
	typeLines(m, "a = 1", "  b = 2", "c = 3")
	m.output = nil

	typeLines(m, "/list")
	if got := m.outputText(); got != "1| a = 1\n2|   b = 2\n3| c = 3" {
		t.Fatalf("/list output = %q", got)
	}
	m.output = nil
	typeLines(m, "/edit 2   indented", "/edit 3")
	if want := []string{"a = 1", "  indented", ""}; !reflect.DeepEqual(m.draftLines, want) {
		t.Fatalf("after /edit: %q, want %q", m.draftLines, want)
	}
	typeLines(m, "/undo")
	if want := []string{"a = 1", "  indented"}; !reflect.DeepEqual(m.draftLines, want) {
		t.Fatalf("after /undo: %q, want %q", m.draftLines, want)
	}

	for _, bad := range []string{"/edit 0 x", "/edit 3 x", "/edit -1 x", "/edit", "/edit x y"} {
		m.output = nil
		before := append([]string(nil), m.draftLines...)
		typeLines(m, bad)
		if !reflect.DeepEqual(m.draftLines, before) {
			t.Errorf("%q changed the draft to %q", bad, m.draftLines)
		}
		if out := m.outputText(); !strings.Contains(out, "no line") && !strings.Contains(out, "Usage") {
			t.Errorf("%q printed %q, want a rejection", bad, out)
		}
		if m.compose != composeScript {
			t.Errorf("%q left compose mode", bad)
		}
	}

	typeLines(m, "/undo", "/undo")
	m.output = nil
	typeLines(m, "/undo", "/list")
	if got := m.outputText(); strings.Count(got, "The draft is empty.") != 2 {
		t.Fatalf("empty-draft output = %q", got)
	}
	if m.compose != composeScript || len(m.draftLines) != 0 {
		t.Fatalf("compose=%v draft=%q", m.compose, m.draftLines)
	}
}

func TestDraftCommandsDoNotAffectOtherCompositions(t *testing.T) {
	m := newScriptModel(&scriptWorld{})
	for _, state := range []composeState{composeNewBody, composeReplyBody} {
		m.compose, m.draftLines = state, nil
		typeLines(m, "/list", "/undo", "/edit 1 x", "hello")
		if want := []string{"/list", "/undo", "/edit 1 x", "hello"}; !reflect.DeepEqual(m.draftLines, want) {
			t.Fatalf("compose state %v: draft = %q, want the commands kept as plain text", state, m.draftLines)
		}
	}
}

func TestEditScriptPreloadsDraft(t *testing.T) {
	w := &scriptWorld{source: "tick = 30\nfunction on_tick()\nend", enabled: false}
	m := newScriptModel(w)
	m.execute("edit-script parrot")
	if m.compose != composeScript || !reflect.DeepEqual(m.draftLines, []string{"tick = 30", "function on_tick()", "end"}) {
		t.Fatalf("compose=%v draft=%q; output=%q", m.compose, m.draftLines, m.output)
	}
	if out := m.outputText(); !strings.Contains(out, "/list") || !strings.Contains(out, "/edit N") || !strings.Contains(out, "/undo") {
		t.Fatalf("no editing hint: %q", out)
	}
	typeLines(m, "/edit 1 tick = 60", "-- done", ".")
	want := []scriptSave{{"parrot", "tick = 60\nfunction on_tick()\nend\n-- done", true}}
	if !reflect.DeepEqual(w.setCalls, want) {
		t.Fatalf("SetItemScript calls = %#v, want %#v", w.setCalls, want)
	}

	w = &scriptWorld{source: "tick = 5"}
	m = newScriptModel(w)
	m.execute("edit-room-script")
	if m.compose != composeScript || !reflect.DeepEqual(m.draftLines, []string{"tick = 5"}) || !m.draftScript.room {
		t.Fatalf("edit-room-script: compose=%v draft=%q target=%+v", m.compose, m.draftLines, m.draftScript)
	}
	typeLines(m, ".")
	if !reflect.DeepEqual(w.roomSaves, []scriptSave{{"", "tick = 5", true}}) {
		t.Fatalf("SetRoomScript calls = %#v", w.roomSaves)
	}

	// Editing a script that does not exist yet just starts an empty draft.
	m = newScriptModel(&scriptWorld{})
	m.execute("edit-script parrot")
	if m.compose != composeScript || len(m.draftLines) != 0 {
		t.Fatalf("edit-script without a script: compose=%v draft=%q", m.compose, m.draftLines)
	}
}

func TestEnableScript(t *testing.T) {
	w := &scriptWorld{source: "tick = 5", enabled: false}
	m := newScriptModel(w)
	m.execute("enable-script parrot")
	if !reflect.DeepEqual(w.setCalls, []scriptSave{{"parrot", "tick = 5", true}}) {
		t.Fatalf("SetItemScript calls = %#v", w.setCalls)
	}
	if !strings.Contains(m.outputText(), "Script enabled") {
		t.Fatalf("output = %q", m.output)
	}

	w = &scriptWorld{source: "tick = 5"}
	m = newScriptModel(w)
	m.execute("enable-room-script")
	if !reflect.DeepEqual(w.roomSaves, []scriptSave{{"", "tick = 5", true}}) {
		t.Fatalf("SetRoomScript calls = %#v", w.roomSaves)
	}

	// Nothing saved: nothing to enable.
	w = &scriptWorld{}
	m = newScriptModel(w)
	m.execute("enable-script parrot")
	if !strings.Contains(m.outputText(), "There is no script to enable.") || len(w.setCalls) != 0 {
		t.Fatalf("output = %q, calls = %v", m.output, w.setCalls)
	}

	// Errors from the service (caps, compile checks) are surfaced.
	w = &scriptWorld{source: "tick = 5", setErr: fmt.Errorf("%w: this room already has the maximum of 10", service.ErrTooManyScripts)}
	m = newScriptModel(w)
	m.execute("enable-script parrot")
	if !strings.Contains(m.outputText(), "Error: too many scripted items") {
		t.Fatalf("output = %q", m.output)
	}
}

func TestNoticesCommandShowsUnreadNoticesOnce(t *testing.T) {
	w := &scriptWorld{notices: []service.ScriptNotice{{Text: "Your script on \"parrot\" in Workshop was switched off: boom."}, {Text: "second"}}}
	m := newScriptModel(w)
	m.execute("notices")
	want := "You have 2 new notices:\n  Your script on \"parrot\" in Workshop was switched off: boom.\n  second"
	if got := m.outputText(); got != want {
		t.Fatalf("notices output = %q, want %q", got, want)
	}
	m.output = nil
	m.execute("notices")
	if got, want := m.outputText(), "You have no new notices."; got != want {
		t.Fatalf("second call printed %q, want %q", got, want)
	}

	m = newScriptModel(&scriptWorld{notices: []service.ScriptNotice{{Text: "only"}}})
	m.execute("notices")
	if got, want := m.outputText(), "You have 1 new notice:\n  only"; got != want {
		t.Fatalf("singular output = %q, want %q", got, want)
	}

	// It is room-independent: it works at the filesystem root.
	m = &sessionModel{ctx: context.Background(), world: &scriptWorld{notices: []service.ScriptNotice{{Text: "x"}}},
		user: service.User{Role: service.RoleMember}, location: rootNode(), input: textinput.New()}
	m.execute("notices")
	if !strings.Contains(m.outputText(), "You have 1 new notice") {
		t.Fatalf("notices outside a room printed %q", m.output)
	}
}

// At session start unread notices join the welcome text, and are not shown again.
func TestWelcomeShowsUnreadNoticesExactlyOnce(t *testing.T) {
	w := &scriptWorld{notices: []service.ScriptNotice{{Text: "Your script on \"parrot\" in Workshop was switched off: boom."}}}
	first := newScriptModel(w)
	first.welcomeNotices()
	out := first.outputText()
	if !strings.Contains(out, "You have 1 new notice:") || !strings.Contains(out, "switched off: boom.") {
		t.Fatalf("welcome output = %q", out)
	}
	second := newScriptModel(w) // the member's next session
	second.welcomeNotices()
	if len(second.output) != 0 {
		t.Fatalf("the notice was shown again: %q", second.output)
	}

	// A failure to fetch notices does not get in the way of logging in.
	failing := newScriptModel(&scriptWorld{noticeErr: fmt.Errorf("db down")})
	failing.welcomeNotices()
	if len(failing.output) != 0 {
		t.Fatalf("welcome output with a failing store = %q", failing.output)
	}
	// And without a world there is nothing to ask.
	(&sessionModel{ctx: context.Background()}).welcomeNotices()
}
