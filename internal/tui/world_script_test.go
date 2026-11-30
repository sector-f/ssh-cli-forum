package tui

import (
	"context"
	"errors"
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

	reads  []string // the script reads that were made, in order, as "ItemScript slug" etc.
	logErr error

	itemLookups []string // slugs asked of GetItemBySlug
	said        []string
	policyCalls []string
	policyErr   error
	adminCalls  []string
	adminErr    error
	partial     bool // with adminErr: the admin action got part of the way before failing
	alreadyOff  bool
	scripted    []service.ScriptedObject
	bans        []service.ScriptBan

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
func (w *scriptWorld) ItemScript(_ context.Context, _ int, slug string) (service.ScriptInfo, error) {
	w.reads = append(w.reads, "ItemScript "+slug)
	return w.info(), w.scriptErr
}
func (w *scriptWorld) RoomScript(context.Context, int) (service.ScriptInfo, error) {
	w.reads = append(w.reads, "RoomScript")
	return w.info(), w.scriptErr
}
func (w *scriptWorld) RoomScriptLog(context.Context, int) ([]string, error) {
	w.reads = append(w.reads, "RoomScriptLog")
	return w.logLines, w.logErr
}
func (w *scriptWorld) SetItemScript(_ context.Context, _ int, slug, source string, enabled bool) error {
	w.setCalls = append(w.setCalls, scriptSave{slug, source, enabled})
	return w.setErr
}
func (w *scriptWorld) SetRoomScript(_ context.Context, _ int, source string, enabled bool) error {
	w.roomSaves = append(w.roomSaves, scriptSave{"", source, enabled})
	return w.setErr
}
func (w *scriptWorld) ItemScriptLog(_ context.Context, _ int, slug string) ([]string, error) {
	w.reads = append(w.reads, "ItemScriptLog "+slug)
	return w.logLines, w.logErr
}

func (w *scriptWorld) TakeScriptNotices(context.Context) ([]service.ScriptNotice, error) {
	n := w.notices
	w.notices = nil // taking marks them read
	return n, w.noticeErr
}

// The script administration calls, recorded as "Method arg arg".
func (w *scriptWorld) admin(call string, args ...string) {
	w.adminCalls = append(w.adminCalls, strings.TrimSpace(call+" "+strings.Join(args, "|")))
}
func (w *scriptWorld) ScriptingStatus(context.Context) (service.ScriptingStatus, error) {
	w.admin("ScriptingStatus")
	return service.ScriptingStatus{Enabled: true, Epoch: 3}, w.adminErr
}
func (w *scriptWorld) SetScriptingEnabled(_ context.Context, enabled bool) error {
	w.admin("SetScriptingEnabled", fmt.Sprint(enabled))
	return w.adminErr
}
func (w *scriptWorld) ListScriptedObjects(context.Context) ([]service.ScriptedObject, error) {
	w.admin("ListScriptedObjects")
	return w.scripted, w.adminErr
}
func (w *scriptWorld) DisableScript(_ context.Context, target, reason string) (bool, error) {
	w.admin("DisableScript", target, reason)
	return !w.alreadyOff && (w.adminErr == nil || w.partial), w.adminErr
}
func (w *scriptWorld) BanScripter(_ context.Context, username, reason string) ([]string, error) {
	w.admin("BanScripter", username, reason)
	if w.adminErr != nil && !w.partial {
		return nil, w.adminErr // nothing was done
	}
	return []string{"workshop/clock", "workshop/lamp"}, w.adminErr
}
func (w *scriptWorld) UnbanScripter(_ context.Context, username string) (bool, error) {
	w.admin("UnbanScripter", username)
	return !w.alreadyOff, w.adminErr
}
func (w *scriptWorld) ScriptBans(context.Context) ([]service.ScriptBan, error) {
	w.admin("ScriptBans")
	return w.bans, w.adminErr
}

func (w *scriptWorld) SetScriptPolicy(_ context.Context, roomID int, policy string) error {
	w.policyCalls = append(w.policyCalls, fmt.Sprintf("%d:%s", roomID, policy))
	return w.policyErr
}

// GetItemBySlug finds one of the fake room's items, counting the lookups.
func (w *scriptWorld) GetItemBySlug(_ context.Context, _ int, slug string) (service.WorldItem, error) {
	w.itemLookups = append(w.itemLookups, slug)
	for _, item := range w.items {
		if item.Slug == slug {
			return item, nil
		}
	}
	return service.WorldItem{}, service.ErrItemNotFound
}

func (w *scriptWorld) Say(_ context.Context, _ int, body string) error {
	w.said = append(w.said, body)
	return nil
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
	m.execute("program")
	m.handleComposition("x = 1")
	m.handleComposition("/cancel")
	if m.compose != composeNone || len(w.setCalls)+len(w.roomSaves) != 0 {
		t.Fatalf("cancel saved or stayed composing: compose=%v saves=%v/%v", m.compose, w.setCalls, w.roomSaves)
	}
}

func TestProgramRoomSavesRoomScript(t *testing.T) {
	w := &scriptWorld{}
	m := newScriptModel(w)
	m.execute("program")
	m.handleComposition("tick = 60")
	m.handleComposition(".")
	if !reflect.DeepEqual(w.roomSaves, []scriptSave{{"", "tick = 60", true}}) {
		t.Fatalf("SetRoomScript calls = %#v", w.roomSaves)
	}
}

func TestUnprogramDisablesButKeepsSource(t *testing.T) {
	w := &scriptWorld{source: "tick = 5", enabled: true}
	m := newScriptModel(w)
	m.execute("script disable parrot")
	if !reflect.DeepEqual(w.setCalls, []scriptSave{{"parrot", "tick = 5", false}}) {
		t.Fatalf("SetItemScript calls = %#v", w.setCalls)
	}
}

func TestShowScriptAndLog(t *testing.T) {
	w := &scriptWorld{source: "tick = 5\nlog('x')", enabled: true, logLines: []string{"12:00:00 boom"}}
	m := newScriptModel(w)
	m.execute("script show parrot")
	if out := m.outputText(); !strings.Contains(out, "(enabled)") || !strings.Contains(out, "tick = 5") {
		t.Fatalf("script show output = %q", out)
	}
	m = newScriptModel(w)
	m.execute("script log parrot")
	if !strings.Contains(m.outputText(), "12:00:00 boom") {
		t.Fatalf("script log output = %q", m.output)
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
			"Script for guestbook (enabled) — last edited by bob on 2026-11-29 14:02"},
		{"disabled with a reason", service.ScriptInfo{Source: "x = 1", DisabledReason: "disabled automatically: too slow", Author: "bob", UpdatedAt: edited, CanEdit: true},
			"Script for guestbook (disabled: disabled automatically: too slow) — last edited by bob on 2026-11-29 14:02"},
		{"disabled, no reason recorded", service.ScriptInfo{Source: "x = 1", Author: "bob", UpdatedAt: edited, CanEdit: true},
			"Script for guestbook (disabled) — last edited by bob on 2026-11-29 14:02"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info := tc.info
			m := newScriptModel(&scriptWorld{scriptInfo: &info})
			m.execute("script show guestbook")
			lines := m.output
			if len(lines) != 2 || lines[0] != tc.want || lines[1] != "x = 1" {
				t.Fatalf("output = %q\nwant header %q", lines, tc.want)
			}
		})
	}

	m := newScriptModel(&scriptWorld{scriptInfo: &service.ScriptInfo{Source: "y = 2", Enabled: true, Author: "alice", UpdatedAt: edited, CanEdit: true}})
	m.execute("script show")
	if got, want := m.output[0], "Script for the room (enabled) — last edited by alice on 2026-11-29 14:02"; got != want {
		t.Fatalf("room header = %q, want %q", got, want)
	}
}

