// Package script runs a single world object's Lua behavior in a sandbox.
//
// The package is deliberately independent of the rest of the project: everything
// it needs from the outside world is injected through the Store and Emitter
// interfaces, which makes it testable in isolation. A Script is not safe for
// concurrent use by multiple goroutines beyond the serialization it applies
// itself; the world runtime drives each one from a single goroutine anyway.
package script

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"runtime/metrics"
	"sort"
	"strings"
	"sync"
	"time"

	lua "github.com/yuin/gopher-lua"
)

const (
	// MaxValueBytes bounds the JSON size of one value stored with self:set.
	MaxValueBytes = 16 * 1024
	// MaxKeyLength bounds the length of a key passed to self:get/self:set.
	MaxKeyLength = 64
	// maxStringRep bounds the result of string.rep, string.replace and
	// table.concat, and each string argument (and the format itself) of
	// string.format, which would otherwise let a script allocate gigabytes inside
	// a single Go call that the timeout cannot interrupt.
	maxStringRep = 64 * 1024
	// maxJSONDepth bounds nesting of tables converted to JSON.
	maxJSONDepth = 16

	defaultTimeout       = 100 * time.Millisecond
	defaultMaxEmits      = 5
	defaultMaxAllocBytes = 64 << 20
	defaultMaxStateBytes = 4 << 20

	// allocPollInterval is how often the allocation watchdog samples the
	// process's allocation counter while a handler runs.
	allocPollInterval = 2 * time.Millisecond
)

var (
	// ErrTimeout is returned (wrapped) when a handler is stopped by its
	// wall-clock budget.
	ErrTimeout = errors.New("script timed out")
	// ErrMemoryBudget is returned (wrapped) when a handler allocated more than
	// Options.MaxAllocBytes while it ran and was aborted.
	ErrMemoryBudget = errors.New("script exceeded its allocation budget")
	// ErrStateTooLarge is returned (wrapped) when the data a script's Lua state
	// retains between handlers exceeds Options.MaxStateBytes.
	ErrStateTooLarge = errors.New("script retains too much memory")
)

// Store is the per-object persistent key/value memory behind self:get/self:set.
// Values are opaque JSON strings; the engine handles Lua<->JSON conversion.
type Store interface {
	Get(key string) (value string, ok bool, err error)
	Set(key, value string) error
}

// Emitter is how a script affects the world. Implementations enforce their own
// rate limits and route to the room; the engine only caps calls per handler.
type Emitter interface {
	Say(text string)         // attributed to the object
	Emote(text string)       // an action by the object; the implementation chooses the rendering
	Tell(actor, text string) // private line to one present member
	Occupants() []string     // names currently in the room
	Log(text string)         // author-only debug log
}

// Event is one thing the script may react to.
type Event struct {
	Kind  string   // "enter" | "leave" | "say" | "examine" | "tick" | "verb"
	Actor string   // member name (empty for tick)
	Text  string   // say body
	Verb  string   // verb name (Kind == "verb")
	Args  []string // verb arguments
	Now   int64    // unix seconds
}

// Options configures a Script.
type Options struct {
	Name     string        // self.name
	Room     string        // self.room
	Timeout  time.Duration // per-handler wall-clock budget (default 100ms)
	MaxEmits int           // max say/emote/tell calls per handler invocation (default 5)

	// MaxAllocBytes aborts a handler that allocates more than this many bytes
	// while it runs (default 64 MB). The allocation counter is process-wide, so
	// allocations by other goroutines during the handler also count; with a
	// budget this large and handlers capped at ~100ms that is only noise.
	MaxAllocBytes uint64
	// MaxStateBytes bounds the data the script's state retains (strings plus a
	// small per-entry cost) once a handler has finished (default 4 MB).
	MaxStateBytes int
}

// Script is one compiled, sandboxed object script.
type Script struct {
	mu     sync.Mutex
	L      *lua.LState
	opts   Options
	store  Store
	emit   Emitter
	rng    *rand.Rand
	emits  int // emits used by the handler currently running
	capped bool
	closed bool
}

