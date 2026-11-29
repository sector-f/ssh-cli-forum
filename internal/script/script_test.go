package script

import (
	"errors"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	lua "github.com/yuin/gopher-lua"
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

// runTick compiles src, runs its on_tick once and returns what it said. Unlike
// mustNew it allows plenty of output per handler.
func runTick(t *testing.T, src string) ([]string, error) {
	t.Helper()
	rec := &recorder{}
	s, err := New(src, Options{Name: "t", Timeout: 2 * time.Second, MaxEmits: 100}, newMemStore(), rec)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	err = dispatchWithin(t, s)
	s.Close() // only reached when the handler returned
	return rec.says, err
}

// dispatchWithin runs one tick handler and fails the test if it does not return
// within a couple of seconds, so a wedged builtin fails fast instead of hanging.
func dispatchWithin(t *testing.T, s *Script) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.Dispatch(Event{Kind: "tick"}) }()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("handler was not stopped: a Go builtin ran past the handler budget")
		return nil
	}
}

// newUnclosed is mustNew without the cleanup that closes the script: Close waits
// for a running handler, so a wedged one would hang the whole test binary
// instead of failing fast.
func newUnclosed(t *testing.T, src string) *Script {
	t.Helper()
	s, err := New(src, Options{Name: "t", Timeout: 50 * time.Millisecond}, newMemStore(), &recorder{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return s
}

func TestBacktrackingPatternsCannotWedgeTheRuntime(t *testing.T) {
	s := newUnclosed(t, `
		function on_tick()
			if ("a"):rep(5000):find(".-.-.-.-.-.-b") ~= nil then error("matched") end
		end
	`)
	if err := dispatchWithin(t, s); err != nil {
		t.Fatalf("literal find of a pattern-looking needle = %v, want nil", err)
	}

	s = newUnclosed(t, `
		function on_tick() local r = ("x"):rep(6000):gsub("x", ("y"):rep(6000)) end
	`)
	if err := dispatchWithin(t, s); err == nil {
		t.Fatalf("gsub script error = %v, want an error (gsub is nil)", err)
	}
}

func TestStringFindIsLiteral(t *testing.T) {
	says, err := runTick(t, `
		function on_tick()
			local function show(...) room.say(table.concat({...}, ",")) end
			show(("a.b-c"):find("."))
			show(("a.b-c"):find("b-c"))
			show(("a.b-c"):find("%a") or "nil")
			show(string.find("hello", "l", 4))
			show(string.find("hello", "l", -2))
			show(string.find("hello", "l", 10) or "nil")
			show(string.find("hello", "", 3))
			show(string.find("hello", "", 6))
			show(string.find("hello", "", 7) or "nil")
			show(string.find("hello", "z") or "nil")
			show(string.find("a.b", ".", 1, false))
			show(string.find("hello", "h", -100))
		end
	`)
	if err != nil {
		t.Fatal(err)
	}
	// This is the first match of each needle, taken literally.
	want := []string{"2,2", "3,5", "nil", "4,4", "4,4", "nil", "3,2", "6,5", "nil", "nil", "2,2", "1,1"}
	if !reflect.DeepEqual(says, want) {
		t.Fatalf("find results = %q, want %q", says, want)
	}
}

func TestStringReplace(t *testing.T) {
	says, err := runTick(t, `
		function on_tick()
			room.say(("a.b.c"):replace(".", "-"))
			room.say(string.replace("aaa", "a", "bb"))
			room.say(string.replace("abc", "x", "y"))
			room.say(string.replace("abc", "b", ""))
			room.say(tostring(pcall(string.replace, "abc", "", "x")))
			local ok, msg = pcall(string.replace, "abc", "", "x")
			room.say(msg)
			local ok, msg = pcall(string.replace, ("x"):rep(60000), "x", "yy")
			room.say(msg)
		end
	`)
	if err != nil {
		t.Fatal(err)
	}
	if len(says) != 7 {
		t.Fatalf("says = %q", says)
	}
	for i, want := range []string{"a-b-c", "bbbbbb", "abc", "ac", "false"} {
		if says[i] != want {
			t.Errorf("says[%d] = %q, want %q", i, says[i], want)
		}
	}
	if !strings.Contains(says[5], "must not be empty") {
		t.Errorf("empty old error = %q", says[5])
	}
	if !strings.Contains(says[6], "string.replace result too large") {
		t.Errorf("oversize error = %q", says[6])
	}
}

func TestStringFormatWidthIsBounded(t *testing.T) {
	says, err := runTick(t, `
		function on_tick()
			for _, f in ipairs({"%1000000000d", "%.1000000000f", "%100s", "%5.100f", "%*d", "%[1]*d", "%-1000s", "%+0100d"}) do
				local ok = pcall(string.format, f, 1)
				room.say(f .. "=" .. tostring(ok))
			end
			room.say(string.format("%5d|%-5s|%05.1f|%%|%x|%q", 42, "ab", 3.14159, 255, "z"))
			room.say(string.format("%99d", 1):len())
		end
	`)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"%1000000000d=false", "%.1000000000f=false", "%100s=false", "%5.100f=false",
		"%*d=false", "%[1]*d=false", "%-1000s=false", "%+0100d=false"} {
		if says[i] != want {
			t.Errorf("says[%d] = %q, want %q", i, says[i], want)
		}
	}
	if says[8] != "   42|ab   |003.1|%|ff|\"z\"" {
		t.Errorf("ordinary format = %q", says[8])
	}
	if says[9] != "99" {
		t.Errorf("width 99 length = %q", says[9])
	}
}

func TestTableConcatIsBounded(t *testing.T) {
	says, err := runTick(t, `
		function on_tick()
			local big = ("x"):rep(30000)
			local ok, msg = pcall(table.concat, {big, big, big}, "-")
			room.say(tostring(ok) .. ":" .. tostring(msg))
			room.say(table.concat({1, "a", 2.5}, ","))
			room.say(table.concat({"a", "b", "c"}, "-", 2, 3))
			room.say(table.concat({}, ","))
			local ok2 = pcall(table.concat, {big, big}, ("y"):rep(10000))
			room.say(tostring(ok2))
		end
	`)
	if err != nil {
		t.Fatal(err)
	}
	if len(says) != 5 || !strings.HasPrefix(says[0], "false:") || !strings.Contains(says[0], "table.concat result too large") {
		t.Fatalf("oversize concat = %q", says)
	}
	if says[1] != "1,a,2.5" || says[2] != "b-c" || says[3] != "" || says[4] != "false" {
		t.Fatalf("concat results = %q", says)
	}
}

// expectedKeys is the complete set of names a script can see. A gopher-lua
// upgrade or an edit to newSandbox must not widen it silently: every entry
// here has been reviewed for single-call cost and escape potential.
var expectedKeys = map[string][]string{
	"_G": {"_GOPHER_LUA_VERSION", "_VERSION", "assert", "error", "getfenv", "getmetatable", "ipairs",
		"log", "math", "next", "pairs", "pcall", "rawequal", "rawget", "rawset", "room", "select",
		"self", "setfenv", "setmetatable", "string", "table", "tonumber", "tostring", "type", "unpack", "xpcall"},
	"string": {"__index", "byte", "char", "find", "format", "len", "lower", "rep", "replace", "reverse", "sub", "upper"},
	"table":  {"concat", "getn", "insert", "maxn", "remove", "sort"},
	"math": {"abs", "acos", "asin", "atan", "atan2", "ceil", "cos", "cosh", "deg", "exp", "floor", "fmod",
		"frexp", "huge", "ldexp", "log", "log10", "max", "min", "mod", "modf", "pi", "pow", "rad", "random",
		"randomseed", "sin", "sinh", "sqrt", "tan", "tanh"},
}

func TestSandboxExposesOnlyAllowlistedFunctions(t *testing.T) {
	s, _, _ := mustNew(t, `x = 1`)
	keys := func(tb *lua.LTable) []string {
		var out []string
		tb.ForEach(func(k, _ lua.LValue) { out = append(out, k.String()) })
		sort.Strings(out)
		return out
	}
	// "x" is the test script's own global.
	got := keys(s.L.G.Global)
	var filtered []string
	for _, k := range got {
		if k != "x" {
			filtered = append(filtered, k)
		}
	}
	if !reflect.DeepEqual(filtered, expectedKeys["_G"]) {
		t.Errorf("global keys = %q\nwant %q", filtered, expectedKeys["_G"])
	}
	for _, lib := range []string{"string", "table", "math"} {
		tb, ok := s.L.GetGlobal(lib).(*lua.LTable)
		if !ok {
			t.Fatalf("%s is not a table", lib)
		}
		if got := keys(tb); !reflect.DeepEqual(got, expectedKeys[lib]) {
			t.Errorf("%s keys = %q\nwant %q", lib, got, expectedKeys[lib])
		}
	}
	// string values dispatch methods through the string table.
	if mt, ok := s.L.GetMetatable(lua.LString("")).(*lua.LTable); !ok || mt != s.L.GetGlobal("string") {
		t.Errorf("string metatable is not the audited string table")
	}
}

// newWith compiles src with explicit options (a generous timeout unless given),
// for the budget tests. The script is closed when the test ends.
func newWith(t *testing.T, src string, opts Options) (*Script, *recorder, error) {
	t.Helper()
	if opts.Timeout == 0 {
		opts.Timeout = 5 * time.Second
	}
	rec := &recorder{}
	s, err := New(src, opts, newMemStore(), rec)
	if err == nil {
		t.Cleanup(s.Close)
	}
	return s, rec, err
}

func TestConcatDoublingHitsAllocationBudget(t *testing.T) {
	s, _, err := newWith(t, `
		function on_tick()
			local s = ("x"):rep(1024)
			while true do s = s .. s; big = s end
		end
	`, Options{MaxAllocBytes: 8 << 20})
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	err = s.Dispatch(Event{Kind: "tick"})
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("Dispatch error = %v, want ErrMemoryBudget", err)
	}
	if errors.Is(err, ErrTimeout) {
		t.Fatalf("budget abort was reported as a timeout: %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("budget abort took %v", elapsed)
	}
	// An 8 MB budget polled every 2ms may overshoot a little, but nowhere near
	// the hundreds of MB an unchecked doubling loop reaches.
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 512<<20 {
		t.Fatalf("handler allocated %d MB before it was stopped", allocated>>20)
	}
	s.Close()
	s = nil
	runtime.GC()
	runtime.GC()
	var live runtime.MemStats
	runtime.ReadMemStats(&live)
	if live.HeapAlloc > 128<<20 {
		t.Fatalf("heap after the script is gone = %d MB", live.HeapAlloc>>20)
	}
}

func TestAllocationWatchdogDoesNotLeakGoroutines(t *testing.T) {
	s, _, err := newWith(t, `function on_tick() local x = {} end`, Options{})
	if err != nil {
		t.Fatal(err)
	}
	base := runtime.NumGoroutine()
	for i := 0; i < 200; i++ {
		if err := s.Dispatch(Event{Kind: "tick"}); err != nil {
			t.Fatal(err)
		}
	}
	// stop() joins the watchdog, so none can be left over once Dispatch returns.
	if n := runtime.NumGoroutine(); n > base+2 {
		t.Fatalf("goroutines grew from %d to %d across 200 handlers", base, n)
	}
}

func TestRetainedStateIsBounded(t *testing.T) {
	for name, src := range map[string]string{
		"global": `
			function on_tick()
				hoard = hoard or {}
				for i = 1, 1000 do hoard[#hoard+1] = ("x"):rep(100) end
			end`,
		"upvalue": `
			local hoard = {}
			function on_tick()
				for i = 1, 1000 do hoard[#hoard+1] = ("x"):rep(100) end
			end`,
		"nested upvalue": `
			local function make()
				local hoard = {}
				return function() for i = 1, 1000 do hoard[#hoard+1] = ("x"):rep(100) end end
			end
			local add = make()
			function on_tick() add() end`,
		"metatable": `
			local mt = {}
			function on_tick()
				hoard = hoard or setmetatable({}, mt)
				for i = 1, 1000 do mt[#mt+1] = ("x"):rep(100) end
			end`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _, err := newWith(t, src, Options{MaxStateBytes: 256 << 10})
			if err != nil {
				t.Fatal(err)
			}
			var failed error
			dispatches := 0
			for i := 0; i < 10 && failed == nil; i++ {
				failed = s.Dispatch(Event{Kind: "tick"})
				dispatches++
			}
			if !errors.Is(failed, ErrStateTooLarge) {
				t.Fatalf("after %d dispatches error = %v, want ErrStateTooLarge", dispatches, failed)
			}
			if dispatches < 2 {
				t.Fatalf("tripped on the first dispatch (%d bytes of data is under the limit)", 1000*(100+32))
			}
		})
	}
}

