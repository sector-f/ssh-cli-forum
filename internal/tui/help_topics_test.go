package tui

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/script"
	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func helpLines(m *sessionModel, args ...string) []string {
	m.output = nil
	m.help(args)
	return m.output
}

func TestHelpListsTopicsAndPrintsThem(t *testing.T) {
	m := newScriptModel(&scriptWorld{})
	if out := strings.Join(helpLines(m), "\n"); !strings.Contains(out, "Topics: scripting") {
		t.Fatalf("help does not list the topic:\n%s", out)
	}
	lines := helpLines(m, "scripting")
	if len(lines) < 60 || len(lines) > 100 {
		t.Fatalf("help scripting is %d lines, want a compact reference", len(lines))
	}
	if !strings.EqualFold(lines[0], "Scripting") {
		t.Fatalf("first line = %q", lines[0])
	}
	if got := helpLines(m, "SCRIPTING"); len(got) != len(lines) {
		t.Fatal("topic names are not case-insensitive")
	}
	if got := strings.Join(helpLines(m, "nothing"), "\n"); !strings.Contains(got, "No help available for 'nothing'") {
		t.Fatalf("unknown subject printed %q", got)
	}
}

// Every number in the text comes from the limits it is given, so changing a
// default changes the help.
func TestScriptingHelpNumbersComeFromTheLimits(t *testing.T) {
	text := func(l service.ScriptLimits) string { return strings.Join(scriptingHelp(l), "\n") }
	def := service.DefaultScriptLimits()
	d := text(def)
	for _, want := range []string{
		fmt.Sprintf("at least %d", int(def.Runtime.MinTick/def.Runtime.TickUnit)),
		fmt.Sprintf("at most %d keys", def.Runtime.MaxStateKeys),
		fmt.Sprintf("%v per handler", def.Engine.Timeout),
		fmt.Sprintf("%d scripted items", def.Runtime.MaxScriptedItemsPerRoom),
		fmt.Sprintf("a member %d", def.Runtime.MaxScriptedItemsPerMember),
		fmt.Sprintf("times out %d times", def.Runtime.MaxConsecutiveTimeouts),
		fmt.Sprintf("once per %v (burst of %d)", def.Runtime.OutputInterval, def.Runtime.OutputBurst),
		fmt.Sprintf("%d lines per event", def.Engine.MaxEmits),
	} {
		if !strings.Contains(d, want) {
			t.Errorf("help text lacks %q", want)
		}
	}
	// The defaults are the real ones.
	if def.Engine.Timeout != 100*time.Millisecond || def.Runtime.MaxScriptedItemsPerRoom != 10 || def.MaxSourceBytes != service.WorldScriptMaxLength {
		t.Fatalf("DefaultScriptLimits = %+v", def)
	}
	// Change every limit, one at a time, and the text follows; nothing is hard-coded.
	// A field the text does not show must be listed, with the reason, in
	// limitsNotInTheHelp, so a limit added to ScriptLimits that nobody decided about
	// fails here.
	paths := limitFieldPaths(reflect.TypeOf(def), "")
	for i, path := range paths {
		custom := def
		f := reflect.ValueOf(&custom).Elem()
		for _, name := range strings.Split(path, ".") {
			f = f.FieldByName(name)
		}
		reason, listed := limitsNotInTheHelp[path]
		// A different sentinel for every field, far from every default (the check
		// below proves it). Durations are whole seconds so that they print as such.
		n := int64(7001 + 13*i)
		if f.Type() == reflect.TypeOf(time.Duration(0)) {
			n *= int64(time.Second)
		}
		switch f.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if f.Int() == n {
				t.Fatalf("the sentinel for %s equals its default", path)
			}
			f.SetInt(n)
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			if f.Uint() == uint64(n) {
				t.Fatalf("the sentinel for %s equals its default", path)
			}
			f.SetUint(uint64(n))
		default:
			if !listed {
				t.Errorf("limit %s has kind %s, which this test cannot vary: list it in limitsNotInTheHelp with a reason, or teach the test", path, f.Kind())
			}
			continue
		}
		changed := text(custom) != d
		switch {
		case listed && changed:
			t.Errorf("%s is listed in limitsNotInTheHelp (%s), but the help text follows it: remove the entry", path, reason)
		case !listed && !changed:
			t.Errorf("the help text ignores %s: a number is hard-coded in it, or the limit is not shown (then list it in limitsNotInTheHelp with a reason)", path)
		}
	}
	for path := range limitsNotInTheHelp {
		if !slices.Contains(paths, path) {
			t.Errorf("limitsNotInTheHelp lists %s, which is not a field of ScriptLimits", path)
		}
	}
}