// Limits are the engine's own limits as they apply when Options leaves them at
// their defaults. Help text and documentation read them from here so they cannot
// drift from the code.
type Limits struct {
	Timeout              time.Duration // wall-clock budget of one handler
	MaxEmits             int           // say/emote/tell calls per handler
	MaxAllocBytes        uint64        // bytes one handler may allocate
	MaxStateBytes        int           // bytes of data a script may keep in its variables
	MaxValueBytes        int           // JSON size of one self:set value
	MaxKeyLength         int           // bytes in a self:get/self:set key
	MaxStringBytes       int           // longest string rep, replace, concat and format arguments produce or take
	MaxFormatConversions int           // conversions in one string.format
	MaxFormatWidth       int           // width or precision of a string.format conversion
}

// DefaultLimits returns the limits a script gets with zero Options.
func DefaultLimits() Limits {
	return Limits{
		Timeout: defaultTimeout, MaxEmits: defaultMaxEmits,
		MaxAllocBytes: defaultMaxAllocBytes, MaxStateBytes: defaultMaxStateBytes,
		MaxValueBytes: MaxValueBytes, MaxKeyLength: MaxKeyLength, MaxStringBytes: maxStringRep,
		MaxFormatConversions: maxFormatConversions, MaxFormatWidth: maxFormatWidth,
	}
}

// New compiles src in a fresh sandbox. A syntax error or a top-level runtime
// error (the chunk's own body) is returned here, so the authoring flow can show
// it. The chunk typically only defines functions and the `verbs`/`tick` globals.
func New(src string, opts Options, store Store, emit Emitter) (*Script, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.MaxEmits <= 0 {
		opts.MaxEmits = defaultMaxEmits
	}
	if opts.MaxAllocBytes == 0 {
		opts.MaxAllocBytes = defaultMaxAllocBytes
	}
	if opts.MaxStateBytes <= 0 {
		opts.MaxStateBytes = defaultMaxStateBytes
	}
	s := &Script{
		opts:  opts,
		store: store,
		emit:  emit,
		rng:   rand.New(rand.NewSource(time.Now().UnixNano())),
	}
	s.L = newSandbox()
	s.installAPI()

	fn, err := s.L.Load(strings.NewReader(src), "script")
	if err != nil {
		s.L.Close()
		return nil, err
	}
	if err := s.protectedCall(fn); err != nil {
		s.L.Close()
		return nil, err
	}
	if err := s.checkState(); err != nil {
		s.L.Close()
		return nil, err
	}
	return s, nil
}

// Names a script may see. Everything else the gopher-lua libraries define is
// removed, so a library upgrade can never widen the sandbox silently (see
// TestSandboxExposesOnlyAllowlistedFunctions).
//
// Deliberately absent: string.match/gmatch/gsub/gfind, whose Lua patterns can
// be made exponential inside a single Go call that the handler timeout cannot
// interrupt; string.dump; the base functions that load code or print.
// string.find is replaced by a literal search and string.replace is added.
//
// string.rep, string.format and table.concat are wrapped so their output size is
// checked before the (uninterruptible) Go call runs; string.format additionally
// accepts only string, number, boolean and nil arguments. The builtins that
// spread over many values (unpack, string.byte, string.char, select) are
// bounded by the Lua registry, which is fixed at 8192 slots.
var (
	allowedGlobals = []string{
		"_GOPHER_LUA_VERSION", "_VERSION", "assert", "error", "getfenv", "getmetatable", "ipairs",
		"math", "next", "pairs", "pcall", "rawequal", "rawget", "rawset", "select", "setfenv",
		"setmetatable", "string", "table", "tonumber", "tostring", "type", "unpack", "xpcall",
	}
	allowedString = []string{"__index", "byte", "char", "find", "format", "len", "lower", "rep", "replace", "reverse", "sub", "upper"}
	allowedTable  = []string{"concat", "getn", "insert", "maxn", "remove", "sort"}
	allowedMath   = []string{
		"abs", "acos", "asin", "atan", "atan2", "ceil", "cos", "cosh", "deg", "exp", "floor", "fmod",
		"frexp", "huge", "ldexp", "log", "log10", "max", "min", "mod", "modf", "pi", "pow", "rad", "random",
		"randomseed", "sin", "sinh", "sqrt", "tan", "tanh",
	}
)