func TestStateAuditHandlesCyclesAndSharing(t *testing.T) {
	s, _, err := newWith(t, `
		a = {}; b = {a}; a[1] = b; a.self = a
		shared = {("x"):rep(1000)}
		for i = 1, 100 do list = list or {}; list[i] = shared end
		function on_tick() end
	`, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Dispatch(Event{Kind: "tick"}); err != nil {
		t.Fatal(err)
	}
}

func TestNormalScriptsAreUnaffectedByBudgets(t *testing.T) {
	s, _, rec := mustNew(t, parrotLike)
	for i := 0; i < 50; i++ {
		if err := s.Dispatch(Event{Kind: "say", Actor: "alice", Text: "squawk"}); err != nil {
			t.Fatal(err)
		}
		if err := s.Dispatch(Event{Kind: "tick"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(rec.says) == 0 {
		t.Fatal("parrot never spoke")
	}
}

const parrotLike = `
	tick = 1
	local heard
	function on_say(ev) heard = ev.text; self:set("heard", ev.text) end
	function on_tick(ev)
		local h = self:get("heard")
		if h then self:set("heard", nil); room.say(h) end
	end
`

func TestTimeoutIsDistinguishable(t *testing.T) {
	s, _, err := newWith(t, `function on_tick() while true do end end`, Options{Timeout: 30 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Dispatch(Event{Kind: "tick"})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("Dispatch error = %v, want ErrTimeout", err)
	}
	if errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("timeout reported as a memory failure: %v", err)
	}
	if _, _, err := newWith(t, `while true do end`, Options{Timeout: 30 * time.Millisecond}); !errors.Is(err, ErrTimeout) {
		t.Fatalf("top-level loop error = %v, want ErrTimeout", err)
	}
	// An ordinary script error is neither.
	s2, _, _ := newWith(t, `function on_tick() error("kaput") end`, Options{})
	if err := s2.Dispatch(Event{Kind: "tick"}); err == nil || errors.Is(err, ErrTimeout) || errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("plain error = %v", err)
	}
}

// TestStringFormatTotalOutputIsBounded: one string.format call is an
// uninterruptible Go call, so its total output must be refused up front. The
// sizes here are deliberately small (18 MB); the real attack scales the same
// shape to gigabytes.
func TestStringFormatTotalOutputIsBounded(t *testing.T) {
	s, _, err := newWith(t, `
		function on_tick()
			local big = ("x"):rep(60000)
			local t = {}
			for i = 1, 300 do t[i] = big end
			local out = string.format(("%s"):rep(300), unpack(t))
			big_result = out
		end
	`, Options{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err = dispatchWithin(t, s)
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("a 300-conversion format of 60 KB strings was allowed")
	}
	if errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("call was only caught by the allocation watchdog after it ran: %v", err)
	}
	if !strings.Contains(err.Error(), "conversions") {
		t.Errorf("error = %v, want one about the conversion count", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 4<<20 {
		t.Fatalf("handler allocated %d MB; the format call should have been refused up front", allocated>>20)
	}
}

func TestStringFormatLimits(t *testing.T) {
	says, err := runTick(t, `
		local big = ("x"):rep(64 * 1024)
		local over = big .. "x"
		local lazy = setmetatable({}, {__tostring = function() return "huge" end})
		local function try(...) local ok, e = pcall(string.format, ...); return (tostring(ok) .. ":" .. tostring(e)):sub(1, 80) end
		function on_tick()
			room.say(try(("%d"):rep(32), unpack({1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32})))
			room.say(try(("%d"):rep(33), unpack({1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33})))
			room.say(try(("%%"):rep(1000)):sub(1, 5))
			room.say(try("%s", big):sub(1, 5))
			room.say(try("%s", over))
			room.say(try("%s", {}))
			room.say(try("%s", lazy))
			room.say(try("%s", room.say))
			room.say(try("%d|%s|%s|%s", 7, "s", true, nil))
			room.say(try(over))
			room.say(try("%s", 1, {}))
		end
	`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(says[0], "true:") {
		t.Errorf("32 conversions = %q", says[0])
	}
	if !strings.HasPrefix(says[1], "false:") || !strings.Contains(says[1], "32 conversions") {
		t.Errorf("33 conversions = %q", says[1])
	}
	if says[2] != "true:" {
		t.Errorf("1000 literal percents = %q", says[2])
	}
	if says[3] != "true:" {
		t.Errorf("64 KB string argument = %q", says[3])
	}
	for i, want := range map[int]string{4: "longer than", 5: "must be a string, number or boolean",
		6: "must be a string, number or boolean", 7: "must be a string, number or boolean",
		9: "format string longer", 10: "must be a string, number or boolean"} {
		if !strings.HasPrefix(says[i], "false:") || !strings.Contains(says[i], want) {
			t.Errorf("says[%d] = %q, want an error containing %q", i, says[i], want)
		}
	}
	if says[8] != "true:7|s|true|nil" {
		t.Errorf("mixed plain arguments = %q", says[8])
	}
}

func TestStringFormatStillFormats(t *testing.T) {
	says, err := runTick(t, `
		function on_tick()
			room.say(string.format("%d", 42))
			room.say(string.format("%5.2f", 3.14159))
			room.say(string.format("%s", "hi"))
			room.say(string.format("%-10s|", "left"))
			room.say(string.format("%x", 255))
			room.say(string.format("%q", "q"))
			room.say(string.format("100%%"))
			room.say(("%s: %d"):format("a", 3))
			room.say(string.format("%s", tostring(setmetatable({}, {__tostring = function() return "custom" end}))))
		end
	`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"42", " 3.14", "hi", "left      |", "ff", `"q"`, "100%", "a: 3", "custom"}
	if !reflect.DeepEqual(says, want) {
		t.Fatalf("says = %q, want %q", says, want)
	}
}

// TestBuiltinsWithManyValuesAreBounded audits the other builtins whose single
// Go call scales with the number of values on the stack: the registry is fixed
// at 8192 slots, so unpack, string.byte and friends overflow with a Lua error
// long before they can produce anything large.
func TestBuiltinsWithManyValuesAreBounded(t *testing.T) {
	s, rec, err := newWith(t, `
		local function try(f, ...) local ok = pcall(f, ...); return ok end
		function on_tick()
			local t = {}
			for i = 1, 100000 do t[i] = 65 end
			local big = ("x"):rep(60000)
			local ok = {}
			ok[#ok+1] = try(function() return string.char(unpack(t)) end)
			ok[#ok+1] = try(function() return select("#", unpack(t)) end)
			ok[#ok+1] = try(function() return string.byte(big, 1, -1) end)
			ok[#ok+1] = try(function() return select(2, string.byte(big, 1, -1)) end)
			ok[#ok+1] = try(function() return table.concat({unpack(t)}) end)
			ok[#ok+1] = try(function() return unpack(t, 1, 1e9) end)
			ok[#ok+1] = try(function() return string.format(("%d"):rep(10), unpack(t)) end)
			for i, v in ipairs(ok) do room.say(i .. "=" .. tostring(v)) end
		end
	`, Options{Timeout: 2 * time.Second, MaxEmits: 100})
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err = dispatchWithin(t, s)
	if len(rec.says) != 7 {
		t.Fatalf("says = %q", rec.says)
	}
	for _, say := range rec.says {
		if !strings.HasSuffix(say, "=false") {
			t.Errorf("%s: call with a huge number of values succeeded", say)
		}
	}
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 32<<20 {
		t.Fatalf("handler allocated %d MB", allocated>>20)
	}
}
