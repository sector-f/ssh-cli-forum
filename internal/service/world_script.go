package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/clock"
	"github.com/sector-f/ssh-cli-forum/internal/script"
)

// WorldScriptConfig tunes the script runtime. Zero fields take the defaults
// documented on each; tests shrink the durations.
type WorldScriptConfig struct {
	Timeout  time.Duration // per-handler wall-clock budget (100ms)
	MaxEmits int           // say/emote/tell calls per handler (5)
	// OutputInterval and OutputBurst throttle each object's output (say, emote and
	// tell all take one token) with a token bucket: it holds OutputBurst tokens
	// (5, starting full) and earns one per OutputInterval (5s). Lines that find no
	// whole token are dropped, never queued.
	OutputInterval time.Duration
	OutputBurst    int
	// ReplyInterval and ReplyBurst throttle output produced in direct response to
	// a member acting on the item: any say, emote or tell emitted while a verb
	// (use) or examine event is being handled. It is a second, independent token
	// bucket per object, kept beside the first so automatic chatter cannot starve
	// replies and replies cannot starve it: ReplyBurst tokens (5, starting full)
	// and one more per ReplyInterval (1s). Lines that find no token are dropped,
	// never queued. The per-handler cap (MaxEmits) and the owner CPU budget still
	// apply.
	ReplyInterval             time.Duration
	ReplyBurst                int
	MaxStateKeys              int           // distinct memory keys per object (64)
	TickCheck                 time.Duration // how often due ticks are looked for (1s)
	TickUnit                  time.Duration // the unit of a script's `tick = N` (1s)
	MinTick                   time.Duration // floor on any script's tick interval (10s)
	LogLines                  int           // author log lines kept per object (50)
	MaxScriptedItemsPerRoom   int           // enabled scripted items per room (10)
	MaxScriptedItemsPerMember int           // enabled scripted items per creating member, world-wide (20)
	// MaxConsecutiveTimeouts is how many handler timeouts in a row disable a
	// script automatically (5). Only expensive failures count: a timeout holds the
	// shared run loop for its whole budget, while a plain Lua error aborts in
	// microseconds and, since chat text and verb arguments come from other
	// members, must not let anyone switch a script off. A successful handler
	// resets the count; a plain error neither advances nor resets it. Memory
	// violations disable a script immediately and do not use this count.
	MaxConsecutiveTimeouts int
	// OwnerCPUPerSecond and OwnerCPUBurst are each member's script CPU budget. An
	// object's owner (an item's creator, a room's owner) earns OwnerCPUPerSecond
	// (50ms) of handler time per second, up to OwnerCPUBurst (500ms, starting
	// full), and every handler run by any of their objects is charged against it.
	// While it is at or below zero their objects' events are dropped.
	OwnerCPUPerSecond time.Duration
	OwnerCPUBurst     time.Duration
	MaxAllocBytes     uint64 // bytes one handler may allocate (script default, 64 MB)
	MaxStateBytes     int    // bytes of data a script may retain (script default, 4 MB)

	// Clock is the runtime's time source: its tick timer, budget and throttle
	// refills, and the timestamps of what it publishes (real time by default).
	// Tests inject a clock.Fake. It does not affect the script engine's own
	// handler timeout and allocation watchdog, which police real CPU time.
	Clock clock.Clock
}

func (c WorldScriptConfig) withDefaults() WorldScriptConfig {
	if c.Timeout <= 0 {
		c.Timeout = 100 * time.Millisecond
	}
	if c.MaxEmits <= 0 {
		c.MaxEmits = 5
	}
	if c.OutputInterval <= 0 {
		c.OutputInterval = 5 * time.Second
	}
	if c.OutputBurst <= 0 {
		c.OutputBurst = 5
	}
	if c.ReplyInterval <= 0 {
		c.ReplyInterval = time.Second
	}
	if c.ReplyBurst <= 0 {
		c.ReplyBurst = 5
	}
	if c.MaxStateKeys <= 0 {
		c.MaxStateKeys = 64
	}
	if c.TickCheck <= 0 {
		c.TickCheck = time.Second
	}
	if c.TickUnit <= 0 {
		c.TickUnit = time.Second
	}
	if c.MinTick <= 0 {
		c.MinTick = 10 * time.Second
	}
	if c.LogLines <= 0 {
		c.LogLines = 50
	}
	if c.MaxScriptedItemsPerRoom <= 0 {
		c.MaxScriptedItemsPerRoom = 10
	}
	if c.MaxScriptedItemsPerMember <= 0 {
		c.MaxScriptedItemsPerMember = 20
	}
	if c.MaxConsecutiveTimeouts <= 0 {
		c.MaxConsecutiveTimeouts = 5
	}
	if c.OwnerCPUPerSecond <= 0 {
		c.OwnerCPUPerSecond = 50 * time.Millisecond
	}
	if c.OwnerCPUBurst <= 0 {
		c.OwnerCPUBurst = 500 * time.Millisecond
	}
	if c.Clock == nil {
		c.Clock = clock.Real{}
	}
	return c
}

// ErrScriptRuntimeStopped is returned by runtime calls after Stop.
var ErrScriptRuntimeStopped = errors.New("script runtime is not running")

// ErrScriptBusy is returned when an item's owner has used up their script CPU
// budget, so the request was not run.
var ErrScriptBusy = errors.New("that item is busy right now; try again in a moment")

const (
	// maxConcurrentCompiles bounds the compiles that run in members' goroutines
	// (see compileLimited), so spamming saves cannot eat the machine.
	maxConcurrentCompiles = 2

	scriptInboxSize   = 1024
	maxVerbLength     = 40
	maxVerbArgs       = 16
	maxVerbArgLength  = 500
	scriptLogLineSize = 500
)