// restrict removes every key of t that is not in allowed.
func restrict(t *lua.LTable, allowed []string) {
	keep := make(map[string]bool, len(allowed))
	for _, k := range allowed {
		keep[k] = true
	}
	var drop []lua.LValue
	t.ForEach(func(k, _ lua.LValue) {
		if ks, ok := k.(lua.LString); !ok || !keep[string(ks)] {
			drop = append(drop, k)
		}
	})
	for _, k := range drop {
		t.RawSet(k, lua.LNil)
	}
}

func newSandbox() *lua.LState {
	L := lua.NewState(lua.Options{
		SkipOpenLibs:        true,
		CallStackSize:       128,
		RegistrySize:        1024 * 8,
		IncludeGoStackTrace: false,
	})
	for _, lib := range []struct {
		name string
		fn   lua.LGFunction
	}{
		{lua.BaseLibName, lua.OpenBase},
		{lua.TabLibName, lua.OpenTable},
		{lua.StringLibName, lua.OpenString},
		{lua.MathLibName, lua.OpenMath},
	} {
		L.Push(L.NewFunction(lib.fn))
		L.Push(lua.LString(lib.name))
		L.Call(1, 0)
	}
	// os, io, debug, channel and coroutine are intentionally never opened.
	restrict(L.G.Global, allowedGlobals)
	if str, ok := L.GetGlobal("string").(*lua.LTable); ok {
		wrapBounded(L, str, "rep", boundStringRep)
		wrapBounded(L, str, "format", boundFormat)
		str.RawSetString("find", L.NewFunction(strFindLiteral))
		str.RawSetString("replace", L.NewFunction(strReplaceLiteral))
		restrict(str, allowedString)
	}
	if tab, ok := L.GetGlobal("table").(*lua.LTable); ok {
		wrapBounded(L, tab, "concat", boundTableConcat)
		restrict(tab, allowedTable)
	}
	if m, ok := L.GetGlobal("math").(*lua.LTable); ok {
		restrict(m, allowedMath)
	}
	return L
}

// wrapBounded replaces lib[name] with a function that first runs check on the
// call's arguments (raising a Lua error if the call would be too expensive) and
// then forwards to the original Go implementation with the same stack.
func wrapBounded(L *lua.LState, lib *lua.LTable, name string, check func(L *lua.LState)) {
	orig, ok := lib.RawGetString(name).(*lua.LFunction)
	if !ok || !orig.IsG {
		return
	}
	lib.RawSetString(name, L.NewFunction(func(L *lua.LState) int {
		check(L)
		return orig.GFunction(L)
	}))
}

func boundStringRep(L *lua.LState) {
	s, n := L.CheckString(1), L.CheckInt(2)
	if n > 0 && len(s) > 0 && len(s) > maxStringRep/n {
		L.RaiseError("string.rep result too large")
	}
}

// Limits on one string.format call. Together they bound its output to about
// maxFormatConversions * maxStringRep (2 MB) plus the format string itself:
// string.format is a single Go call that neither the timeout nor the allocation
// watchdog can interrupt, so its worst case must be small before it starts.
const (
	// maxFormatWidth bounds the width and precision of one conversion. Go's fmt
	// would otherwise happily pad a value to gigabytes.
	maxFormatWidth = 99
	// maxFormatConversions bounds the number of conversions (other than %%).
	maxFormatConversions = 32
)

