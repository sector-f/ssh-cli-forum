package script

import (
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type memStore struct {
	mu   sync.Mutex
	data map[string]string
}

func newMemStore() *memStore { return &memStore{data: map[string]string{}} }

func (m *memStore) Get(key string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[key]
	return v, ok, nil
}

func (m *memStore) Set(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = value
	return nil
}

type recorder struct {
	says, emotes, logs []string
	tells              [][2]string
	occupants          []string
}

func (r *recorder) Say(text string)         { r.says = append(r.says, text) }
func (r *recorder) Emote(text string)       { r.emotes = append(r.emotes, text) }
func (r *recorder) Tell(actor, text string) { r.tells = append(r.tells, [2]string{actor, text}) }
func (r *recorder) Occupants() []string     { return r.occupants }
func (r *recorder) Log(text string)         { r.logs = append(r.logs, text) }

func mustNew(t *testing.T, src string) (*Script, *memStore, *recorder) {
	t.Helper()
	store, rec := newMemStore(), &recorder{}
	s, err := New(src, Options{Name: "parrot", Room: "Workshop", Timeout: 50 * time.Millisecond, MaxEmits: 3}, store, rec)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	t.Cleanup(s.Close)
	return s, store, rec
}

func TestSandboxHidesDangerousGlobals(t *testing.T) {
	src := `
		local names = {"os", "io", "debug", "coroutine", "channel", "require", "load", "loadstring",
			"loadfile", "dofile", "dostring", "module", "newproxy", "collectgarbage", "print", "_G"}
		local leaked = {}
		for _, n in ipairs(names) do
			if getfenv(1)[n] ~= nil then leaked[#leaked+1] = n end
		end
		if string.dump ~= nil then leaked[#leaked+1] = "string.dump" end
		room.say(table.concat(leaked, ","))
	`
	_, _, rec := mustNew(t, src)
	if len(rec.says) != 1 || rec.says[0] != "" {
		t.Fatalf("sandbox leaked globals: %q", rec.says)
	}
}

func TestSandboxCannotLoadCode(t *testing.T) {
	for _, src := range []string{
		`load("x = 1")()`, `loadstring("x = 1")()`, `dofile("/etc/passwd")`,
		`require("os")`, `os.execute("true")`, `io.open("/etc/passwd")`, `print("x")`,
		`_G.x = 1`,
	} {
		if _, err := New(src, Options{}, newMemStore(), &recorder{}); err == nil {
			t.Errorf("New(%q) succeeded, want an error", src)
		}
	}
}

func TestTimeoutStopsRunawayHandler(t *testing.T) {
	s, _, _ := mustNew(t, `
		function on_tick(ev) while true do end end
		function on_say(ev) while true do pcall(function() while true do end end) end end
	`)
	for _, kind := range []string{"tick", "say"} {
		done := make(chan error, 1)
		go func() { done <- s.Dispatch(Event{Kind: kind}) }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("%s: runaway handler returned nil error", kind)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: runaway handler was not stopped", kind)
		}
	}
	// The script must remain usable afterwards.
	if err := s.Dispatch(Event{Kind: "enter"}); err != nil {
		t.Fatalf("dispatch after timeout: %v", err)
	}
}

func TestTopLevelTimeout(t *testing.T) {
	_, err := New(`while true do end`, Options{Timeout: 20 * time.Millisecond}, newMemStore(), &recorder{})
	if err == nil {
		t.Fatal("infinite top-level loop was not stopped")
	}
}

func TestStringRepIsBounded(t *testing.T) {
	s, _, _ := mustNew(t, `function on_tick() local s = ("x"):rep(1e9) end`)
	if err := s.Dispatch(Event{Kind: "tick"}); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("huge string.rep error = %v, want too large", err)
	}
}