// limitFieldPaths lists every leaf field of the struct type typ as a dotted path,
// such as "Runtime.MinTick", descending into nested structs.
func limitFieldPaths(typ reflect.Type, prefix string) []string {
	var paths []string
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		path := prefix + field.Name
		if field.Type.Kind() == reflect.Struct {
			paths = append(paths, limitFieldPaths(field.Type, path+".")...)
		} else {
			paths = append(paths, path)
		}
	}
	return paths
}

// limitsNotInTheHelp are the fields of service.ScriptLimits that the scripting help
// deliberately does not print, each with why. Everything else must change the text.
var limitsNotInTheHelp = map[string]string{
	"Runtime.Timeout":       "the runtime passes it to the engine as the handler timeout; the help prints the engine's own Engine.Timeout",
	"Runtime.MaxEmits":      "passed to the engine like Runtime.Timeout; the help prints Engine.MaxEmits",
	"Runtime.MaxAllocBytes": "passed to the engine like Runtime.Timeout; the help prints Engine.MaxAllocBytes",
	"Runtime.MaxStateBytes": "passed to the engine like Runtime.Timeout; the help prints Engine.MaxStateBytes",
	"Runtime.TickCheck":     "how often the server looks for due ticks: an implementation detail, a script only sees its own interval (Runtime.MinTick)",
	"Runtime.LogLines":      "how many log lines the author's 'script log' keeps; the help does not promise a number",
	"Runtime.Clock":         "the runtime's time source, not a limit",
	"Runtime.Logf":          "the server-log hook, not a limit",
}

func TestHelpTabCompletesTopicsAndCommands(t *testing.T) {
	m := newScriptModel(&scriptWorld{})
	got := displayCompletionCandidates(m.completionOptions([]string{"help"}, "scr"))
	if !reflect.DeepEqual(got, []string{"script", "scripting"}) {
		t.Fatalf("help scr<TAB> = %v", got)
	}
	if got := displayCompletionCandidates(m.completionOptions([]string{"help"}, "scripti")); !reflect.DeepEqual(got, []string{"scripting"}) {
		t.Fatalf("help scripti<TAB> = %v", got)
	}
}

func TestACommandNamedLikeATopicWins(t *testing.T) {
	old := helpTopicList
	defer func() { helpTopicList = old }()
	helpTopicList = append(append([]helpTopic(nil), old...), helpTopic{Name: "look", Description: "x",
		Lines: func() []string { return []string{"TOPIC TEXT"} }})
	m := newScriptModel(&scriptWorld{})
	out := strings.Join(helpLines(m, "look"), "\n")
	if strings.Contains(out, "TOPIC TEXT") || !strings.Contains(out, "Usage: look") {
		t.Fatalf("help look printed the topic instead of the command:\n%s", out)
	}
}

// --- the examples ---------------------------------------------------------------

type helpStore map[string]string

func (s helpStore) Get(k string) (string, bool, error) { v, ok := s[k]; return v, ok, nil }
func (s helpStore) Set(k, v string) error {
	if v == "null" {
		delete(s, k)
		return nil
	}
	s[k] = v
	return nil
}

type helpEmitter struct {
	says, tells []string
	occupants   []string
}

func (e *helpEmitter) Say(t string)        { e.says = append(e.says, t) }
func (e *helpEmitter) Emote(t string)      {}
func (e *helpEmitter) Tell(who, t string)  { e.tells = append(e.tells, who+": "+t) }
func (e *helpEmitter) Occupants() []string { return e.occupants }
func (e *helpEmitter) Log(string)          {}

// examplesInHelp extracts the "Example: title" blocks (indented four spaces) from
// the text a member actually sees.
func examplesInHelp(t *testing.T) map[string]string {
	t.Helper()
	m := newScriptModel(&scriptWorld{})
	lines := helpLines(m, "scripting")
	examples := map[string]string{}
	for i := 0; i < len(lines); i++ {
		title, ok := strings.CutPrefix(lines[i], "Example: ")
		if !ok {
			continue
		}
		var body []string
		for i++; i < len(lines) && strings.HasPrefix(lines[i], "    "); i++ {
			body = append(body, strings.TrimPrefix(lines[i], "    "))
		}
		i--
		examples[strings.Fields(title)[1]] = strings.Join(body, "\n") // "a parrot, ..." -> "parrot"
	}
	return examples
}

func compileExample(t *testing.T, src string) (*script.Script, *helpEmitter, helpStore) {
	t.Helper()
	store, emit := helpStore{}, &helpEmitter{occupants: []string{"alice", "bob"}}
	s, err := script.New(src, script.Options{Name: "thing", Room: "Workshop"}, store, emit)
	if err != nil {
		t.Fatalf("the example does not compile: %v\n%s", err, src)
	}
	t.Cleanup(s.Close)
	return s, emit, store
}