func boundFormat(L *lua.LState) {
	f := L.CheckString(1)
	if len(f) > maxStringRep {
		L.RaiseError("string.format: format string longer than %d bytes", maxStringRep)
	}
	conversions := 0
	for i := 0; i < len(f); i++ {
		if f[i] != '%' {
			continue
		}
		i++
		if i < len(f) && f[i] == '%' {
			continue // a literal percent sign, not a conversion
		}
		if conversions++; conversions > maxFormatConversions {
			L.RaiseError("string.format: more than %d conversions in a format", maxFormatConversions)
		}
		run, digits := 0, false
		for ; i < len(f); i++ {
			c := f[i]
			switch {
			case c >= '0' && c <= '9':
				if !digits {
					run, digits = 0, true
				}
				if run = run*10 + int(c-'0'); run > maxFormatWidth {
					L.RaiseError("string.format: width or precision above %d", maxFormatWidth)
				}
				continue
			case c == '*' || c == '[':
				// '*' takes the width from an argument and '[n]' selects one:
				// both bypass the literal check above.
				L.RaiseError("string.format: '%c' is not supported in a format", c)
			}
			digits = false
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
				break // end of this conversion
			}
		}
	}
	// Only plain values may be formatted. A table would be rendered by Go from
	// inside this call, and a string argument sets the size of the output.
	for i, top := 2, L.GetTop(); i <= top; i++ {
		switch v := L.Get(i).(type) {
		case lua.LString:
			if len(v) > maxStringRep {
				L.RaiseError("string.format: argument %d is longer than %d bytes", i, maxStringRep)
			}
		case lua.LNumber, lua.LBool, *lua.LNilType:
		default:
			L.RaiseError("string.format: argument %d must be a string, number or boolean", i)
		}
	}
}

func boundTableConcat(L *lua.LState) {
	tbl := L.CheckTable(1)
	sep := L.OptString(2, "")
	n := tbl.Len()
	i, j := L.OptInt(3, 1), L.OptInt(4, n)
	if i < 1 {
		i = 1
	}
	if j > n {
		j = n
	}
	if i > j {
		return
	}
	total := (j - i) * len(sep)
	for k := i; k <= j; k++ {
		switch v := tbl.RawGetInt(k).(type) {
		case lua.LString:
			total += len(v)
		case lua.LNumber:
			total += 32
		}
		if total > maxStringRep {
			L.RaiseError("table.concat result too large")
		}
	}
}

// strFindLiteral is string.find without patterns:
// string.find(s, needle [, init [, plain]]) -> start, end | nil. The plain
// argument is accepted for compatibility and ignored: the search is always
// literal.
func strFindLiteral(L *lua.LState) int {
	s, needle := L.CheckString(1), L.CheckString(2)
	init := L.OptInt(3, 1)
	switch {
	case init < 0:
		if init += len(s) + 1; init < 1 {
			init = 1
		}
	case init == 0:
		init = 1
	}
	if init > len(s)+1 {
		L.Push(lua.LNil)
		return 1
	}
	idx := strings.Index(s[init-1:], needle)
	if idx < 0 {
		L.Push(lua.LNil)
		return 1
	}
	start := init + idx
	L.Push(lua.LNumber(start))
	L.Push(lua.LNumber(start + len(needle) - 1))
	return 2
}

// strReplaceLiteral is string.replace(s, old, new): replace every literal
// occurrence of old. The result size is checked before it is built.
func strReplaceLiteral(L *lua.LState) int {
	s, old, repl := L.CheckString(1), L.CheckString(2), L.CheckString(3)
	if old == "" {
		L.ArgError(2, "must not be empty")
	}
	size := len(s) + strings.Count(s, old)*(len(repl)-len(old))
	if size > maxStringRep {
		L.RaiseError("string.replace result too large")
	}
	L.Push(lua.LString(strings.ReplaceAll(s, old, repl)))
	return 1
}