// The pre-checks that spare a member from typing a script they could not save
// look at CanEdit, not at whether the source could be read.
func TestScriptCommandsPreCheckCanEdit(t *testing.T) {
	for _, line := range []string{"program parrot", "script write parrot", "script edit parrot", "script write", "script edit", "script enable parrot", "script enable", "script disable parrot", "script disable"} {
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
	for _, name := range []string{"verbs", "use", "program", "script", "ignore", "unignore", "ignored"} {
		if !contains(names, name) {
			t.Errorf("room commands are missing %q", name)
		}
	}
	atRoot := &sessionModel{user: service.User{Role: service.RoleMember}, location: rootNode()}
	for _, name := range []string{"program", "script", "ignore", "unignore", "ignored"} {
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
	w := &scriptWorld{examineItem: service.WorldItem{Name: "Guestbook", Slug: "guestbook", Description: "A big book.", Creator: "bob", ScriptEnabled: true, ScriptActive: true}}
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
		ScriptEnabled: true, ScriptActive: true, Verbs: []string{"sign", "read"}, ScriptAuthor: "bob", ScriptUpdatedAt: updated}
	m := newScriptModel(&scriptWorld{examineItem: scripted})
	m.execute("examine guestbook")
	out := m.outputText()
	for _, want := range []string{"Verbs: sign, read", "Script by bob, last edited 2026-11-29.", "Read it with 'script show guestbook'"} {
		if !strings.Contains(out, want) {
			t.Errorf("examine output missing %q:\n%s", want, out)
		}
	}

	noVerbs := scripted
	noVerbs.Verbs = nil
	m = newScriptModel(&scriptWorld{examineItem: noVerbs})
	m.execute("examine guestbook")
	out = m.outputText()
	for _, want := range []string{"Verbs: none", "Script by bob, last edited 2026-11-29."} {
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
	m.execute("script show guestbook")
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
	m.execute("script edit parrot")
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
	m.execute("script edit")
	if m.compose != composeScript || !reflect.DeepEqual(m.draftLines, []string{"tick = 5"}) || !m.draftScript.room {
		t.Fatalf("script edit: compose=%v draft=%q target=%+v", m.compose, m.draftLines, m.draftScript)
	}
	typeLines(m, ".")
	if !reflect.DeepEqual(w.roomSaves, []scriptSave{{"", "tick = 5", true}}) {
		t.Fatalf("SetRoomScript calls = %#v", w.roomSaves)
	}

	// Editing a script that does not exist yet just starts an empty draft.
	m = newScriptModel(&scriptWorld{})
	m.execute("script edit parrot")
	if m.compose != composeScript || len(m.draftLines) != 0 {
		t.Fatalf("script edit without a script: compose=%v draft=%q", m.compose, m.draftLines)
	}
}

func TestEnableScript(t *testing.T) {
	w := &scriptWorld{source: "tick = 5", enabled: false}
	m := newScriptModel(w)
	m.execute("script enable parrot")
	if !reflect.DeepEqual(w.setCalls, []scriptSave{{"parrot", "tick = 5", true}}) {
		t.Fatalf("SetItemScript calls = %#v", w.setCalls)
	}
	if !strings.Contains(m.outputText(), "Script enabled") {
		t.Fatalf("output = %q", m.output)
	}

	w = &scriptWorld{source: "tick = 5"}
	m = newScriptModel(w)
	m.execute("script enable")
	if !reflect.DeepEqual(w.roomSaves, []scriptSave{{"", "tick = 5", true}}) {
		t.Fatalf("SetRoomScript calls = %#v", w.roomSaves)
	}

	// Nothing saved: nothing to enable.
	w = &scriptWorld{}
	m = newScriptModel(w)
	m.execute("script enable parrot")
	if !strings.Contains(m.outputText(), "There is no script to enable.") || len(w.setCalls) != 0 {
		t.Fatalf("output = %q, calls = %v", m.output, w.setCalls)
	}

	// Errors from the service (caps, compile checks) are surfaced.
	w = &scriptWorld{source: "tick = 5", setErr: fmt.Errorf("%w: this room already has the maximum of 10", service.ErrTooManyScripts)}
	m = newScriptModel(w)
	m.execute("script enable parrot")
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

// Each script subcommand reaches the right service method, for an item and, with
// the item left out, for the room.
func TestScriptSubcommandsReachTheRightServiceMethods(t *testing.T) {
	const src = "tick = 5"
	cases := []struct {
		line      string
		reads     []string
		itemSaves []scriptSave
		roomSaves []scriptSave
		composing bool
		draft     []string
		out       string
	}{
		{line: "script show parrot", reads: []string{"ItemScript parrot"}, out: src},
		{line: "script show", reads: []string{"RoomScript"}, out: src},
		{line: "script write parrot", reads: []string{"ItemScript parrot"}, composing: true},
		{line: "script write", reads: []string{"RoomScript"}, composing: true},
		{line: "program parrot", reads: []string{"ItemScript parrot"}, composing: true},
		{line: "program", reads: []string{"RoomScript"}, composing: true},
		{line: "script edit parrot", reads: []string{"ItemScript parrot"}, composing: true, draft: []string{src}},
		{line: "script edit", reads: []string{"RoomScript"}, composing: true, draft: []string{src}},
		{line: "script enable parrot", reads: []string{"ItemScript parrot"}, itemSaves: []scriptSave{{"parrot", src, true}}, out: "Script enabled for parrot."},
		{line: "script enable", reads: []string{"RoomScript"}, roomSaves: []scriptSave{{"", src, true}}, out: "Script enabled for the room."},
		{line: "script disable parrot", reads: []string{"ItemScript parrot"}, itemSaves: []scriptSave{{"parrot", src, false}}, out: "Script disabled for parrot."},
		{line: "script disable", reads: []string{"RoomScript"}, roomSaves: []scriptSave{{"", src, false}}, out: "Script disabled for the room."},
		{line: "script log parrot", reads: []string{"ItemScriptLog parrot"}, out: "12:00:00 boom"},
		{line: "script log", reads: []string{"RoomScriptLog"}, out: "12:00:00 boom"},
	}
	for _, tc := range cases {
		t.Run(tc.line, func(t *testing.T) {
			w := &scriptWorld{source: src, logLines: []string{"12:00:00 boom"}}
			m := newScriptModel(w)
			m.execute(tc.line)
			if !reflect.DeepEqual(w.reads, tc.reads) {
				t.Errorf("service reads = %q, want %q", w.reads, tc.reads)
			}
			if !reflect.DeepEqual(w.setCalls, tc.itemSaves) || !reflect.DeepEqual(w.roomSaves, tc.roomSaves) {
				t.Errorf("saves = %v / %v, want %v / %v", w.setCalls, w.roomSaves, tc.itemSaves, tc.roomSaves)
			}
			if (m.compose == composeScript) != tc.composing || !reflect.DeepEqual(m.draftLines, tc.draft) {
				t.Errorf("compose=%v draft=%q, want composing=%v draft=%q", m.compose, m.draftLines, tc.composing, tc.draft)
			}
			if tc.out != "" && !strings.Contains(m.outputText(), tc.out) {
				t.Errorf("output = %q, want it to contain %q", m.outputText(), tc.out)
			}
			if tc.composing && m.draftScript.room != (len(tc.reads) == 1 && tc.reads[0] == "RoomScript") {
				t.Errorf("draft target = %+v", m.draftScript)
			}
		})
	}
}

// Errors from the service (permission, a missing item) are shown, and nothing is saved.
func TestScriptSubcommandsReportServiceErrors(t *testing.T) {
	for _, line := range []string{"script show parrot", "script show", "script write parrot", "script edit", "script enable parrot", "script disable", "program parrot"} {
		w := &scriptWorld{scriptErr: service.ErrItemNotFound}
		m := newScriptModel(w)
		m.execute(line)
		if got, want := m.outputText(), "Error: "+service.ErrItemNotFound.Error(); got != want {
			t.Errorf("%q printed %q, want %q", line, got, want)
		}
		if len(w.setCalls)+len(w.roomSaves) != 0 || m.compose != composeNone {
			t.Errorf("%q saved or started composing despite the error", line)
		}
	}
	for _, line := range []string{"script log parrot", "script log"} {
		m := newScriptModel(&scriptWorld{logErr: service.ErrPermissionDenied})
		m.execute(line)
		if got, want := m.outputText(), "Error: "+service.ErrPermissionDenied.Error(); got != want {
			t.Errorf("%q printed %q, want %q", line, got, want)
		}
	}
	// A save refused by the service (say, the caller is no longer allowed) is shown.
	w := &scriptWorld{source: "x = 1", setErr: service.ErrPermissionDenied}
	m := newScriptModel(w)
	m.execute("script enable parrot")
	if got, want := m.outputText(), "Error: "+service.ErrPermissionDenied.Error(); got != want {
		t.Errorf("a refused save printed %q, want %q", got, want)
	}
}

// The hyphenated commands are gone.
func TestOldScriptCommandsAreGone(t *testing.T) {
	for _, name := range []string{"program-room", "edit-script", "edit-room-script", "enable-script", "enable-room-script",
		"unprogram", "unprogram-room", "show-script", "show-room-script", "script-log", "room-script-log"} {
		m := newScriptModel(&scriptWorld{})
		m.execute(name + " parrot")
		if got := m.outputText(); !strings.HasPrefix(got, "Unknown command: "+name) {
			t.Errorf("%q printed %q, want Unknown command", name, got)
		}
		if contains(commandNamesForContext(m), name) {
			t.Errorf("%q is still offered", name)
		}
	}
}

func TestScriptCommandHelp(t *testing.T) {
	m := newScriptModel(&scriptWorld{})
	m.help([]string{"script"})
	out := m.outputText()
	for _, want := range []string{"script —", "Usage: script <subcommand>", "Subcommands:",
		"script show [item]", "script write [item]", "script edit [item]", "script enable [item]", "script disable [item]", "script log [item]"} {
		if !strings.Contains(out, want) {
			t.Errorf("help script lacks %q:\n%s", want, out)
		}
	}

	m = newScriptModel(&scriptWorld{})
	m.help([]string{"script", "write"})
	out = m.outputText()
	for _, want := range []string{"Usage: script write [item]", "Leave out for the room's own script."} {
		if !strings.Contains(out, want) {
			t.Errorf("help script write lacks %q:\n%s", want, out)
		}
	}

	// The overview lists the subcommands under World, and program next to them.
	m = newScriptModel(&scriptWorld{})
	m.help(nil)
	out = m.outputText()
	for _, want := range []string{"script show [item]", "script log [item]", "program [item]"} {
		if !strings.Contains(out, want) {
			t.Errorf("help overview lacks %q:\n%s", want, out)
		}
	}
	// And a bare "script" says what to type.
	m = newScriptModel(&scriptWorld{})
	m.execute("script")
	if got := m.outputText(); !strings.Contains(got, "Usage: script <subcommand>") {
		t.Errorf("bare script printed %q", got)
	}
	m = newScriptModel(&scriptWorld{})
	m.execute("script frobnicate")
	if got := m.outputText(); !strings.Contains(got, "Unknown script subcommand: frobnicate") {
		t.Errorf("unknown subcommand printed %q", got)
	}
}

func TestScriptCompletion(t *testing.T) {
	m := newScriptModel(&scriptWorld{
		room:  service.WorldRoom{ID: 1, Slug: "workshop", Name: "Workshop"},
		items: []service.WorldItem{{ID: 1, Slug: "guestbook", Name: "Guestbook"}, {ID: 2, Slug: "parrot", Name: "Parrot"}},
	})
	if got := displayCompletionCandidates(m.completionOptions([]string{"script"}, "")); !reflect.DeepEqual(got, []string{"disable", "edit", "enable", "log", "policy", "show", "write"}) {
		t.Fatalf("script subcommand candidates = %v", got)
	}
	if got := displayCompletionCandidates(m.completionOptions([]string{"script"}, "e")); !reflect.DeepEqual(got, []string{"edit", "enable"}) {
		t.Fatalf("subcommands starting with e = %v", got)
	}
	for _, sub := range []string{"show", "write", "edit", "enable", "disable", "log"} {
		got := displayCompletionCandidates(m.completionOptions([]string{"script", sub}, "g"))
		if !reflect.DeepEqual(got, []string{"guestbook"}) {
			t.Errorf("script %s g -> %v, want [guestbook]", sub, got)
		}
		if got := displayCompletionCandidates(m.completionOptions([]string{"script", sub}, "")); !reflect.DeepEqual(got, []string{"guestbook", "parrot"}) {
			t.Errorf("script %s <TAB> -> %v, want the room's items", sub, got)
		}
		// Only one item argument: nothing more to complete after it.
		if got := m.completionOptions([]string{"script", sub, "parrot"}, ""); len(got) != 0 {
			t.Errorf("script %s parrot <TAB> offered %v", sub, got)
		}
	}
	if got := displayCompletionCandidates(m.completionOptions([]string{"program"}, "p")); !reflect.DeepEqual(got, []string{"parrot"}) {
		t.Errorf("program p -> %v", got)
	}
	// Typing it through the real tab handler completes the subcommand name.
	m.input.SetValue("script wr")
	m.input.CursorEnd()
	m.completeInput()
	if got := m.input.Value(); got != "script write " {
		t.Errorf("tab completed %q, want %q", got, "script write ")
	}
}

func adminModel(w *scriptWorld) *sessionModel {
	m := newScriptModel(w)
	m.user = service.User{ID: 9, Username: "dave", Role: service.RoleAdmin, Status: service.StatusActive}
	return m
}

// The script-admin commands are for administrators: a member is refused at the
// command, before anything reaches the service, and does not see them in help.
func TestScriptAdminCommandsAreAdministratorOnly(t *testing.T) {
	for _, line := range []string{"script-admin list", "script-admin status", "script-admin on", "script-admin off",
		"script-admin disable workshop/lamp too loud", "script-admin ban bob spam", "script-admin unban bob", "script-admin bans", "script-admin frobnicate"} {
		w := &scriptWorld{}
		m := newScriptModel(w) // a member
		m.execute(line)
		if got, want := m.outputText(), "Error: "+service.ErrPermissionDenied.Error(); got != want {
			t.Errorf("%q as a member printed %q, want %q", line, got, want)
		}
		if len(w.adminCalls) != 0 {
			t.Errorf("%q as a member reached the service: %v", line, w.adminCalls)
		}
	}
	member := newScriptModel(&scriptWorld{})
	member.help(nil)
	if strings.Contains(member.outputText(), "script-admin") {
		t.Errorf("a member's help lists script-admin:\n%s", member.outputText())
	}
	if contains(commandNamesForContext(member), "script-admin") {
		t.Error("script-admin is offered to a member for completion")
	}
	admin := adminModel(&scriptWorld{})
	admin.help(nil)
	for _, want := range []string{"Administration:", "script-admin list", "script-admin status", "script-admin on", "script-admin off",
		"script-admin disable <target> [reason...]", "script-admin ban <user> [reason...]", "script-admin unban <user>", "script-admin bans"} {
		if !strings.Contains(admin.outputText(), want) {
			t.Errorf("an administrator's help lacks %q:\n%s", want, admin.outputText())
		}
	}
	if !contains(commandNamesForContext(admin), "script-admin") {
		t.Error("script-admin is not offered to an administrator")
	}
}

func TestScriptAdminSubcommandsReachTheService(t *testing.T) {
	cases := []struct {
		line string
		call string
		out  string
	}{
		{"script-admin status", "ScriptingStatus", "Scripting is on (control epoch 3)."},
		{"script-admin on", "SetScriptingEnabled true", "Scripting is switched on."},
		{"script-admin off", "SetScriptingEnabled false", "Scripting is switched off."},
		{"script-admin list", "ListScriptedObjects", "workshop/lamp"},
		{"script-admin disable workshop/lamp too loud", "DisableScript workshop/lamp|too loud", "Switched off the script on workshop/lamp."},
		{"script-admin disable workshop", "DisableScript workshop|", "Switched off the script on workshop."},
		{"script-admin ban bob spamming the lounge", "BanScripter bob|spamming the lounge", "bob can no longer enable scripts. 2 script(s) switched off."},
		{"script-admin unban bob", "UnbanScripter bob", "bob may script again."},
		{"script-admin bans", "ScriptBans", "bob"},
	}
	for _, tc := range cases {
		w := &scriptWorld{
			scripted: []service.ScriptedObject{{Path: "workshop/lamp", Owner: "bob", Author: "bob", Enabled: true, SourceBytes: 12}},
			bans:     []service.ScriptBan{{Username: "bob", BannedBy: "dave", Reason: "spam"}},
		}
		m := adminModel(w)
		m.execute(tc.line)
		if len(w.adminCalls) != 1 || w.adminCalls[0] != tc.call {
			t.Errorf("%q made calls %q, want [%q]", tc.line, w.adminCalls, tc.call)
		}
		if !strings.Contains(m.outputText(), tc.out) {
			t.Errorf("%q printed %q, want it to contain %q", tc.line, m.outputText(), tc.out)
		}
	}

	// Messages for the unusual answers, and service errors are shown.
	m := adminModel(&scriptWorld{alreadyOff: true})
	m.execute("script-admin disable workshop/lamp")
	if !strings.Contains(m.outputText(), "already switched off") {
		t.Errorf("disable of a disabled script printed %q", m.outputText())
	}
	m = adminModel(&scriptWorld{alreadyOff: true})
	m.execute("script-admin unban bob")
	if !strings.Contains(m.outputText(), "was not suspended") {
		t.Errorf("unban of an unbanned member printed %q", m.outputText())
	}
	m = adminModel(&scriptWorld{})
	m.execute("script-admin list")
	if !strings.Contains(m.outputText(), "No room or item has a script.") {
		t.Errorf("empty list printed %q", m.outputText())
	}
	m = adminModel(&scriptWorld{})
	m.execute("script-admin bans")
	if !strings.Contains(m.outputText(), "Nobody's scripting is suspended.") {
		t.Errorf("empty bans printed %q", m.outputText())
	}
	m = adminModel(&scriptWorld{adminErr: service.ErrScriptTargetInvalid})
	m.execute("script-admin disable a/b/c")
	if got, want := m.outputText(), "Error: "+service.ErrScriptTargetInvalid.Error(); got != want {
		t.Errorf("service error printed %q, want %q", got, want)
	}
	m = adminModel(&scriptWorld{})
	m.execute("script-admin disable")
	if !strings.Contains(m.outputText(), "Usage: script-admin disable <target> [reason...]") {
		t.Errorf("missing target printed %q", m.outputText())
	}
}

// When an admin action fails part of the way, say what was done before the error.
func TestScriptAdminShowsWhatWasDoneBeforeAFailure(t *testing.T) {
	boom := errors.New("database is locked")
	m := adminModel(&scriptWorld{adminErr: boom, partial: true})
	m.execute("script-admin ban bob spam")
	out := m.outputText()
	for _, want := range []string{"2 script(s) were switched off before the failure:", "  workshop/clock", "  workshop/lamp", "Error: database is locked"} {
		if !strings.Contains(out, want) {
			t.Errorf("ban output lacks %q:\n%s", want, out)
		}
	}
	m = adminModel(&scriptWorld{adminErr: boom, partial: true})
	m.execute("script-admin disable workshop/lamp")
	if out := m.outputText(); !strings.Contains(out, "was switched off, but something else failed") || !strings.Contains(out, "Error: database is locked") {
		t.Errorf("disable output:\n%s", out)
	}
}

func TestScriptPolicyCommand(t *testing.T) {
	// No argument: show the current policy.
	for policy, want := range map[string]string{
		"":                        "Scripts in this room: open (any member's scripts run).",
		service.ScriptPolicyOpen:  "Scripts in this room: open (any member's scripts run).",
		service.ScriptPolicyOwner: "Scripts in this room: owner (only scripts written by the room's owner run).",
		service.ScriptPolicyOff:   "Scripts in this room: off (no script runs).",
	} {
		w := &scriptWorld{room: service.WorldRoom{ID: 1, Slug: "workshop", ScriptPolicy: policy}}
		m := newScriptModel(w)
		m.execute("script policy")
		if got := m.outputText(); got != want {
			t.Errorf("policy %q shows %q, want %q", policy, got, want)
		}
		if len(w.policyCalls) != 0 {
			t.Errorf("showing the policy changed it: %v", w.policyCalls)
		}
	}

	// With an argument: set it.
	w := &scriptWorld{}
	m := newScriptModel(w)
	m.execute("script policy owner")
	if !reflect.DeepEqual(w.policyCalls, []string{"1:owner"}) {
		t.Fatalf("SetScriptPolicy calls = %v", w.policyCalls)
	}
	if got, want := m.outputText(), "Scripts in this room: owner (only scripts written by the room's owner run)."; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
	m = newScriptModel(w)
	m.execute("script policy OFF")
	if got := w.policyCalls[len(w.policyCalls)-1]; got != "1:off" {
		t.Fatalf("an upper-case policy was sent as %q", got)
	}

	// Bad values never reach the service; service errors are shown.
	w = &scriptWorld{}
	m = newScriptModel(w)
	m.execute("script policy everyone")
	if len(w.policyCalls) != 0 || m.outputText() != "Error: "+service.ErrScriptPolicyInvalid.Error() {
		t.Fatalf("a bad policy printed %q and made calls %v", m.outputText(), w.policyCalls)
	}
	w = &scriptWorld{policyErr: service.ErrPermissionDenied}
	m = newScriptModel(w)
	m.execute("script policy off")
	if got, want := m.outputText(), "Error: "+service.ErrPermissionDenied.Error(); got != want {
		t.Fatalf("a refused change printed %q, want %q", got, want)
	}
	m = newScriptModel(&scriptWorld{})
	m.execute("script policy open extra")
	if !strings.Contains(m.outputText(), "Usage: script policy [policy]") {
		t.Fatalf("too many arguments printed %q", m.outputText())
	}

	// Tab completes the three values, and help lists the subcommand.
	m = newScriptModel(&scriptWorld{})
	if got := displayCompletionCandidates(m.completionOptions([]string{"script", "policy"}, "")); !reflect.DeepEqual(got, []string{"off", "open", "owner"}) {
		t.Fatalf("policy completion = %v", got)
	}
	if got := displayCompletionCandidates(m.completionOptions([]string{"script", "policy"}, "ow")); !reflect.DeepEqual(got, []string{"owner"}) {
		t.Fatalf("policy completion for ow = %v", got)
	}
	m.help([]string{"script"})
	if !strings.Contains(m.outputText(), "script policy [policy]") {
		t.Fatalf("help script lacks policy:\n%s", m.outputText())
	}
}

func TestLookShowsANonDefaultScriptPolicy(t *testing.T) {
	for policy, want := range map[string]string{service.ScriptPolicyOwner: "Scripts: owner only", service.ScriptPolicyOff: "Scripts: off"} {
		m := newScriptModel(&scriptWorld{room: service.WorldRoom{ID: 1, Slug: "workshop", Name: "Workshop", Owner: "alice", ScriptPolicy: policy}})
		m.execute("look")
		if !strings.Contains(m.outputText(), want) {
			t.Errorf("look under %q lacks %q:\n%s", policy, want, m.outputText())
		}
	}
	for _, policy := range []string{"", service.ScriptPolicyOpen} {
		m := newScriptModel(&scriptWorld{room: service.WorldRoom{ID: 1, Slug: "workshop", Name: "Workshop", Owner: "alice", ScriptPolicy: policy}})
		m.execute("look")
		if strings.Contains(m.outputText(), "Scripts:") {
			t.Errorf("look under policy %q mentions scripts:\n%s", policy, m.outputText())
		}
	}
}

func TestScriptShowMentionsThePolicyThatKeepsAScriptQuiet(t *testing.T) {
	info := service.ScriptInfo{Source: "x = 1", Enabled: true, Author: "bob", CanEdit: false,
		RoomPolicy: service.ScriptPolicyOwner, NotRunning: "this room only runs scripts written by its owner"}
	m := newScriptModel(&scriptWorld{scriptInfo: &info})
	m.execute("script show parrot")
	want := "Room script policy: owner only. Not running: this room only runs scripts written by its owner."
	if !strings.Contains(m.outputText(), want) {
		t.Fatalf("output = %q, want it to contain %q", m.outputText(), want)
	}
	info.RoomPolicy, info.NotRunning = service.ScriptPolicyOpen, ""
	m = newScriptModel(&scriptWorld{scriptInfo: &info})
	m.execute("script show parrot")
	if strings.Contains(m.outputText(), "policy") {
		t.Fatalf("an open room's script shows a policy line: %q", m.outputText())
	}
}

// verbItems is a room with a guestbook that answers to sign, read and say, a parrot
// with no verbs, a plain rock and a disabled clock.
func verbItems() []service.WorldItem {
	return []service.WorldItem{
		{ID: 1, Slug: "guestbook", Name: "Guestbook", ScriptEnabled: true, ScriptActive: true, Verbs: []string{"read", "say", "sign"}},
		{ID: 2, Slug: "parrot", Name: "Parrot", ScriptEnabled: true, ScriptActive: true},
		{ID: 3, Slug: "rock", Name: "Rock"},
		{ID: 4, Slug: "clock", Name: "Clock", Verbs: []string{"wind"}}, // disabled
	}
}

func TestVerbFirstRunsTheVerbOnTheItem(t *testing.T) {
	w := &scriptWorld{items: verbItems()}
	m := newScriptModel(w)
	m.execute("sign guestbook hello there")
	if w.usedSlug != "guestbook" || w.usedVerb != "sign" || !reflect.DeepEqual(w.usedArgs, []string{"hello", "there"}) {
		t.Fatalf("UseItem(%q, %q, %q)", w.usedSlug, w.usedVerb, w.usedArgs)
	}
	if len(m.output) != 0 { // execute does not echo the prompt (Update does)
		t.Fatalf("verb-first printed %q, want nothing (output arrives as world events)", m.output)
	}

	// With no arguments, with quoted arguments, and with the item named loosely.
	w = &scriptWorld{items: verbItems()}
	m = newScriptModel(w)
	m.execute("read guestbook")
	if w.usedVerb != "read" || len(w.usedArgs) != 0 {
		t.Fatalf("read guestbook -> %q %q", w.usedVerb, w.usedArgs)
	}
	m.execute(`sign guestbook "a quoted note" two`)
	if !reflect.DeepEqual(w.usedArgs, []string{"a quoted note", "two"}) {
		t.Fatalf("quoted arguments = %q", w.usedArgs)
	}

	// An error from use is shown exactly as for `use`.
	w = &scriptWorld{items: verbItems(), useErr: service.ErrScriptBusy}
	m = newScriptModel(w)
	m.execute("sign guestbook hi")
	if got, want := m.outputText(), "Error: "+service.ErrScriptBusy.Error(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

// Real commands win: a verb named like one is reachable only through use.
func TestVerbFirstNeverShadowsARealCommand(t *testing.T) {
	w := &scriptWorld{items: verbItems()}
	m := newScriptModel(w)
	m.execute("say guestbook hi") // the guestbook has a "say" verb
	if w.usedVerb != "" {
		t.Fatalf("the verb shadowed the say command: UseItem(%q, %q)", w.usedSlug, w.usedVerb)
	}
	if !reflect.DeepEqual(w.said, []string{"guestbook hi"}) {
		t.Fatalf("say was not run as the real command: %q", w.said)
	}
	if len(w.itemLookups) != 0 {
		t.Fatalf("a real command cost %d item lookups", len(w.itemLookups))
	}
	// Through use it is reachable.
	m.execute("use guestbook say hello")
	if w.usedSlug != "guestbook" || w.usedVerb != "say" {
		t.Fatalf("use guestbook say -> %q %q", w.usedSlug, w.usedVerb)
	}
	// A real command given the wrong arguments is still that command's problem.
	w = &scriptWorld{items: verbItems()}
	m = newScriptModel(w)
	m.execute("look guestbook")
	if !strings.Contains(m.outputText(), "too many arguments") || w.usedVerb != "" {
		t.Fatalf("look guestbook printed %q (verb %q)", m.outputText(), w.usedVerb)
	}
}

func TestVerbFirstFallsBackToUnknownCommand(t *testing.T) {
	cases := []struct{ line, why string }{
		{"dance guestbook", "the item has no such verb"},
		{"sign nothing", "no such item"},
		{"sign rock", "the item is not scripted"},
		{"wind clock", "its script is disabled"},
		{"sign parrot", "the item has no verbs"},
		{"sign", "a single word"},
	}
	for _, tc := range cases {
		w := &scriptWorld{items: verbItems()}
		m := newScriptModel(w)
		m.execute(tc.line)
		verb := strings.Fields(tc.line)[0]
		if got, want := m.outputText(), "Unknown command: "+verb+". Type 'help' for commands."; got != want {
			t.Errorf("%q (%s) printed %q, want %q", tc.line, tc.why, got, want)
		}
		if w.usedVerb != "" {
			t.Errorf("%q (%s) ran a verb", tc.line, tc.why)
		}
	}

	// A single mistyped word costs no lookup at all.
	w := &scriptWorld{items: verbItems()}
	m := newScriptModel(w)
	m.execute("sing")
	if len(w.itemLookups) != 0 {
		t.Fatalf("a one-word typo made %d lookups: %v", len(w.itemLookups), w.itemLookups)
	}
	// Exactly one with two words.
	m.execute("sign guestbook")
	if len(w.itemLookups) != 1 {
		t.Fatalf("verb-first made %d lookups, want 1", len(w.itemLookups))
	}

	// Outside a room there are no items to look in.
	w = &scriptWorld{items: verbItems()}
	atRoot := &sessionModel{ctx: context.Background(), world: w, user: service.User{Role: service.RoleMember}, location: rootNode(), input: textinput.New()}
	atRoot.execute("sign guestbook hi")
	if got := atRoot.outputText(); !strings.HasPrefix(got, "Unknown command: sign") || len(w.itemLookups) != 0 || w.usedVerb != "" {
		t.Fatalf("outside a room: %q, %d lookups", got, len(w.itemLookups))
	}
}

func TestHelpUseExplainsVerbFirstAndPrecedence(t *testing.T) {
	m := newScriptModel(&scriptWorld{})
	m.help([]string{"use"})
	out := m.outputText()
	for _, want := range []string{"Usage: use <item> <verb> [args...]", "type the verb first", "real commands always win", "only reachable through use"} {
		if !strings.Contains(out, want) {
			t.Errorf("help use lacks %q:\n%s", want, out)
		}
	}
}

func TestLookListsScriptedItemsWithTheirVerbs(t *testing.T) {
	m := newScriptModel(&scriptWorld{
		room:  service.WorldRoom{ID: 1, Slug: "workshop", Name: "Workshop", Owner: "alice"},
		items: verbItems(),
	})
	m.execute("look")
	out := m.outputText()
	for _, want := range []string{
		"  Guestbook — read, say, sign\n", "  Parrot (scripted)\n", "  Rock\n", "  Clock\n",
	} {
		if !strings.Contains(out+"\n", want) {
			t.Errorf("look lacks the line %q:\n%s", strings.TrimRight(want, "\n"), out)
		}
	}
	if strings.Contains(out, "Rock (") || strings.Contains(out, "Clock (") || strings.Contains(out, "Clock —") {
		t.Errorf("an unscripted or disabled item is shown as scripted:\n%s", out)
	}
}

func TestExamineHintsDependOnTheItemHavingVerbs(t *testing.T) {
	examine := func(item service.WorldItem) string {
		item.Name, item.Slug, item.Description, item.Creator = "Thing", "thing", "A thing.", "alice"
		m := newScriptModel(&scriptWorld{examineItem: item})
		m.execute("examine thing")
		return m.outputText()
	}
	withVerbs := examine(service.WorldItem{ScriptEnabled: true, ScriptActive: true, Verbs: []string{"sign"}})
	for _, want := range []string{"It seems to respond to commands; try 'verbs thing'.", "'ignore thing'"} {
		if !strings.Contains(withVerbs, want) {
			t.Errorf("an item with verbs: examine lacks %q:\n%s", want, withVerbs)
		}
	}
	noVerbs := examine(service.WorldItem{ScriptEnabled: true, ScriptActive: true})
	if strings.Contains(noVerbs, "respond to commands") || strings.Contains(noVerbs, "try 'verbs") {
		t.Errorf("an item with no verbs gets the verbs hint:\n%s", noVerbs)
	}
	if !strings.Contains(noVerbs, "'ignore thing'") || !strings.Contains(noVerbs, "Verbs: none") {
		t.Errorf("an item with no verbs lost its ignore hint or Verbs line:\n%s", noVerbs)
	}
	plain := examine(service.WorldItem{})
	if strings.Contains(plain, "ignore") || strings.Contains(plain, "verbs") {
		t.Errorf("a plain item's examine has hints:\n%s", plain)
	}
}

// An item whose script is on but kept from running (a room policy of owner or off,
// or scripting switched off server-wide: the service says so with ScriptActive)
// offers nothing: look says it is quiet, examine says so instead of advertising
// verbs, and its verbs are not commands.
func TestQuietScriptItemsOfferNothing(t *testing.T) {
	quiet := service.WorldItem{ID: 1, Slug: "guestbook", Name: "Guestbook", Description: "A big book.", Creator: "bob",
		ScriptEnabled: true, Verbs: []string{"read", "sign"}, ScriptAuthor: "carol", ScriptUpdatedAt: time.Date(2026, 11, 29, 14, 2, 0, 0, time.UTC)}
	w := &scriptWorld{room: service.WorldRoom{ID: 1, Slug: "workshop", Name: "Workshop", Owner: "alice"},
		items: []service.WorldItem{quiet}, examineItem: quiet}
	m := newScriptModel(w)

	m.execute("look")
	out := m.outputText()
	if !strings.Contains(out, "  Guestbook (script not running here)\n") || strings.Contains(out, "sign") {
		t.Errorf("look does not show the quiet item as quiet, without verbs:\n%s", out)
	}

	m = newScriptModel(w)
	m.execute("examine guestbook")
	out = m.outputText()
	if !strings.Contains(out, "(script not running here)") || !strings.Contains(out, "Script by carol") {
		t.Errorf("examine does not say the script is not running:\n%s", out)
	}
	for _, bad := range []string{"Verbs:", "respond to commands", "'ignore guestbook'"} {
		if strings.Contains(out, bad) {
			t.Errorf("examine of a quiet item contains %q:\n%s", bad, out)
		}
	}

	m = newScriptModel(w)
	m.execute("sign guestbook hi")
	if got, want := m.outputText(), "Unknown command: sign. Type 'help' for commands."; got != want || w.usedVerb != "" {
		t.Errorf("verb-first on a quiet item printed %q (verb %q), want %q", got, w.usedVerb, want)
	}
}

// `script show` says why a script is not running, with or without a room policy.
func TestShowScriptSaysWhyItIsNotRunning(t *testing.T) {
	for _, tc := range []struct{ name, policy, why string }{
		{"policy", service.ScriptPolicyOwner, "this room only runs scripts written by its owner"},
		{"switched off", service.ScriptPolicyOpen, "scripting is switched off on this server"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := service.ScriptInfo{Source: "x = 1", Enabled: true, Author: "bob", UpdatedAt: time.Now(), CanEdit: true,
				RoomPolicy: tc.policy, NotRunning: tc.why}
			m := newScriptModel(&scriptWorld{scriptInfo: &info})
			m.execute("script show guestbook")
			if !strings.Contains(m.outputText(), "Not running: "+tc.why+".") {
				t.Fatalf("script show does not explain:\n%s", m.outputText())
			}
		})
	}
}