func TestEveryExampleInTheHelpCompilesAndBehaves(t *testing.T) {
	ex := examplesInHelp(t)
	parrot, guestbook, greeter := ex["parrot,"], ex["guestbook,"], ex["greeter,"]
	if parrot == "" || guestbook == "" || greeter == "" {
		t.Fatalf("the help does not contain the three examples: %v", keys(ex))
	}
	dispatch := func(s *script.Script, ev script.Event) {
		t.Helper()
		if err := s.Dispatch(ev); err != nil {
			t.Fatalf("%s handler failed: %v", ev.Kind, err)
		}
	}

	// Parrot: repeats the last thing heard on its tick, once.
	s, emit, _ := compileExample(t, parrot)
	if s.TickSeconds() != 30 {
		t.Fatalf("parrot tick = %d", s.TickSeconds())
	}
	dispatch(s, script.Event{Kind: "say", Actor: "alice", Text: "first"})
	dispatch(s, script.Event{Kind: "say", Actor: "bob", Text: "squawk"})
	dispatch(s, script.Event{Kind: "tick"})
	dispatch(s, script.Event{Kind: "tick"})
	if !reflect.DeepEqual(emit.says, []string{"squawk"}) {
		t.Fatalf("parrot said %q, want exactly [squawk]", emit.says)
	}

	// Guestbook: sign records and thanks, read tells the reader.
	s, emit, _ = compileExample(t, guestbook)
	if got := s.Verbs(); !reflect.DeepEqual(got, []string{"read", "sign"}) {
		t.Fatalf("guestbook verbs = %v", got)
	}
	dispatch(s, script.Event{Kind: "verb", Actor: "carol", Verb: "read"})
	dispatch(s, script.Event{Kind: "verb", Actor: "alice", Verb: "sign", Args: []string{"hello", "there"}})
	dispatch(s, script.Event{Kind: "verb", Actor: "bob", Verb: "sign", Args: []string{"hi"}})
	dispatch(s, script.Event{Kind: "verb", Actor: "carol", Verb: "read"})
	if !reflect.DeepEqual(emit.says, []string{"Thanks for signing, alice!", "Thanks for signing, bob!"}) {
		t.Fatalf("guestbook said %q", emit.says)
	}
	if !reflect.DeepEqual(emit.tells, []string{"carol: (empty)", "carol: alice: hello there | bob: hi"}) {
		t.Fatalf("guestbook told %q", emit.tells)
	}

	// Greeter: welcomes and counts.
	s, emit, _ = compileExample(t, greeter)
	dispatch(s, script.Event{Kind: "enter", Actor: "alice"})
	dispatch(s, script.Event{Kind: "enter", Actor: "bob"})
	if !reflect.DeepEqual(emit.says, []string{"Welcome, alice! You are visitor number 1.", "Welcome, bob! You are visitor number 2."}) {
		t.Fatalf("greeter said %q", emit.says)
	}
}

func keys(m map[string]string) []string {
	var k []string
	for key := range m {
		k = append(k, key)
	}
	return k
}

// Every command the text tells a member to type exists. Commands are in single
// quotes; other quoted text uses double quotes.
func TestEveryCommandTheHelpMentionsExists(t *testing.T) {
	m := newScriptModel(&scriptWorld{room: service.WorldRoom{ID: 1, Slug: "workshop"}})
	text := strings.Join(helpLines(m, "scripting"), "\n")
	phrases := regexp.MustCompile(`(?m)(?:^|[\s(])'([^'\n]+)'(?:[\s.,;:)]|$)`).FindAllStringSubmatch(text, -1)
	if len(phrases) < 12 {
		t.Fatalf("found only %d quoted commands", len(phrases))
	}
	for _, match := range phrases {
		words := strings.Fields(match[1])
		if len(words) == 0 || words[0] == "." || words[0] == ".." || strings.HasPrefix(words[0], "/") {
			continue // the literal "'.'" a member types inside the editor
		}
		cmd, ok := m.lookupContextCommand(words[0])
		if !ok {
			t.Errorf("the help mentions '%s' but %q is not a command here", match[1], words[0])
			continue
		}
		if len(cmd.Subcommands) > 0 {
			if len(words) < 2 {
				t.Errorf("'%s' needs a subcommand", match[1])
			} else if _, found := lookupSubcommand(cmd, words[1]); !found {
				t.Errorf("the help mentions '%s' but %s has no subcommand %q", match[1], cmd.Name, words[1])
			}
		}
	}
	// And it does name the ones that matter.
	for _, want := range []string{"'script write", "'script show", "'use <item>", "'verbs <item>'", "'notices'", "'ignore <item>'"} {
		if !strings.Contains(text, want) {
			t.Errorf("the help never mentions %s", want)
		}
	}
}