// installAPI exposes self, room and log, and per-state math.random.
func (s *Script) installAPI() {
	L := s.L

	self := L.NewTable()
	self.RawSetString("name", lua.LString(s.opts.Name))
	self.RawSetString("room", lua.LString(s.opts.Room))
	self.RawSetString("get", L.NewFunction(s.apiGet))
	self.RawSetString("set", L.NewFunction(s.apiSet))
	L.SetGlobal("self", self)

	room := L.NewTable()
	room.RawSetString("say", L.NewFunction(func(L *lua.LState) int {
		if text, ok := s.emitText(L, 1); ok {
			s.emit.Say(text)
		}
		return 0
	}))
	room.RawSetString("emote", L.NewFunction(func(L *lua.LState) int {
		if text, ok := s.emitText(L, 1); ok {
			s.emit.Emote(text)
		}
		return 0
	}))
	room.RawSetString("tell", L.NewFunction(func(L *lua.LState) int {
		// Accept both room.tell(actor, text) and room:tell(actor, text).
		first := skipSelf(L)
		actor := L.CheckString(first)
		if text, ok := s.emitText(L, first+1); ok {
			s.emit.Tell(actor, text)
		}
		return 0
	}))
	room.RawSetString("occupants", L.NewFunction(func(L *lua.LState) int {
		t := L.NewTable()
		for _, name := range s.emit.Occupants() {
			t.Append(lua.LString(name))
		}
		L.Push(t)
		return 1
	}))
	L.SetGlobal("room", room)

	L.SetGlobal("log", L.NewFunction(func(L *lua.LState) int {
		s.emit.Log(truncate(L.CheckString(skipSelf(L)), 500))
		return 0
	}))

	// math.random/randomseed use the process-global generator in gopher-lua, which
	// one script could reseed for everyone. Give each script its own.
	if m, ok := L.GetGlobal("math").(*lua.LTable); ok {
		m.RawSetString("random", L.NewFunction(s.mathRandom))
		m.RawSetString("randomseed", L.NewFunction(func(L *lua.LState) int {
			s.rng.Seed(L.CheckInt64(1))
			return 0
		}))
	}
}

// skipSelf returns the index of the first real argument, allowing a function to
// be called either as f(x) or as obj:f(x).
func skipSelf(L *lua.LState) int {
	if L.GetTop() >= 1 {
		if _, ok := L.Get(1).(*lua.LTable); ok {
			return 2
		}
	}
	return 1
}

func (s *Script) emitText(L *lua.LState, idx int) (string, bool) {
	if idx == 1 {
		idx = skipSelf(L)
	}
	text := L.CheckString(idx)
	if s.emits >= s.opts.MaxEmits {
		if !s.capped {
			s.capped = true
			s.emit.Log(fmt.Sprintf("emit limit of %d per event reached; further output dropped", s.opts.MaxEmits))
		}
		return "", false
	}
	s.emits++
	return text, true
}

func (s *Script) mathRandom(L *lua.LState) int {
	switch L.GetTop() {
	case 0:
		L.Push(lua.LNumber(s.rng.Float64()))
	case 1:
		n := L.CheckInt(1)
		if n < 1 {
			L.ArgError(1, "interval is empty")
		}
		L.Push(lua.LNumber(s.rng.Intn(n) + 1))
	default:
		lo, hi := L.CheckInt(1), L.CheckInt(2)+1
		if hi <= lo {
			L.ArgError(2, "interval is empty")
		}
		L.Push(lua.LNumber(s.rng.Intn(hi-lo) + lo))
	}
	return 1
}

func (s *Script) memoryKey(L *lua.LState, idx int) string {
	key := L.CheckString(idx)
	if key == "" || len(key) > MaxKeyLength {
		L.ArgError(idx, fmt.Sprintf("key must be 1-%d bytes", MaxKeyLength))
	}
	return key
}

func (s *Script) apiGet(L *lua.LState) int {
	key := s.memoryKey(L, 2)
	raw, ok, err := s.store.Get(key)
	if err != nil {
		L.RaiseError("self:get failed: %v", err)
	}
	if !ok {
		L.Push(lua.LNil)
		return 1
	}
	v, err := jsonToLua(L, raw)
	if err != nil {
		L.RaiseError("self:get: stored value for %q is unreadable: %v", key, err)
	}
	L.Push(v)
	return 1
}