func TestMemoryPersistsAsJSON(t *testing.T) {
	s, store, rec := mustNew(t, `
		function on_say(ev)
			local heard = self:get("heard") or {}
			heard[#heard+1] = ev.text
			self:set("heard", heard)
			self:set("meta", {count = #heard, ok = true, who = ev.actor})
		end
		function on_tick(ev)
			local heard = self:get("heard")
			room.say(heard[#heard] .. "/" .. #heard .. "/" .. self:get("meta").who)
		end
	`)
	for _, text := range []string{"hello", "world"} {
		if err := s.Dispatch(Event{Kind: "say", Actor: "alice", Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	if got := store.data["heard"]; got != `["hello","world"]` {
		t.Fatalf("stored JSON = %s", got)
	}
	if got := store.data["meta"]; got != `{"count":2,"ok":true,"who":"alice"}` {
		t.Fatalf("stored JSON = %s", got)
	}
	if err := s.Dispatch(Event{Kind: "tick"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.says, []string{"world/2/alice"}) {
		t.Fatalf("says = %q", rec.says)
	}
}

func TestMemoryRejectsUnstorableValues(t *testing.T) {
	for _, body := range []string{
		`self:set("k", function() end)`,
		`self:set("k", {1, 2, x = 3})`,
		`self:set("k", 0/0)`,
		`local t = {} t.t = t self:set("k", t)`,
		`self:set("k", ("x"):rep(MAX))`,
		`self:set("", 1)`,
	} {
		s, store, _ := mustNew(t, strings.ReplaceAll("function on_tick() "+body+" end", "MAX", "20000"))
		if err := s.Dispatch(Event{Kind: "tick"}); err == nil {
			t.Errorf("%s: want error", body)
		}
		if len(store.data) != 0 {
			t.Errorf("%s: stored %v", body, store.data)
		}
	}
}

func TestEmitAndCap(t *testing.T) {
	s, _, rec := mustNew(t, `
		rec = 0
		function on_enter(ev)
			room.say("hi " .. ev.actor)
			room:emote("waves")
			room.tell(ev.actor, "psst")
			log("greeted")
			for i = 1, 100 do room.say("spam") end
		end
		function on_tick() room.say(table.concat(room.occupants(), "+")) end
	`)
	rec.occupants = []string{"alice", "bob"}
	if err := s.Dispatch(Event{Kind: "enter", Actor: "alice"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.says, []string{"hi alice"}) || !reflect.DeepEqual(rec.emotes, []string{"waves"}) ||
		!reflect.DeepEqual(rec.tells, [][2]string{{"alice", "psst"}}) {
		t.Fatalf("emits = say %q emote %q tell %q (MaxEmits is 3)", rec.says, rec.emotes, rec.tells)
	}
	if len(rec.logs) != 2 || rec.logs[0] != "greeted" {
		t.Fatalf("logs = %q, want the script's line plus one cap notice", rec.logs)
	}
	// The budget resets for the next handler invocation.
	if err := s.Dispatch(Event{Kind: "tick"}); err != nil {
		t.Fatal(err)
	}
	if got := rec.says[len(rec.says)-1]; got != "alice+bob" {
		t.Fatalf("occupants line = %q", got)
	}
}

func TestVerbsStayInSyncWithDispatch(t *testing.T) {
	s, store, _ := mustNew(t, `
		verbs = {
			sign = function(ev) self:set("entry", ev.args[1] .. " from " .. ev.actor) end,
			buy = function(ev) end,
			notaverb = 5,
		}
	`)
	if got := s.Verbs(); !reflect.DeepEqual(got, []string{"buy", "sign"}) {
		t.Fatalf("Verbs() = %v", got)
	}
	if err := s.Dispatch(Event{Kind: "verb", Verb: "sign", Actor: "alice", Args: []string{"hello"}}); err != nil {
		t.Fatal(err)
	}
	if store.data["entry"] != `"hello from alice"` {
		t.Fatalf("entry = %s", store.data["entry"])
	}
	for _, verb := range []string{"unknown", "notaverb"} {
		if err := s.Dispatch(Event{Kind: "verb", Verb: verb}); err != nil {
			t.Fatalf("Dispatch(%s) = %v, want no-op", verb, err)
		}
	}
}

func TestTickSeconds(t *testing.T) {
	s, _, _ := mustNew(t, `tick = 30`)
	if got := s.TickSeconds(); got != 30 {
		t.Fatalf("TickSeconds() = %d", got)
	}
	s, _, _ = mustNew(t, `x = 1`)
	if got := s.TickSeconds(); got != 0 {
		t.Fatalf("TickSeconds() without tick = %d", got)
	}
}

func TestBadScripts(t *testing.T) {
	if _, err := New(`function (`, Options{}, newMemStore(), &recorder{}); err == nil {
		t.Fatal("syntax error was not reported")
	}
	if _, err := New(`error("boom")`, Options{}, newMemStore(), &recorder{}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("top-level error = %v", err)
	}
	s, _, _ := mustNew(t, `
		function on_say() error("kaput") end
		function on_leave() local x = nil; return x.y end
	`)
	if err := s.Dispatch(Event{Kind: "say"}); err == nil || !strings.Contains(err.Error(), "kaput") {
		t.Fatalf("handler error = %v", err)
	}
	if err := s.Dispatch(Event{Kind: "leave"}); err == nil {
		t.Fatal("nil index error not reported")
	}
	if err := s.Dispatch(Event{Kind: "tick"}); err != nil {
		t.Fatalf("missing handler = %v, want no-op", err)
	}
}

func TestSelfAndEventFields(t *testing.T) {
	s, _, rec := mustNew(t, `
		function on_say(ev) room.say(self.name .. "@" .. self.room .. ":" .. ev.kind .. ":" .. ev.actor .. ":" .. ev.text .. ":" .. ev.now) end
	`)
	if err := s.Dispatch(Event{Kind: "say", Actor: "alice", Text: "yo", Now: 42}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.says, []string{"parrot@Workshop:say:alice:yo:42"}) {
		t.Fatalf("says = %q", rec.says)
	}
}

func TestRandomIsPerScript(t *testing.T) {
	s, _, rec := mustNew(t, `
		function on_tick() math.randomseed(1); room.say(math.random(1, 1000000) .. "," .. math.random(5)) end
	`)
	for i := 0; i < 2; i++ {
		if err := s.Dispatch(Event{Kind: "tick"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(rec.says) != 2 || rec.says[0] != rec.says[1] {
		t.Fatalf("seeded sequence not reproducible: %q", rec.says)
	}
}