// scriptEngine is what the runtime needs from a compiled script. *script.Script
// is the production implementation; tests substitute a fake with scripted
// behaviour so that costs, failures and output can be produced exactly, without
// running Lua.
type scriptEngine interface {
	Dispatch(script.Event) error
	Verbs() []string
	TickSeconds() int
	Close()
}

var _ scriptEngine = (*script.Script)(nil)

// scriptFactory compiles source into an engine. It is the runtime's only way to
// create one.
type scriptFactory func(src string, opts script.Options, store script.Store, emit script.Emitter) (scriptEngine, error)

// newLuaScript is the production scriptFactory. It returns an explicit nil
// engine on error, never a typed nil pointer inside the interface.
func newLuaScript(src string, opts script.Options, store script.Store, emit script.Emitter) (scriptEngine, error) {
	s, err := script.New(src, opts, store, emit)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// compile builds an engine through the runtime's factory (a runtime built as a
// bare struct has none and uses the Lua engine).
func (rt *WorldScriptRuntime) compile(src string, opts script.Options, store script.Store, emit script.Emitter) (scriptEngine, error) {
	factory := rt.newScript
	if factory == nil {
		factory = newLuaScript
	}
	return factory(src, opts, store, emit)
}

// compileLimited is compile for a throwaway sandbox built in the caller's own
// goroutine, not on the run loop: save-time source checks and verb lookups. It
// touches nothing the loop owns (the engine factory is stateless, and the store
// and emitter it is given are the inert nopStore/readOnlyStore/discardEmitter).
// At most maxConcurrentCompiles run at once; waiting for a slot respects ctx.
func (rt *WorldScriptRuntime) compileLimited(ctx context.Context, src string, opts script.Options, store script.Store, emit script.Emitter) (scriptEngine, error) {
	if rt.compileSlots != nil {
		select {
		case rt.compileSlots <- struct{}{}:
			defer func() { <-rt.compileSlots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-rt.done:
			return nil, ErrScriptRuntimeStopped
		}
	}
	return rt.compile(src, opts, store, emit)
}

type objectKey struct {
	kind string // WorldOwnerRoom or WorldOwnerItem
	id   int
}

// scriptObject is one running script bound to a room or item.
type scriptObject struct {
	key      objectKey
	name     string
	slug     string // the item's slug (what a command names); empty for a room script
	roomName string
	ownerID  int // whose CPU budget pays for this object: an item's creator, a room's owner
	// noticeTo is who is told if the script is switched off: its last editor, else
	// its owner (an item's creator, a room's owner), else the room's owner.
	noticeTo int
	source   string // the source this object was loaded from; trip disables only this version
	script   scriptEngine
	emitter  *objectEmitter // the script's output sink; dispatch marks replies on it
	log      *scriptLog
	nextTick time.Time

	// Circuit breaker, touched only by the run loop. A tripped object has its
	// script closed and is skipped everywhere until the room's slice is rebuilt
	// (prune) or the room is reloaded.
	timeouts int
	tripped  bool

	// starved is set once the log has said that events are being dropped for lack
	// of owner budget, and cleared by the next event that is allowed to run.
	starved bool
}

// WorldScriptRuntime owns every Lua state. A single goroutine (run) touches
// them all: hub events, ticks and verb requests are funneled to it through the
// inbox, so scripts never run concurrently and need no locking of their own.
type WorldScriptRuntime struct {
	store WorldStore
	hub   *WorldHub
	cfg   WorldScriptConfig

	newScript scriptFactory // nil means the Lua engine; see compile

	inbox chan func()
	done  chan struct{} // closed when the run loop has exited
	stop  context.CancelFunc
	ctx   context.Context

	startOnce sync.Once

	// compileSlots bounds how many throwaway compiles (save-time checks and verb
	// lookups for legacy scripts) run at once, off the run loop, in members'
	// goroutines. Nil (a bare-struct runtime) means unbounded.
	compileSlots chan struct{}

	// owned by the run loop goroutine:
	rooms map[int][]*scriptObject
	// limits holds each object's output throttle. It is keyed by object, not held
	// by the per-activation emitter, so emptying and refilling a room or
	// re-saving a script does not refill the bucket. Emitters only run inside
	// script handlers, which only run on the run loop goroutine.
	limits map[objectKey]*outputState
	// owners holds each script owner's CPU budget, by user ID. Entries appear when
	// the owner's first object loads and are removed by sweepOwners once the
	// bucket is full again and the owner has nothing loaded, so the map is bounded
	// by the owners of loaded objects plus those still repaying a debt. A bucket
	// that is not yet full is never discarded: deactivating a room must not wipe an
	// overspent budget.
	owners map[int]*tokenBucket

	// The control record (see pollControl), owned by the run loop except for off.
	scriptsOff   bool  // scripting is switched off server-wide: loadRoom loads nothing
	controlKnown bool  // a poll has succeeded, so lastEpoch is meaningful
	lastEpoch    int64 // the control epoch last acted on
	// off mirrors scriptsOff for goroutines that are not the run loop, so that
	// session methods can refuse without touching the database or the loop.
	off atomic.Bool

	logMu sync.Mutex
	logs  map[objectKey]*scriptLog
}

// NewWorldScriptRuntime creates a runtime and registers it as hub's observer.
// Call Start to begin processing.
func NewWorldScriptRuntime(store WorldStore, hub *WorldHub, cfg WorldScriptConfig) *WorldScriptRuntime {
	rt := &WorldScriptRuntime{
		store:     store,
		hub:       hub,
		cfg:       cfg.withDefaults(),
		newScript: newLuaScript,
		inbox:     make(chan func(), scriptInboxSize),
		done:      make(chan struct{}),
		rooms:     make(map[int][]*scriptObject),
		limits:    make(map[objectKey]*outputState),
		owners:    make(map[int]*tokenBucket),
		logs:      make(map[objectKey]*scriptLog),

		compileSlots: make(chan struct{}, maxConcurrentCompiles),
	}
	rt.ctx, rt.stop = context.WithCancel(context.Background())
	hub.SetObserver(rt)
	return rt
}

// Start launches the run loop, which also ends when ctx is cancelled. It is
// safe to call more than once.
func (rt *WorldScriptRuntime) Start(ctx context.Context) {
	rt.startOnce.Do(func() {
		// The ticker is created here, not in the goroutine, so that a test driving
		// a fake clock can Advance as soon as Start returns without racing it.
		ticker := rt.clk().NewTicker(rt.cfg.TickCheck)
		go rt.run(ticker)
		go func() {
			select {
			case <-ctx.Done():
				rt.stop()
			case <-rt.done:
			}
		}()
	})
}

// Stop halts the run loop, closes every script and waits for it to finish.
func (rt *WorldScriptRuntime) Stop() {
	rt.startOnce.Do(func() { close(rt.done) }) // never started: nothing to wait for
	rt.stop()
	<-rt.done
}

func (rt *WorldScriptRuntime) run(ticker clock.Ticker) {
	defer close(rt.done)
	defer ticker.Stop()
	defer func() {
		for roomID := range rt.rooms {
			rt.deactivate(roomID)
		}
	}()
	rt.pollControl() // so a server that starts with scripting off never loads a script
	for {
		select {
		case <-rt.ctx.Done():
			return
		case f := <-rt.inbox:
			f()
		case now := <-ticker.C():
			rt.tick(now)
		}
	}
}

// clk is the runtime's clock. A runtime built as a bare struct (some white-box
// tests do) has none and uses real time.
func (rt *WorldScriptRuntime) clk() clock.Clock {
	if rt.cfg.Clock == nil {
		return clock.Real{}
	}
	return rt.cfg.Clock
}

// now reads the runtime's clock. Every time read in the runtime goes through it.
func (rt *WorldScriptRuntime) now() time.Time { return rt.clk().Now() }

// --- WorldObserver: all methods only enqueue work -------------------------

// enqueue queues f for the run loop. Lifecycle changes must not be lost, so they
// wait for space; ordinary events are dropped when the loop is badly behind.
func (rt *WorldScriptRuntime) enqueue(f func(), lossless bool) {
	if lossless {
		select {
		case rt.inbox <- f:
		case <-rt.done:
		case <-rt.ctx.Done():
		}
		return
	}
	select {
	case rt.inbox <- f:
	default:
	}
}

func (rt *WorldScriptRuntime) RoomActivated(roomID int) {
	rt.enqueue(func() { rt.activate(roomID) }, true)
}

func (rt *WorldScriptRuntime) RoomIdled(roomID int) {
	rt.enqueue(func() {
		// An activation can race with this idle notice; only tear down a room
		// that is still empty.
		if len(rt.hub.Occupants(roomID)) == 0 {
			rt.deactivate(roomID)
		}
	}, true)
}

func (rt *WorldScriptRuntime) Observe(msg WorldMessage) {
	if msg.fromScript {
		return
	}
	switch msg.Kind {
	case WorldEventEnter, WorldEventLeave, WorldEventSay:
		rt.enqueue(func() { rt.handleEvent(msg) }, false)
	}
}

// call runs f on the run loop and returns its result.
func (rt *WorldScriptRuntime) call(ctx context.Context, f func() error) error {
	reply := make(chan error, 1)
	select {
	case rt.inbox <- func() { reply <- f() }:
	case <-rt.done:
		return ErrScriptRuntimeStopped
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-reply:
		return err
	case <-rt.done:
		return ErrScriptRuntimeStopped
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Sync blocks until the run loop has handled everything queued before the call.
// It is a no-op closure sent through call: the inbox is FIFO with one consumer,
// so when it returns, every earlier closure has run to completion.
func (rt *WorldScriptRuntime) Sync(ctx context.Context) error {
	return rt.call(ctx, func() error { return nil })
}

// --- run-loop internals -----------------------------------------------------

func (rt *WorldScriptRuntime) activate(roomID int) {
	if _, ok := rt.rooms[roomID]; ok {
		return
	}
	rt.rooms[roomID] = rt.loadRoom(roomID)
}

func (rt *WorldScriptRuntime) deactivate(roomID int) {
	for _, obj := range rt.rooms[roomID] {
		obj.script.Close()
	}
	delete(rt.rooms, roomID)
}

// reload rebuilds an already-active room, picking up changed scripts.
func (rt *WorldScriptRuntime) reload(roomID int) {
	if _, ok := rt.rooms[roomID]; !ok {
		return
	}
	rt.deactivate(roomID)
	rt.rooms[roomID] = rt.loadRoom(roomID)
}

// Reload asks the runtime to rebuild roomID's scripts if the room is active.
func (rt *WorldScriptRuntime) Reload(roomID int) {
	rt.enqueue(func() { rt.reload(roomID) }, true)
}

// scriptPolicyBlocks says why a room's script policy keeps a script whose last
// editor is authorID from running (and from being enabled), or "" if it does not.
// Under "owner" only scripts last edited by the room's owner run, so a script with
// no known editor does not.
func scriptPolicyBlocks(policy string, ownerID, authorID int) string {
	switch policy {
	case ScriptPolicyOff:
		return "scripts are switched off in this room"
	case ScriptPolicyOwner:
		if authorID != ownerID {
			return "this room only runs scripts written by its owner"
		}
	}
	return ""
}

func (rt *WorldScriptRuntime) loadRoom(roomID int) []*scriptObject {
	var objects []*scriptObject
	if rt.scriptsOff {
		return nil // scripting is switched off: rooms are active but nothing runs
	}
	room, err := rt.store.GetWorldRoomByID(rt.ctx, roomID)
	if err != nil {
		return nil
	}
	// The room's policy decides what may run. A script it keeps out is not loaded
	// (nor is anything written to the database: switching the policy back brings
	// it back), but its author's log says why it is quiet.
	allowed := func(key objectKey, authorID int) bool {
		if why := scriptPolicyBlocks(room.ScriptPolicy, room.OwnerID, authorID); why != "" {
			rt.logFor(key).add("not running: " + why)
			return false
		}
		return true
	}
	if room.ScriptEnabled && room.Script != "" && allowed(objectKey{WorldOwnerRoom, room.ID}, room.ScriptAuthorID) {
		if obj := rt.loadObject(roomID, room, scriptSpec{key: objectKey{WorldOwnerRoom, room.ID}, name: room.Name, source: room.Script,
			ownerID: room.OwnerID, authorID: room.ScriptAuthorID}); obj != nil {
			objects = append(objects, obj)
		}
	}
	items, err := rt.store.ListWorldItems(rt.ctx, roomID)
	if err != nil {
		return objects
	}
	for _, item := range items {
		if !item.ScriptEnabled || item.Script == "" || !allowed(objectKey{WorldOwnerItem, item.ID}, item.ScriptAuthorID) {
			continue
		}
		if obj := rt.loadObject(roomID, room, scriptSpec{key: objectKey{WorldOwnerItem, item.ID}, slug: item.Slug, name: item.Name, source: item.Script,
			ownerID: item.CreatorID, authorID: item.ScriptAuthorID}); obj != nil {
			objects = append(objects, obj)
			if !item.VerbsKnown {
				rt.backfillVerbs(item, obj.script.Verbs())
			}
		}
	}
	return objects
}

// scriptSpec is what loadObject needs to know about the object it loads.
type scriptSpec struct {
	key      objectKey
	slug     string
	name     string
	source   string
	ownerID  int // whose CPU budget pays: an item's creator, a room's owner
	authorID int // the script's last editor, 0 if unknown
}

func (rt *WorldScriptRuntime) loadObject(roomID int, room WorldRoom, spec scriptSpec) *scriptObject {
	key, ownerID, name, source := spec.key, spec.ownerID, spec.name, spec.source
	log := rt.logFor(key)
	limit := rt.limits[key]
	if limit == nil {
		now := rt.now()
		limit = &outputState{
			bucket: newOutputBucket(rt.cfg.OutputInterval, rt.cfg.OutputBurst, now),
			reply:  newOutputBucket(rt.cfg.ReplyInterval, rt.cfg.ReplyBurst, now),
		}
		rt.limits[key] = limit
	}
	emitter := &objectEmitter{rt: rt, roomID: roomID, name: name, log: log, out: limit}
	if key.kind == WorldOwnerItem {
		emitter.itemID = key.id // room scripts cannot be ignored: their lines carry no source item
	}
	// Loading runs the script's top level, which can be expensive, so it is
	// charged to the owner like a handler: an expensive load starves the owner's
	// later events instead of being free.
	start := rt.now()
	s, err := rt.compile(source, script.Options{
		Name: name, Room: room.Name, Timeout: rt.cfg.Timeout, MaxEmits: rt.cfg.MaxEmits,
		MaxAllocBytes: rt.cfg.MaxAllocBytes, MaxStateBytes: rt.cfg.MaxStateBytes,
	}, &objectStore{rt: rt, key: key}, emitter)
	rt.charge(ownerID, start)
	if err != nil {
		log.add("script failed to load: " + err.Error())
		return nil
	}
	noticeTo := spec.authorID
	if noticeTo == 0 {
		noticeTo = ownerID
	}
	if noticeTo == 0 {
		noticeTo = room.OwnerID
	}
	obj := &scriptObject{key: key, name: name, slug: spec.slug, roomName: room.Name, ownerID: ownerID, noticeTo: noticeTo,
		source: source, script: s, emitter: emitter, log: log}
	obj.schedule(rt, rt.now())
	return obj
}

// backfillVerbs records the verbs of a script saved before they were stored. The
// write is conditional on the stored source still being item's (and its verbs
// still being unknown), so a re-save that happened meanwhile is never clobbered.
// A failure is only a missed optimisation: the next load tries again.
func (rt *WorldScriptRuntime) backfillVerbs(item WorldItem, verbs []string) {
	_ = rt.store.SetWorldItemVerbsIfSource(rt.ctx, item.ID, item.Script, verbs)
}

// schedule sets the object's next tick from its current `tick` declaration.
func (o *scriptObject) schedule(rt *WorldScriptRuntime, now time.Time) {
	every := time.Duration(o.script.TickSeconds()) * rt.cfg.TickUnit
	if every <= 0 {
		o.nextTick = time.Time{}
		return
	}
	if every < rt.cfg.MinTick {
		every = rt.cfg.MinTick
	}
	o.nextTick = now.Add(every)
}

// budget returns owner's CPU bucket, creating it full on first use.
func (rt *WorldScriptRuntime) budget(owner int, now time.Time) *tokenBucket {
	b := rt.owners[owner]
	if b == nil {
		b = newBudgetBucket(rt.cfg.OwnerCPUPerSecond, rt.cfg.OwnerCPUBurst, now)
		rt.owners[owner] = b
	}
	return b
}

// charge subtracts the wall-clock time since start from owner's budget.
//
// Wall-clock time, not CPU time, is the right measure here: the run loop is a
// single goroutine, so everything a handler waits on (including the database
// round trips behind self:get/self:set) delays every other room just as much as
// computing does. The bucket may go negative; a handler can overspend by up to
// its timeout.
func (rt *WorldScriptRuntime) charge(owner int, start time.Time) {
	now := rt.now()
	rt.budget(owner, start).spend(now, now.Sub(start))
}

// sweepOwners forgets the budgets of owners that have nothing loaded and whose
// bucket has recovered completely. Forgetting such a bucket loses nothing: a
// new one starts full, which is what this one would be.
func (rt *WorldScriptRuntime) sweepOwners(now time.Time) {
	var idle []int
	for owner, b := range rt.owners {
		if b.full(now) {
			idle = append(idle, owner)
		}
	}
	if len(idle) == 0 {
		return
	}
	for _, objects := range rt.rooms {
		for _, obj := range objects {
			for i, owner := range idle {
				if owner == obj.ownerID && !obj.tripped {
					idle = append(idle[:i], idle[i+1:]...)
					break
				}
			}
		}
	}
	for _, owner := range idle {
		delete(rt.owners, owner)
	}
}

func (rt *WorldScriptRuntime) dispatch(obj *scriptObject, ev script.Event) error {
	if obj.tripped {
		return nil
	}
	start := rt.now()
	if !rt.budget(obj.ownerID, start).positive(start) {
		// Out of budget: the event is dropped, not queued, and the handler never
		// runs, so this is not a failure for the circuit breaker.
		if !obj.starved {
			obj.starved = true
			obj.log.add("owner CPU budget exhausted; events dropped until it refills")
		}
		return ErrScriptBusy
	}
	obj.starved = false
	if ev.Now == 0 {
		ev.Now = start.Unix()
	}
	err := rt.invoke(obj, ev)
	rt.charge(obj.ownerID, start)
	if err == nil {
		obj.timeouts = 0
		return nil
	}
	obj.log.add(fmt.Sprintf("%s handler failed: %v", ev.Kind, err))
	// errors.Is, not ==: Dispatch can join a handler error with a state error,
	// and a handler that timed out AND retained too much must still trip via the
	// immediate memory path.
	switch {
	case errors.Is(err, script.ErrMemoryBudget), errors.Is(err, script.ErrStateTooLarge):
		rt.trip(obj, "disabled automatically: exceeded memory limits ("+err.Error()+")")
	case errors.Is(err, script.ErrTimeout):
		if obj.timeouts++; obj.timeouts >= rt.cfg.MaxConsecutiveTimeouts {
			rt.trip(obj, fmt.Sprintf("disabled automatically after %d consecutive timeouts: %v", obj.timeouts, err))
		}
	}
	// Any other error is the script's own bug or bad input from a caller: it is
	// logged above and otherwise ignored, so it neither trips nor resets the count.
	return err
}

// invoke hands ev to the object's engine. A verb or examine event is a member acting
// on this very item, so whatever the handler says is a reply and draws on the
// reply bucket; the mark is cleared when the handler returns, however it ends.
func (rt *WorldScriptRuntime) invoke(obj *scriptObject, ev script.Event) error {
	if obj.emitter != nil && (ev.Kind == "verb" || ev.Kind == "examine") {
		obj.emitter.reply = true
		defer func() { obj.emitter.reply = false }()
	}
	return obj.script.Dispatch(ev)
}

// trip disables a failing object for good: it is closed, never dispatched to
// again, and its enabled flag is cleared in the database so a restart or room
// reactivation does not bring it back. The reason is stored with it so the author
// can see why. The source is left alone, and the flag is only cleared if the stored source is still the one that failed: an author may
// have just saved a new version that the runtime has not reloaded yet. Callers
// may be ranging over the room's slice, so the object is only marked here and
// prune removes it afterwards.
func (rt *WorldScriptRuntime) trip(obj *scriptObject, reason string) {
	obj.tripped = true
	obj.script.Close()
	var changed bool
	var err error
	if obj.key.kind == WorldOwnerRoom {
		changed, err = rt.store.DisableWorldRoomScript(rt.ctx, obj.key.id, obj.source, reason)
	} else {
		changed, err = rt.store.DisableWorldItemScript(rt.ctx, obj.key.id, obj.source, reason)
	}
	failure := reason
	if err != nil {
		failure += " (could not record this: " + err.Error() + ")"
	}
	obj.log.add(failure + ". Fix the script and save it again to turn it back on.")
	if changed {
		rt.notifyAuthor(obj, reason)
	}
}

// notifyAuthor tells the member responsible for obj that the runtime switched it
// off. The notice is stored so it survives them being offline, and shown at once
// (and marked read) if they are connected anywhere; otherwise it waits for their
// next session. It is skipped when nothing was switched off (a newer version had
// already been saved).
func (rt *WorldScriptRuntime) notifyAuthor(obj *scriptObject, reason string) {
	if obj.noticeTo == 0 {
		return
	}
	var text string
	if obj.key.kind == WorldOwnerRoom {
		text = fmt.Sprintf("Your script on the room %s was switched off: %s. Fix it and save it again, or 'script enable' in that room.", obj.roomName, reason)
	} else {
		text = fmt.Sprintf("Your script on \"%s\" in %s was switched off: %s. Fix it and save it again, or 'script enable %s'.", obj.name, obj.roomName, reason, obj.slug)
	}
	id, err := rt.store.AddWorldScriptNotice(rt.ctx, obj.noticeTo, text)
	if err != nil {
		obj.log.add("could not store a notice for the author: " + err.Error())
		return
	}
	if rt.hub.NotifyUser(obj.noticeTo, text) {
		_ = rt.store.MarkWorldScriptNoticeRead(rt.ctx, id)
	}
}

// prune drops tripped objects from roomID's list. Call it only when not ranging
// over that list. It runs once per room per tick and once per event, nearly
// always with nothing to remove, so it scans first and builds a replacement
// slice (never compacting in place) only when something is tripped.
func (rt *WorldScriptRuntime) prune(roomID int) {
	objects := rt.rooms[roomID]
	first := -1
	for i, obj := range objects {
		if obj.tripped {
			first = i
			break
		}
	}
	if first < 0 {
		return
	}
	live := make([]*scriptObject, first, len(objects)-1)
	copy(live, objects[:first])
	for _, obj := range objects[first+1:] {
		if !obj.tripped {
			live = append(live, obj)
		}
	}
	rt.rooms[roomID] = live
}

func (rt *WorldScriptRuntime) handleEvent(msg WorldMessage) {
	objects := rt.rooms[msg.RoomID]
	if len(objects) == 0 {
		return
	}
	ev := script.Event{Actor: msg.Username, Now: msg.Timestamp.Unix()}
	switch msg.Kind {
	case WorldEventEnter:
		ev.Kind = "enter"
	case WorldEventLeave:
		ev.Kind = "leave"
	case WorldEventSay:
		ev.Kind, ev.Text = "say", msg.Body
	default:
		return
	}
	for _, obj := range objects {
		rt.dispatch(obj, ev)
	}
	rt.prune(msg.RoomID)
}

func (rt *WorldScriptRuntime) tick(now time.Time) {
	rt.pollControl()
	for roomID, objects := range rt.rooms {
		for _, obj := range objects {
			if obj.tripped || obj.nextTick.IsZero() || now.Before(obj.nextTick) {
				continue
			}
			rt.dispatch(obj, script.Event{Kind: "tick", Now: now.Unix()})
			if !obj.tripped {
				obj.schedule(rt, now)
			}
		}
		rt.prune(roomID) // reassigning an existing key while ranging is safe
	}
	rt.sweepOwners(rt.now()) // not the ticker's reading: it can predate the buckets' own
}

func (rt *WorldScriptRuntime) findObject(roomID int, key objectKey) *scriptObject {
	for _, obj := range rt.rooms[roomID] {
		if obj.key == key && !obj.tripped {
			return obj
		}
	}
	return nil
}

// --- the control record ---------------------------------------------------------

// pollControl reads the server-wide control record and acts on any change. It is
// one cheap query, made at the start of every tick (and by Refresh), on the run
// loop; it is how changes made outside this process (forumctl, another server
// process on the same database) take effect live. A failed read changes nothing.
func (rt *WorldScriptRuntime) pollControl() {
	if rt.store == nil {
		return
	}
	enabled, epoch, err := rt.store.GetWorldScriptControl(rt.ctx)
	if err != nil {
		return
	}
	rt.applyControl(enabled, epoch)
}

// applyControl acts on a control record:
//   - turned off: every room is deactivated (scripts closed, nothing ticks or
//     hears events) and loadRoom loads nothing until it is turned on;
//   - turned on: every room that has occupants is loaded again from the database;
//   - epoch changed while on: every loaded room is reloaded, which is how a
//     disabled script, a ban or a policy change made elsewhere takes effect.
//
// The first successful poll only records the epoch: whatever is loaded was
// loaded after (or independently of) it.
func (rt *WorldScriptRuntime) applyControl(enabled bool, epoch int64) {
	epochChanged := rt.controlKnown && epoch != rt.lastEpoch
	rt.controlKnown, rt.lastEpoch = true, epoch
	switch {
	case !enabled:
		if rt.scriptsOff {
			return
		}
		rt.scriptsOff = true
		rt.off.Store(true)
		for _, roomID := range rt.loadedRoomIDs() {
			rt.deactivate(roomID)
			rt.rooms[roomID] = nil // still active, but empty while scripting is off
		}
	case rt.scriptsOff:
		rt.scriptsOff = false
		rt.off.Store(false)
		for _, roomID := range rt.hub.activeRoomIDs() {
			rt.reactivate(roomID)
		}
	case epochChanged:
		for _, roomID := range rt.loadedRoomIDs() {
			rt.reactivate(roomID)
		}
	}
}

// loadedRoomIDs snapshots the active rooms, so that they can be changed while
// walking them.
func (rt *WorldScriptRuntime) loadedRoomIDs() []int {
	ids := make([]int, 0, len(rt.rooms))
	for id := range rt.rooms {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

// reactivate rebuilds roomID's scripts from the database, whether or not the
// room had any loaded.
func (rt *WorldScriptRuntime) reactivate(roomID int) {
	rt.deactivate(roomID)
	rt.rooms[roomID] = rt.loadRoom(roomID)
}

// Refresh asks the runtime to look at the control record now instead of at its
// next tick, so an administrator's in-app action applies at once. It only queues
// (and is dropped if the inbox is full: the next tick would find it anyway).
func (rt *WorldScriptRuntime) Refresh() {
	rt.enqueue(rt.pollControl, false)
}

// scriptingOff reports whether scripting is switched off server-wide, as of the
// last poll. It is safe from any goroutine and costs no database call.
func (rt *WorldScriptRuntime) scriptingOff() bool { return rt.off.Load() }

// --- verbs --------------------------------------------------------------------

// ItemVerbs finds the verbs of a script whose verbs were never stored (saved
// before they were recorded) by compiling it in a throwaway, side-effect-free
// sandbox, in the caller's goroutine: it never waits for the run loop. It then
// stores what it found, conditionally on the stored source still being item's, so
// the question is asked once. An item without a usable script has no verbs, and
// neither does one that no longer compiles.
func (rt *WorldScriptRuntime) ItemVerbs(ctx context.Context, item WorldItem) ([]string, error) {
	if !item.ScriptEnabled || strings.TrimSpace(item.Script) == "" {
		return nil, nil
	}
	s, err := rt.compileLimited(ctx, item.Script, script.Options{Name: item.Name, Timeout: rt.cfg.Timeout},
		readOnlyStore{rt: rt, key: objectKey{WorldOwnerItem, item.ID}}, discardEmitter{})
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, ErrScriptRuntimeStopped) {
			return nil, err
		}
		// It does not compile: it has no verbs, and [] is recorded below.
	}
	var verbs []string
	if s != nil {
		verbs = s.Verbs()
		s.Close()
	}
	if !item.VerbsKnown {
		rt.backfillVerbs(item, verbs)
	}
	return verbs, nil
}

// UseItem queues verb on the item's live script on behalf of actor and returns at
// once: it never waits for the run loop, and the caller learns nothing about how
// the handler went except through what the script says. The session has already
// checked everything that can be checked without the loop (the actor is present,
// the item is scripted, the verb is one it advertises). The loop re-checks against
// the live script and, for the problems only it can see, tells the invoker with a
// system line. It returns ErrScriptBusy immediately if the inbox is full.
func (rt *WorldScriptRuntime) UseItem(roomID int, item WorldItem, actor, verb string, args []string) error {
	f := func() { rt.runVerb(roomID, item, actor, verb, args) }
	select {
	case <-rt.done:
		return ErrScriptRuntimeStopped
	default:
	}
	select {
	case rt.inbox <- f:
		return nil
	default:
		return ErrScriptBusy
	}
}

// runVerb is UseItem's closure, on the run loop.
func (rt *WorldScriptRuntime) runVerb(roomID int, item WorldItem, actor, verb string, args []string) {
	obj := rt.findObject(roomID, objectKey{WorldOwnerItem, item.ID})
	if obj == nil {
		rt.tellSystem(roomID, actor, item.Name+" no longer responds to commands.")
		return
	}
	known := false
	for _, v := range obj.script.Verbs() {
		if v == verb {
			known = true
			break
		}
	}
	if !known {
		rt.tellSystem(roomID, actor, item.Name+" does not respond to "+strconv.Quote(verb)+".")
		return
	}
	err := rt.dispatch(obj, script.Event{Kind: "verb", Actor: actor, Verb: verb, Args: args})
	rt.prune(roomID)
	switch {
	case errors.Is(err, ErrScriptBusy):
		rt.tellSystem(roomID, actor, item.Name+" is busy right now; try again in a moment.")
	case err != nil:
		rt.tellSystem(roomID, actor, item.Name+" did not respond (its script failed).")
	}
}

// tellSystem sends the runtime's own line ("* ...") to username's sessions in the
// room. It is not script output: it has no source item (so ignoring the item does
// not hide it) and does not use the script's output buckets. It is marked
// fromScript so that scripts, which never hear scripts, do not hear it.
func (rt *WorldScriptRuntime) tellSystem(roomID int, username, text string) {
	rt.hub.Tell(roomID, username, WorldMessage{Kind: WorldEventEmote, RoomID: roomID,
		Body: "* " + text, Timestamp: rt.now(), fromScript: true})
}

// Forget drops the runtime's bookkeeping (author log, output throttle) for an
// object that no longer exists. It is queued behind any pending Reload.
func (rt *WorldScriptRuntime) Forget(kind string, id int) {
	key := objectKey{kind, id}
	rt.enqueue(func() {
		delete(rt.limits, key)
		rt.logMu.Lock()
		delete(rt.logs, key)
		rt.logMu.Unlock()
	}, true)
}

// Examine tells the item's running script, if any, that actor examined it. It
// only queues the event: the caller never waits for script execution, and the
// event is dropped if the run loop is badly behind.
func (rt *WorldScriptRuntime) Examine(roomID, itemID int, actor string) {
	rt.enqueue(func() {
		if obj := rt.findObject(roomID, objectKey{WorldOwnerItem, itemID}); obj != nil {
			rt.dispatch(obj, script.Event{Kind: "examine", Actor: actor})
			rt.prune(roomID)
		}
	}, false)
}

// CheckSource compiles source in a throwaway sandbox and reports any error, so
// authors see mistakes before a script is saved. It also returns the verbs the
// script declares, which are stored with it. It runs in the caller's goroutine
// (bounded by compileLimited), never on the run loop.
func (rt *WorldScriptRuntime) CheckSource(ctx context.Context, source string) ([]string, error) {
	s, err := rt.compileLimited(ctx, source, script.Options{Name: "check", Timeout: rt.cfg.Timeout}, nopStore{}, discardEmitter{})
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, ErrScriptRuntimeStopped) {
			return nil, err
		}
		return nil, &ScriptError{Err: err}
	}
	verbs := s.Verbs()
	s.Close()
	return verbs, nil
}

// ScriptError wraps a compile or load failure in an author's script.
type ScriptError struct{ Err error }

func (e *ScriptError) Error() string { return "script error: " + e.Err.Error() }
func (e *ScriptError) Unwrap() error { return e.Err }

// --- per-object plumbing --------------------------------------------------------

// objectStore backs self:get/self:set with world_object_state.
type objectStore struct {
	rt  *WorldScriptRuntime
	key objectKey
}

func (s *objectStore) Get(key string) (string, bool, error) {
	return s.rt.store.GetWorldObjectState(s.rt.ctx, s.key.kind, s.key.id, key)
}

func (s *objectStore) Set(key, value string) error {
	ctx := s.rt.ctx
	if _, exists, err := s.rt.store.GetWorldObjectState(ctx, s.key.kind, s.key.id, key); err != nil {
		return err
	} else if !exists {
		n, err := s.rt.store.CountWorldObjectState(ctx, s.key.kind, s.key.id)
		if err != nil {
			return err
		}
		if n >= s.rt.cfg.MaxStateKeys {
			return fmt.Errorf("memory is full (%d keys)", s.rt.cfg.MaxStateKeys)
		}
	}
	return s.rt.store.SetWorldObjectState(ctx, s.key.kind, s.key.id, key, value)
}

// readOnlyStore lets a throwaway script read memory without changing it.
type readOnlyStore struct {
	rt  *WorldScriptRuntime
	key objectKey
}

func (s readOnlyStore) Get(key string) (string, bool, error) {
	return s.rt.store.GetWorldObjectState(s.rt.ctx, s.key.kind, s.key.id, key)
}
func (s readOnlyStore) Set(string, string) error { return nil }

type nopStore struct{}

func (nopStore) Get(string) (string, bool, error) { return "", false, nil }
func (nopStore) Set(string, string) error         { return nil }

type discardEmitter struct{}

func (discardEmitter) Say(string)          {}
func (discardEmitter) Emote(string)        {}
func (discardEmitter) Tell(string, string) {}
func (discardEmitter) Occupants() []string { return nil }
func (discardEmitter) Log(string)          {}

// objectEmitter publishes a script's output into its room. Everything passes
// through sanitizeWorldLine and the object's output token bucket.
//
// Script output cannot impersonate a member. Every script-originated line is
// either "[name]: ..." (spoken lines, where the brackets cannot occur in a
// username) or begins with a fixed "* " marker (emotes and private lines). The
// object's name is member-chosen and may contain ':', so it must never be the
// first thing on a line.
type objectEmitter struct {
	rt     *WorldScriptRuntime
	roomID int
	name   string
	log    *scriptLog
	out    *outputState
	itemID int // the item that owns this script; 0 for a room script

	// reply is set by the runtime for the duration of a verb or examine handler:
	// output emitted then answers a member and uses the reply bucket. Only the
	// run loop touches it.
	reply bool
}

// outputState is an object's output throttle: two independent token buckets,
// one for ambient output (ticks and room events) and one for replies to a member
// acting on the item, each with whether the author has already been told that
// lines are being dropped.
type outputState struct {
	bucket       *tokenBucket
	limited      bool
	reply        *tokenBucket
	replyLimited bool
}

// allow takes one token from the bucket that applies to the handler running now.
// With none available the line is dropped on the spot: there is no queue, so
// throttled output cannot accumulate.
func (e *objectEmitter) allow() bool {
	o, cfg, now := e.out, e.rt.cfg, e.rt.now()
	if e.reply {
		if o.reply == nil { // state made without one (a bare-struct test fixture)
			o.reply = newOutputBucket(cfg.ReplyInterval, cfg.ReplyBurst, now)
		}
		if o.reply.take(now) {
			o.replyLimited = false
			return true
		}
		if !o.replyLimited {
			o.replyLimited = true
			e.log.add(fmt.Sprintf("reply output throttled: this object may answer once every %v (burst %d); extra lines are dropped",
				cfg.ReplyInterval, cfg.ReplyBurst))
		}
		return false
	}
	if o.bucket.take(now) {
		o.limited = false
		return true
	}
	if !o.limited {
		o.limited = true
		e.log.add(fmt.Sprintf("output throttled: this object may speak once every %v (burst %d); extra lines are dropped",
			cfg.OutputInterval, cfg.OutputBurst))
	}
	return false
}

// line validates text and then takes a token, so a rejected line costs nothing.
func (e *objectEmitter) line(text string) (string, bool) {
	text, err := sanitizeWorldLine(text)
	if err != nil {
		e.log.add("output rejected: " + err.Error())
		return "", false
	}
	if !e.allow() {
		return "", false
	}
	return text, true
}

func (e *objectEmitter) Say(text string) {
	if text, ok := e.line(text); ok {
		e.rt.hub.Publish(WorldMessage{Kind: WorldEventSay, RoomID: e.roomID, Username: "[" + e.name + "]",
			Body: text, Timestamp: e.rt.now(), SourceItemID: e.itemID, fromScript: true})
	}
}

func (e *objectEmitter) Emote(text string) {
	if text, ok := e.line(text); ok {
		e.rt.hub.Publish(WorldMessage{Kind: WorldEventEmote, RoomID: e.roomID, Username: e.name,
			Body: "* " + e.name + " " + text, Timestamp: e.rt.now(), SourceItemID: e.itemID, fromScript: true})
	}
}

func (e *objectEmitter) Tell(actor, text string) {
	if text, ok := e.line(text); ok {
		e.rt.hub.Tell(e.roomID, actor, WorldMessage{Kind: WorldEventEmote, RoomID: e.roomID, Username: e.name,
			Body: "* " + e.name + " whispers to you: " + text, Timestamp: e.rt.now(), SourceItemID: e.itemID, fromScript: true})
	}
}

func (e *objectEmitter) Occupants() []string {
	occupants := e.rt.hub.Occupants(e.roomID)
	names := make([]string, len(occupants))
	for i, o := range occupants {
		names[i] = o.Username
	}
	return names
}

func (e *objectEmitter) Log(text string) { e.log.add(text) }

// scriptLog is a small in-memory ring of an object's recent log lines and
// errors, visible to its author. It resets when the server restarts.
type scriptLog struct {
	mu    sync.Mutex
	max   int
	now   func() time.Time // the runtime's clock; nil means real time
	lines []string
}

func (l *scriptLog) add(text string) {
	if len(text) > scriptLogLineSize {
		text = text[:scriptLogLineSize]
	}
	stamp := time.Now
	if l.now != nil {
		stamp = l.now
	}
	line := stamp().Format("15:04:05") + " " + text
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
	if len(l.lines) > l.max {
		l.lines = l.lines[len(l.lines)-l.max:]
	}
}

func (l *scriptLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

func (rt *WorldScriptRuntime) logFor(key objectKey) *scriptLog {
	rt.logMu.Lock()
	defer rt.logMu.Unlock()
	l := rt.logs[key]
	if l == nil {
		l = &scriptLog{max: rt.cfg.LogLines, now: rt.now}
		rt.logs[key] = l
	}
	return l
}

// ScriptLog returns the recent log lines for an object, oldest first.
func (rt *WorldScriptRuntime) ScriptLog(kind string, id int) []string {
	return rt.logFor(objectKey{kind, id}).snapshot()
}