func (s *Script) apiSet(L *lua.LState) int {
	key := s.memoryKey(L, 2)
	raw, err := luaToJSON(L.Get(3))
	if err != nil {
		L.RaiseError("self:set: %v", err)
	}
	if len(raw) > MaxValueBytes {
		L.RaiseError("self:set: value for %q exceeds %d bytes", key, MaxValueBytes)
	}
	if err := s.store.Set(key, raw); err != nil {
		L.RaiseError("self:set failed: %v", err)
	}
	return 0
}

// allocSample reads the process's cumulative heap allocation counter. It
// reports false if the runtime does not provide the metric.
func allocSample(sample []metrics.Sample) (uint64, bool) {
	metrics.Read(sample)
	if sample[0].Value.Kind() != metrics.KindUint64 {
		return 0, false
	}
	return sample[0].Value.Uint64(), true
}

// watchAllocations cancels ctx with ErrMemoryBudget if the process allocates
// more than max bytes before the returned stop function is called. Stop waits
// for the watchdog goroutine to exit, so none outlives the handler.
//
// The counter (/gc/heap/allocs:bytes) is cumulative and process-wide, and
// reading it does not stop the world. Other goroutines' allocations therefore
// count against the handler too; that is acceptable because the budget is far
// above what the rest of the server allocates in a handler's ~100ms.
func watchAllocations(cancel context.CancelCauseFunc, max uint64) (stop func()) {
	sample := []metrics.Sample{{Name: "/gc/heap/allocs:bytes"}}
	start, ok := allocSample(sample)
	if !ok {
		return func() {}
	}
	done, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(allocPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if now, ok := allocSample(sample); ok && now-start > max {
					cancel(ErrMemoryBudget)
					return
				}
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

// protectedCall runs fn under the handler time and allocation budgets and
// returns Lua errors (including timeouts) as Go errors.
func (s *Script) protectedCall(fn lua.LValue, args ...lua.LValue) error {
	timeoutCtx, cancelTimeout := context.WithTimeout(context.Background(), s.opts.Timeout)
	defer cancelTimeout()
	ctx, cancel := context.WithCancelCause(timeoutCtx)
	defer cancel(nil)
	s.L.SetContext(ctx)
	defer s.L.RemoveContext()
	s.emits, s.capped = 0, false

	stopWatch := watchAllocations(cancel, s.opts.MaxAllocBytes)
	err := s.L.CallByParam(lua.P{Fn: fn, NRet: 0, Protect: true}, args...)
	stopWatch()

	// A script can pcall away the abort error, so the cause is checked even
	// when the call returned normally.
	if errors.Is(context.Cause(ctx), ErrMemoryBudget) {
		return fmt.Errorf("%w (more than %d MB allocated in one handler)", ErrMemoryBudget, s.opts.MaxAllocBytes>>20)
	}
	if err == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w (limit %v)", ErrTimeout, s.opts.Timeout)
	}
	var apiErr *lua.ApiError
	if errors.As(err, &apiErr) && apiErr.Object != nil {
		return errors.New(apiErr.Object.String())
	}
	return err
}

// Accounting constants for the retained-state audit.
const (
	stateEntryCost = 32 // per table entry, function or upvalue
	stateTableCost = 48 // per table
)

// stateSize walks everything reachable from the script's globals, through table
// keys, values and metatables and the upvalues of Lua closures (scripts often
// keep data in captured locals), and returns an estimate of the bytes retained:
// string lengths plus a small constant per entry. The walk stops as soon as the
// total exceeds limit, so its own cost is bounded by limit.
func stateSize(L *lua.LState, limit int) (total int, exceeded bool) {
	seenTables := map[*lua.LTable]bool{}
	seenFuncs := map[*lua.LFunction]bool{}
	seenUpvals := map[*lua.Upvalue]bool{}
	var stack []lua.LValue
	push := func(v lua.LValue) {
		switch x := v.(type) {
		case lua.LString:
			total += len(x)
		case *lua.LTable:
			if !seenTables[x] {
				seenTables[x] = true
				total += stateTableCost
				stack = append(stack, x)
			}
		case *lua.LFunction:
			if !x.IsG && !seenFuncs[x] {
				seenFuncs[x] = true
				total += stateEntryCost
				stack = append(stack, x)
			}
		}
	}
	push(L.G.Global)
	for len(stack) > 0 && total <= limit {
		v := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch x := v.(type) {
		case *lua.LTable:
			push(x.Metatable)
			for k, val := x.Next(lua.LNil); k != lua.LNil; k, val = x.Next(k) {
				total += stateEntryCost
				push(k)
				push(val)
				if total > limit {
					break
				}
			}
		case *lua.LFunction:
			for _, uv := range x.Upvalues {
				if uv == nil || seenUpvals[uv] {
					continue
				}
				seenUpvals[uv] = true
				total += stateEntryCost
				push(uv.Value())
			}
		}
	}
	return total, total > limit
}

// checkState fails if the script retains more than Options.MaxStateBytes.
func (s *Script) checkState() error {
	if n, exceeded := stateSize(s.L, s.opts.MaxStateBytes); exceeded {
		return fmt.Errorf("%w (more than %d KB of data kept in script variables; found at least %d KB)",
			ErrStateTooLarge, s.opts.MaxStateBytes>>10, n>>10)
	}
	return nil
}

func eventTable(L *lua.LState, ev Event) *lua.LTable {
	t := L.NewTable()
	t.RawSetString("kind", lua.LString(ev.Kind))
	t.RawSetString("actor", lua.LString(ev.Actor))
	t.RawSetString("text", lua.LString(ev.Text))
	t.RawSetString("verb", lua.LString(ev.Verb))
	t.RawSetString("now", lua.LNumber(ev.Now))
	args := L.NewTable()
	for _, a := range ev.Args {
		args.Append(lua.LString(a))
	}
	t.RawSetString("args", args)
	return t
}

// Dispatch runs the handler for ev, if the script defines one. A missing handler
// is a no-op (nil). Handler errors, timeouts and panics are returned, never
// propagated.
func (s *Script) Dispatch(ev Event) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("script panic: %v", r)
		}
	}()
	if s.closed {
		return errors.New("script is closed")
	}

	var handler lua.LValue
	switch ev.Kind {
	case "verb":
		verbs, ok := s.L.GetGlobal("verbs").(*lua.LTable)
		if !ok {
			return nil
		}
		handler = verbs.RawGetString(ev.Verb)
	case "enter", "leave", "say", "examine", "tick":
		handler = s.L.GetGlobal("on_" + ev.Kind)
	default:
		return nil
	}
	if _, ok := handler.(*lua.LFunction); !ok {
		return nil
	}
	err = s.protectedCall(handler, eventTable(s.L, ev))
	if stateErr := s.checkState(); stateErr != nil {
		if err == nil {
			return stateErr
		}
		return fmt.Errorf("%w; %w", err, stateErr)
	}
	return err
}

// TickSeconds reports the script's declared tick interval (the `tick` global),
// or 0 if it does not tick.
func (s *Script) TickSeconds() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.L.GetGlobal("tick").(lua.LNumber)
	if !ok || n < 1 || n > 1<<30 {
		return 0
	}
	return int(n)
}

// Verbs returns the sorted names in the script's `verbs` table. Only entries
// whose value is a function are advertised, matching what Dispatch can run.
func (s *Script) Verbs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	verbs, ok := s.L.GetGlobal("verbs").(*lua.LTable)
	if !ok {
		return nil
	}
	var names []string
	verbs.ForEach(func(k, v lua.LValue) {
		name, isString := k.(lua.LString)
		if _, isFunc := v.(*lua.LFunction); isString && isFunc {
			names = append(names, string(name))
		}
	})
	sort.Strings(names)
	return names
}

// Close releases the Lua state. It is safe to call more than once.
func (s *Script) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	s.L.Close()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
