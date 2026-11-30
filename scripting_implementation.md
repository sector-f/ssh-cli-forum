# Implementation plan: world scripting (Lua)

This is a complete, hand-off implementation plan for the feature designed in
`scripting.md`. It is written to be executed by a focused agent that has **not**
read the design discussion. `scripting.md` is background/vision only; **this file
is the source of truth** and is self-contained. Where the two differ, follow this
file (notably the verb mechanism — see Commit 5).

## Ground rules

- Module: `github.com/sector-f/ssh-cli-forum` (Go 1.24). Run everything from the
  repository root.
- **Verification cycle** — run after each commit's changes:
  ```
  go build ./... && go vet ./... && go test ./... && gofmt -l internal cmd
  ```
  `gofmt -l` must print nothing; if it lists a file, `gofmt -w` it. After the
  final commit also run `go test -race ./...`.
- If quoted "before" text does not match the file, **stop and report** rather
  than guessing. Line numbers are hints; match on the quoted text.
- Keep existing behavior intact: an item or room with no script must behave
  exactly as it does today.
- Out of scope (do **not** build): changing the `/world/rooms/` layout (the
  `rooms` directory stays); a shared verb library or blueprints; carryable
  inventory; cancellable movement (locks).

## Scope recap

A **script** is optional Lua behavior attached to an existing **item** or
**room** (no new object type). Scripts run **server-side**, once per object,
inside the world service — never in a member's session. They are driven by room
activity and a timer, observe only public room events, store memory in a
per-object key/value table, and emit lines back into the room through the
existing `WorldHub`.

| # | Commit | Theme |
|---|--------|-------|
| 1 | `world: broadcast join/leave and item changes` | Event kinds + presence/item events (no Lua) |
| 2 | `world: scripting schema and storage` | Migration, columns, store methods (no Lua) |
| 3 | `script: sandboxed Lua engine` | New `internal/script` package, pure, injected deps |
| 4 | `world: script runtime wiring` | Activation, event dispatch, ticks, output, verbs |
| 5 | `tui: authoring and verb commands` | `program`, `use`, `verbs`, script display |

Commits 1 and 2 are independently valuable and fully testable without Lua.
Commit 3 is a pure library with no project wiring. Commits 4–5 connect them.

---

# Commit 1 — `world: broadcast join/leave and item changes`

Goal: the world announces arrivals, departures, and item placement/removal.
Today `WorldHub.Join` tracks occupancy silently and nothing announces items.
This also lays the event vocabulary scripts will consume.

### 1a — Tag events with a kind (`internal/service/world.go`)

Add, near the `WorldMessage` type:

```go
// WorldEventKind tags what a WorldMessage represents. The zero value is
// WorldEventSay, so existing construction keeps meaning "someone spoke".
type WorldEventKind string

const (
	WorldEventSay   WorldEventKind = ""        // "<name>: <body>"
	WorldEventEnter WorldEventKind = "enter"   // someone entered the room
	WorldEventLeave WorldEventKind = "leave"   // someone left the room
	WorldEventEmote WorldEventKind = "emote"   // a system/flavor line; Body is shown verbatim
)
```

Add a `Kind` field to `WorldMessage` (leave the rest unchanged):

```go
type WorldMessage struct {
	Kind      WorldEventKind
	RoomID    int
	UserID    int
	Username  string
	Body      string
	Timestamp time.Time
}
```

`WorldEventSay` is the empty string so every existing `WorldMessage{...}` (and
the TUI test that builds one without a kind) still means "say".

### 1b — Publish enter/leave with per-user dedup (`internal/service/world.go`)

Only the user's **first** subscriber in a room announces an enter, and only their
**last** subscriber announces a leave, so opening a second connection does not
spam the room.

Add a helper near `occupantsLocked`:

```go
func (h *WorldHub) userPresentLocked(roomID, userID int) bool {
	for _, subscriber := range h.rooms[roomID] {
		if subscriber.user.UserID == userID {
			return true
		}
	}
	return false
}
```

In `Join`, compute presence **before** inserting the new subscriber, and publish
after releasing the lock. Replace the current body from the `h.mu.Lock()` line
through the `h.mu.Unlock()` line with:

```go
	h.mu.Lock()
	h.nextID++
	subID := h.nextID
	if h.rooms[roomID] == nil {
		h.rooms[roomID] = make(map[uint64]worldSubscriber)
	}
	alreadyPresent := h.userPresentLocked(roomID, userID)
	h.rooms[roomID][subID] = worldSubscriber{sessionID: sessionID, user: WorldOccupant{UserID: userID, Username: username}, events: events}
	occupants := h.occupantsLocked(roomID)
	h.mu.Unlock()

	if !alreadyPresent {
		h.Publish(WorldMessage{Kind: WorldEventEnter, RoomID: roomID, UserID: userID, Username: username, Timestamp: time.Now()})
	}
```

(`Publish` takes `RLock`; it must be called after `Unlock`, as above.)

In the `cancel` closure, after the subscriber is deleted and the lock released,
announce the leave if the user has no remaining subscriber. Change the locked
section so it captures what's needed, then publishes after unlocking:

```go
	cancel := func() {
		once.Do(func() {
			h.mu.Lock()
			stillPresent := false
			if subscribers := h.rooms[roomID]; subscribers != nil {
				if subscriber, ok := subscribers[subID]; ok {
					delete(subscribers, subID)
					close(subscriber.events)
				}
				stillPresent = h.userPresentLocked(roomID, userID)
				if len(subscribers) == 0 {
					delete(h.rooms, roomID)
				}
			}
			h.mu.Unlock()
			if !stillPresent {
				h.Publish(WorldMessage{Kind: WorldEventLeave, RoomID: roomID, UserID: userID, Username: username, Timestamp: time.Now()})
			}
			close(done)
		})
	}
```

Note the `cancel` closure now needs `userID` and `username`; they are already
parameters of `Join`, so capture them directly.

If the departing user was the last occupant the room map is deleted and the
leave `Publish` reaches nobody — correct, there is no one to tell.

### 1c — Announce item placement and removal (`internal/service/world.go`)

In `WorldSession.CreateItem`, after the successful `s.store.CreateWorldItem(...)`
(i.e. replace `return s.store.CreateWorldItem(ctx, roomID, user.ID, name, slug, description)`):

```go
	if err := s.store.CreateWorldItem(ctx, roomID, user.ID, name, slug, description); err != nil {
		return err
	}
	s.hub.Publish(WorldMessage{Kind: WorldEventEmote, RoomID: roomID, UserID: user.ID, Username: user.Username,
		Body: user.Username + " places " + name + " here.", Timestamp: time.Now()})
	return nil
```

In `WorldSession.DeleteItem`, the item is already loaded as `item` before
deletion. Replace the final `return s.store.DeleteWorldItem(ctx, roomID, Slugify(slug))`:

```go
	if err := s.store.DeleteWorldItem(ctx, roomID, Slugify(slug)); err != nil {
		return err
	}
	s.hub.Publish(WorldMessage{Kind: WorldEventEmote, RoomID: roomID, UserID: user.ID, Username: user.Username,
		Body: user.Username + " removes " + item.Name + ".", Timestamp: time.Now()})
	return nil
```

### 1d — Render each kind (`internal/tui/tui.go`)

Replace the single `worldEventMsg` render line (the `m.addOutput(fmt.Sprintf("%s: %s", ...))`
call and keep the existing comment above it) with a switch. The PR B principle
holds for every kind: **clean each piece before `addOutput`**, because
`addOutput` splits on newlines.

```go
		switch msg.message.Kind {
		case service.WorldEventEnter, service.WorldEventLeave:
			// A member's own arrival/departure is already implied by navigation,
			// so do not echo it back to them.
			if msg.message.UserID != m.user.ID {
				verb := "enters"
				if msg.message.Kind == service.WorldEventLeave {
					verb = "leaves"
				}
				m.addOutput("* " + cleanTerminalText(msg.message.Username) + " " + verb + ".")
			}
		case service.WorldEventEmote:
			m.addOutput(cleanTerminalText(msg.message.Body))
		default: // WorldEventSay
			m.addOutput(fmt.Sprintf("%s: %s", cleanTerminalText(msg.message.Username), cleanTerminalText(msg.message.Body)))
		}
		return m, waitForWorldMessage(m.worldGeneration, m.worldEvents)
```

### 1e — Tests

- `internal/service/world_test.go` (or a new `world_presence_test.go`): with two
  subscribers in a room on separate sessions, assert the second subscriber
  receives an enter event when a *different* user joins, and a leave event when
  that user's **only** subscriber cancels. Assert that a *second* subscriber for
  an already-present user produces **no** additional enter event, and cancelling
  one of a user's two subscribers produces **no** leave. Use the existing hub
  test patterns in `world_test.go`.
- `internal/tui/world_events_test.go`: extend with cases that an enter event from
  another user renders as `* <name> enters.`, an enter event whose `UserID`
  equals the model's user renders **nothing**, and an emote renders its body with
  no `name:` prefix. Set `m.user = service.User{ID: ...}` in the model under test.

Verify, then stop and report Commit 1.

---

# Commit 2 — `world: scripting schema and storage`

Goal: persistence for script source and per-object memory. No Lua yet; items and
rooms behave exactly as before.

### 2a — Migration `internal/storage/sqlite/migrations/00004_world_scripts.sql`

```sql
-- +goose Up
ALTER TABLE world_rooms ADD COLUMN script TEXT NOT NULL DEFAULT '';
ALTER TABLE world_rooms ADD COLUMN script_enabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE world_items ADD COLUMN script TEXT NOT NULL DEFAULT '';
ALTER TABLE world_items ADD COLUMN script_enabled INTEGER NOT NULL DEFAULT 0;

CREATE TABLE world_object_state (
    owner_kind TEXT NOT NULL,          -- 'room' or 'item'
    owner_id   INTEGER NOT NULL,       -- world_rooms.id or world_items.id
    key        TEXT NOT NULL,
    value      TEXT NOT NULL,          -- JSON-encoded Lua value
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (owner_kind, owner_id, key)
);

-- +goose Down
DROP TABLE world_object_state;
-- SQLite cannot drop columns portably across the versions we target; leaving the
-- script columns in place on Down is acceptable for this project.
```

(An empty `script` with `script_enabled = 0` is an inert object, so existing rows
need no backfill. Confirm migrations run via the existing `Migrate()` test path.)

### 2b — Struct fields (`internal/service/world.go`)

Add to `WorldRoom` and `WorldItem`:

```go
	Script        string
	ScriptEnabled bool
```

### 2c — Projections and scans (`internal/storage/sqlite/world.go`)

Extend both projections and their scan functions to carry the new columns.

`worldRoomSelect`: append `, r.script, r.script_enabled` to the column list.
In `scanWorldRoom`, scan them (SQLite stores the bool as 0/1):

```go
	var created string
	var scriptEnabled int
	err := row.Scan(&room.ID, &room.Slug, &room.Name, &room.Description, &room.OwnerID, &room.Owner, &created, &room.Script, &scriptEnabled)
	...
	room.ScriptEnabled = scriptEnabled != 0
```

`worldItemSelect`: append `, i.script, i.script_enabled`; mirror the same change
in `scanWorldItem`.

### 2d — Store methods (`internal/storage/sqlite/world.go`)

```go
func (s *Store) SetWorldRoomScript(ctx context.Context, roomID int, source string, enabled bool) error {
	res, err := s.db.ExecContext(ctx, "UPDATE world_rooms SET script = ?, script_enabled = ?, updated_at = ? WHERE id = ?",
		source, boolToInt(enabled), nowText(), roomID)
	return rowsAffectedOrNotFound(res, err, service.ErrRoomNotFound)
}

func (s *Store) SetWorldItemScript(ctx context.Context, roomID int, slug, source string, enabled bool) error {
	res, err := s.db.ExecContext(ctx, "UPDATE world_items SET script = ?, script_enabled = ? WHERE room_id = ? AND slug = ?",
		source, boolToInt(enabled), roomID, slug)
	return rowsAffectedOrNotFound(res, err, service.ErrItemNotFound)
}

func (s *Store) GetWorldObjectState(ctx context.Context, ownerKind string, ownerID int, key string) (string, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM world_object_state WHERE owner_kind = ? AND owner_id = ? AND key = ?",
		ownerKind, ownerID, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return value, err == nil, err
}

func (s *Store) SetWorldObjectState(ctx context.Context, ownerKind string, ownerID int, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO world_object_state (owner_kind, owner_id, key, value, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(owner_kind, owner_id, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		ownerKind, ownerID, key, value, nowText())
	return err
}

func (s *Store) CountWorldObjectState(ctx context.Context, ownerKind string, ownerID int) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM world_object_state WHERE owner_kind = ? AND owner_id = ?", ownerKind, ownerID).Scan(&n)
	return n, err
}
```

Add small helpers if not present (`boolToInt`, and a `rowsAffectedOrNotFound`
mirroring the existing `UpdateWorldRoomDescription` pattern). Place them in
`internal/storage/sqlite/helpers.go` or `world.go`.

`CountWorldObjectState` lets the service cap keys per object (reject a `set` that
would create a new key beyond the cap; updates to existing keys are always
allowed). Enforce the cap in Commit 4, not here.

### 2e — Extend the `WorldStore` interface (`internal/service/world.go`)

Add the five method signatures to `WorldStore`. Keep the owner-kind values as
exported service constants:

```go
const (
	WorldOwnerRoom = "room"
	WorldOwnerItem = "item"
)
```

### 2f — Tests

`internal/storage/sqlite/world_test.go`: round-trip `SetWorldItemScript` /
`SetWorldRoomScript` (read back through `GetWorldItemBySlug` /
`GetWorldRoomBySlug`, assert `Script`/`ScriptEnabled`); object-state set → get
(hit and miss), overwrite, and `CountWorldObjectState`. Confirm `ErrItemNotFound`
for a script set on a missing slug.

Verify, then stop and report Commit 2.

---

# Commit 3 — `script: sandboxed Lua engine`

Goal: a **pure** package that compiles and runs one object's script in a sandbox,
with no dependency on `service`, `sqlite`, or the hub. Everything the engine
needs from the outside is an injected interface, which makes it unit-testable in
isolation. Wiring happens in Commit 4.

### 3a — Dependency

```
go get github.com/yuin/gopher-lua@v1.1.1
```

(Pure-Go Lua 5.1. Pin the latest tagged release; `v1.1.1` at time of writing —
verify and record whatever `go get` resolves. Commit `go.mod`/`go.sum`.)

### 3b — Package `internal/script`

Define the boundary interfaces the host implements:

```go
package script

// Store is the per-object persistent key/value memory behind self:get/self:set.
// Values are opaque JSON strings; the engine handles Lua<->JSON conversion.
type Store interface {
	Get(key string) (value string, ok bool, err error)
	Set(key, value string) error
}

// Emitter is how a script affects the world. Implementations enforce rate limits
// and route to the room; the engine just calls these.
type Emitter interface {
	Say(text string)              // attributed to the object
	Emote(text string)            // shown verbatim, no name prefix
	Tell(actor, text string)      // private line to one present member
	Occupants() []string          // names currently in the room
	Log(text string)              // author-only debug log
}

// Event is one thing the script may react to.
type Event struct {
	Kind  string   // "enter" | "leave" | "say" | "tick" | "verb"
	Actor string   // member name (empty for tick)
	Text  string   // say body
	Verb  string   // verb name (Kind == "verb")
	Args  []string // verb arguments
	Now   int64    // unix seconds
}
```

The compiled script:

```go
type Options struct {
	Name     string        // self.name
	Room     string        // self.room
	Timeout  time.Duration // per-handler wall-clock budget (e.g. 100ms)
	MaxEmits int           // max Emitter calls per handler invocation (e.g. 5)
}

type Script struct { /* holds *lua.LState, Options, Store, Emitter, tick seconds */ }

// New compiles src in a fresh sandbox. A syntax error or a top-level runtime
// error (the chunk's own body) is returned here, so the authoring flow can show
// it. The chunk typically only defines functions and the `verbs`/`tick` globals.
func New(src string, opts Options, store Store, emit Emitter) (*Script, error)

// Dispatch runs the handler for ev, if the script defines one. A missing handler
// is a no-op (nil). Handler panics/errors are returned, not propagated.
func (s *Script) Dispatch(ev Event) error

// TickSeconds reports the script's declared tick interval (the `tick` global), or
// 0 if it does not tick.
func (s *Script) TickSeconds() int

// Verbs returns the sorted names in the script's `verbs` table.
func (s *Script) Verbs() []string

func (s *Script) Close()
```

### 3c — The sandbox (the security core)

In `New`, create the state with libraries closed, then open only safe ones:

```go
L := lua.NewState(lua.Options{
	SkipOpenLibs:        true,
	CallStackSize:       128,
	RegistrySize:        1024 * 8,
	IncludeGoStackTrace: false,
})
for _, lib := range []struct{ name string; fn lua.LGFunction }{
	{lua.BaseLibName, lua.OpenBase},
	{lua.TabLibName, lua.OpenTable},
	{lua.StringLibName, lua.OpenString},
	{lua.MathLibName, lua.OpenMath},
} {
	L.Push(L.NewFunction(lib.fn))
	L.Push(lua.LString(lib.name))
	L.Call(1, 0)
}
```

Then **remove the dangerous globals** that `OpenBase` installs, so a script
cannot escape the sandbox or load more code:

```go
for _, name := range []string{
	"dofile", "loadfile", "load", "loadstring", "require",
	"collectgarbage", "print", "dostring", "module", "newproxy",
} {
	L.SetGlobal(name, lua.LNil)
}
L.SetGlobal("_G", lua.LNil) // no reaching the global table to repopulate it
```

Do **not** open `os`, `io`, `debug`, `channel`, or `coroutine`. The remaining
surface is `string`/`table`/`math` plus the curated base
(`pairs`, `ipairs`, `type`, `tostring`, `tonumber`, `select`, `error`, `assert`,
`pcall`, `next`, `unpack`, `rawget/rawset` are acceptable; `string.dump` should be
removed as well).

Install the world API as globals: `self` (a table with `name`, `room`, and
`get`/`set` closures over `Store`), `room` (a table of `say`/`emote`/`tell`/
`occupants` closures over `Emitter`), and `log`. `self:get`/`self:set` convert
between Lua values and JSON (encode with a bounded encoder; reject values that
don't round-trip, e.g. functions). Keep the stored value size bounded (e.g. 16KB
per key) and return a Lua error if exceeded.

`math.randomseed` can stay, but seed it once per state with a fresh seed so
parrots don't all pick the same phrase in lockstep.

### 3d — Resource limits

Per handler invocation in `Dispatch`:

```go
ctx, cancel := context.WithTimeout(context.Background(), s.opts.Timeout)
defer cancel()
s.L.SetContext(ctx)      // gopher-lua aborts the VM when the deadline passes
defer s.L.RemoveContext()
```

gopher-lua honors context cancellation inside the interpreter loop, so this is
the guard against infinite loops. `CallStackSize`/`RegistrySize` bound recursion
and stack growth. (Note for the record: gopher-lua has no hard heap cap; memory
is bounded only loosely by these sizes plus the emit/state caps. Acceptable for
v1.) Wrap the actual handler call in `L.CallByParam` with `Protect: true` so a
Lua error returns to Go instead of panicking, and surface it as the `error`.

The `Emitter` passed in by the host (Commit 4) enforces `MaxEmits` by counting
calls and dropping (or erroring) beyond the cap; the engine does not need to.

### 3e — Verb model (dispatch and discovery share one table)

The script declares verbs as a table mapping name → function:

```lua
verbs = {
  sign = function(ev) ... end,
  buy  = function(ev) ... end,
}
```

- `Dispatch` for `Kind == "verb"` looks up `verbs[ev.Verb]` and calls it (no-op
  if absent).
- `Verbs()` iterates the same table's keys and returns them sorted.

Because the registry **is** the dispatch table, the advertised list cannot drift
from what actually runs — this is the in-sync alternative to a separate
`list-of-strings` callback. (This refines `scripting.md`, which sketched a single
`on_verb`; implement the `verbs` table instead.)

Other handlers are plain globals the script may define: `on_enter(ev)`,
`on_leave(ev)`, `on_say(ev)`, `on_examine(ev)`, `on_tick(ev)`. `tick = <seconds>`
is a global number read by `TickSeconds`.

### 3f — Tests (`internal/script/script_test.go`), no project deps

Use a fake `Store` (an in-memory map) and a recording `Emitter` (captures
say/emote/tell/log). Cover:

- **Sandbox denies escape:** scripts using `os`, `io`, `require`, `load`,
  `loadstring`, `dofile`, `_G`, `print` all fail to compile/run or see `nil`
  (assert the dangerous globals are `nil` and that `load("...")` errors).
- **Timeout kills a loop:** a script whose `on_tick` runs `while true do end`
  returns an error from `Dispatch` within ~the timeout, and does not hang the
  test (guard with its own short deadline).
- **Memory persists:** `on_say` calling `self:set("heard", {...})` then a later
  `Dispatch` reading `self:get("heard")` sees the stored value; verify the fake
  Store received a JSON string.
- **Emit:** `room.say("hi")` drives `Emitter.Say("hi")`; a handler exceeding
  `MaxEmits` is capped (assert the recorder saw at most `MaxEmits`).
- **Verbs in sync:** a `verbs` table with `sign`/`buy` → `Verbs()` returns
  `["buy","sign"]`; dispatching `{Kind:"verb", Verb:"sign"}` runs that function;
  an unknown verb is a no-op.
- **Bad script:** a syntax error returns from `New`; a runtime error in a handler
  returns from `Dispatch` without crashing.

Verify, then stop and report Commit 3.

---

# Commit 4 — `world: script runtime wiring`

Goal: connect the engine to the live world. A single runtime goroutine owns all
Lua states, activates a room's scripts while it has occupants, feeds it events,
fires ticks, and publishes output through the hub.

### 4a — Hub observer hooks (`internal/service/world.go`)

The runtime must learn when a room gains its first occupant, loses its last, and
what is published — **without** becoming an occupant itself. Add an optional
listener to `WorldHub`:

```go
// WorldObserver is notified of room lifecycle and every published event. All
// methods must be non-blocking (enqueue and return); they run while the hub holds
// its lock, and must not call back into the hub synchronously.
type WorldObserver interface {
	RoomActivated(roomID int)
	RoomIdled(roomID int)
	Observe(msg WorldMessage)
}
```

Add a `observer WorldObserver` field (nil-safe) and a `SetObserver` method.
Invoke:
- `RoomActivated(roomID)` in `Join` right where the room map is created
  (`if h.rooms[roomID] == nil { ... }`), captured as a bool and called after
  `Unlock` (keep hub calls off the lock).
- `RoomIdled(roomID)` in `cancel` where `delete(h.rooms, roomID)` happens, again
  signaled out after `Unlock`.
- `Observe(msg)` inside `Publish`, for every message, after the fan-out loop.

Guard each with `if h.observer != nil`.

Also add directed send for `room.tell`:

```go
// Tell delivers msg only to subscribers of the named user in the room.
func (h *WorldHub) Tell(roomID int, username string, msg WorldMessage) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, sub := range h.rooms[roomID] {
		if sub.user.Username == username {
			deliver(sub.events, msg) // same non-blocking send used in Publish
		}
	}
}
```

Factor the existing non-blocking send in `Publish` into a small `deliver` helper
and reuse it.

### 4b — Mark script-originated messages (`internal/service/world.go`)

To stop feedback loops (a parrot hearing itself, or two scripts ping-ponging),
add an **unexported** field to `WorldMessage`:

```go
	fromScript bool
```

The runtime sets it on everything it publishes. The runtime's `Observe` ignores
any message with `fromScript == true` for the purpose of calling handlers. (The
field is unexported but all of hub, message, and runtime live in `service`, so
this is fine; the TUI never needs it.)

### 4c — The runtime (`internal/service/world_script.go`)

```go
type WorldScriptRuntime struct {
	store WorldStore
	hub   *WorldHub
	// owned entirely by the run loop goroutine:
	rooms map[int]*roomScripts   // active rooms -> their loaded scripts
	// inbound work, all funneled to one goroutine:
	events chan WorldMessage
	active chan int              // room activated
	idle   chan int             // room idled
	verbReq chan verbQuery       // synchronous verb enumeration / use requests
	...
}
```

Lifecycle:

- `NewWorldScriptRuntime(store, hub)` constructs it and calls
  `hub.SetObserver(rt)`. The `WorldObserver` methods just push to the buffered
  channels (`active`/`idle`/`events`) and return — never block.
- `Start(ctx)` launches the single run loop goroutine (a `select` over `events`,
  `active`, `idle`, a `time.Ticker` at 1s, `verbReq`, and `ctx.Done()`).
- `NewWorldService` creates the runtime and starts it (see 4e).

Run loop behavior:

- **active(roomID):** load the room's record and its items. For the room and each
  item with `ScriptEnabled && Script != ""`, compile a `script.Script` with an
  `Emitter` bound to `(roomID, ownerKind, ownerID, objectName)` and a `Store`
  bound to `(ownerKind, ownerID)`. Record each object's `TickSeconds` and next
  fire time. Store them in `rooms[roomID]`. Compile failures are logged to the
  object's author log, not fatal.
- **idle(roomID):** `Close()` every script for the room and delete the entry.
  (State already persisted on each `set`, so nothing to flush.)
- **event(msg):** if `msg.fromScript`, ignore for dispatch. Otherwise, for each
  active script in `msg.RoomID`, translate to a `script.Event`
  (`enter`/`leave`/`say`) and `Dispatch`. For a `say`, skip delivering it to the
  very object that produced it (defensive; combined with `fromScript` this
  prevents self-hearing). Dispatch errors go to the author log.
- **tick:** for each active script whose next-fire time has passed, `Dispatch`
  a `tick` event and reschedule. Enforce a floor (a script cannot request a tick
  faster than, say, 10s).
- **verb request:** see 4d.

Each object's `Emitter` implementation:
- `Say(text)` → `hub.Publish(WorldMessage{Kind: Say, RoomID, Username: objectName, Body: text, fromScript: true, Timestamp: now})` — but first sanitize and bound it the same way `WorldSession.Say` does (single line, length cap, reject control chars via the existing checks; reuse that validation by extracting it into a helper both call).
- `Emote(text)` → same, `Kind: Emote`, verbatim body (still control-char cleaned).
- `Tell(actor, text)` → `hub.Tell(roomID, actor, WorldMessage{Kind: Emote, Body: text, fromScript: true, ...})`.
- `Occupants()` → `hub.Occupants(roomID)` mapped to names.
- All emits are **rate-limited**: the Emitter counts calls within the current
  handler invocation against `MaxEmits`, and also enforces a per-object
  per-minute ceiling; over-limit calls are dropped (and optionally logged once).
- `Log(text)` → append to the object's author log. Simplest store: a capped list
  in `world_object_state` under a reserved key like `"$log"`, or a dedicated
  in-memory ring per object surfaced via a service method. In-memory ring is
  fine for v1 (note it resets on restart).

### 4d — Verb enumeration and `use`, as synchronous service calls

Because scripts live only on the run-loop goroutine, verb listing and verb
invocation are marshaled to it. Add to `WorldScriptRuntime`:

```go
func (rt *WorldScriptRuntime) ItemVerbs(roomID, itemID int) ([]string, error)
func (rt *WorldScriptRuntime) UseItem(roomID, itemID int, actor string, verb string, args []string) error
```

Both send a request (with a reply channel) into the run loop. `ItemVerbs`: if the
room is active, read the loaded script's `Verbs()`; if not active, compile the
item's script in a throwaway state just to read the table, then discard it (cheap,
no handlers run). `UseItem`: require the room active and the item loaded; build a
`verb` event and `Dispatch` it; return any error.

### 4e — Service surface (`internal/service/world.go`)

Extend `WorldSession` / `WorldAccess` with:

```go
	SetItemScript(ctx context.Context, roomID int, slug, source string, enabled bool) error
	SetRoomScript(ctx context.Context, roomID int, source string, enabled bool) error
	ItemVerbs(ctx context.Context, roomID int, slug string) ([]string, error)
	UseItem(ctx context.Context, roomID int, slug, verb string, args []string) error
```

- `SetItemScript`/`SetRoomScript`: resolve the actor; **permission** mirrors
  existing rules — item scripts require the item's creator *or* room owner/admin
  (`requireRoomOwnerOrAdmin`); room scripts require room owner/admin. Validate the
  source compiles by constructing a `script.Script` in a throwaway sandbox and
  returning any compile error (so the author sees it immediately). Persist via the
  store, then tell the runtime to reload that room if it is active (a `reload`
  message, or simply idle+reactivate it).
- `UseItem`: require presence (`s.hub.HasSession(roomID, s.sessionID)`, like
  `Say`), resolve the item, delegate to `rt.UseItem` with the actor's username.
- `ItemVerbs`: resolve the item, delegate to `rt.ItemVerbs`.

Wire the runtime into `NewWorldService`:

```go
func NewWorldService(store WorldStore, users UserService) *WorldService {
	hub := NewWorldHub()
	rt := NewWorldScriptRuntime(store, hub)
	rt.Start(context.Background()) // or accept a ctx; see app wiring
	return &WorldService{store: store, users: users, hub: hub, runtime: rt}
}
```

(If a lifecycle `ctx` is preferable, thread one from `app/server.go`; keep it
simple but ensure the goroutine can stop on shutdown. Check `internal/app/server.go`
for how `NewWorldService` is called and pass a context if one is available.)

### 4f — Shared say-validation helper

Extract the body validation currently inside `WorldSession.Say` (trim, empty
check, length cap `WorldMessageMaxLength`, control-char rejection) into a package
helper like `sanitizeWorldLine(body string) (string, error)` and call it from both
`Say` and the runtime's `Emitter`. This keeps human and script output under one
rule (and preserves the PR B guarantee for scripts).

### 4g — Tests (`internal/service/world_script_test.go`)

Integration-style, driving real hub + runtime + a real sqlite store (use the
sqlite test store helpers), with a short-tick, short-timeout runtime config:

- **on_say → self:set → on_tick → room.say:** place an item with a parrot script,
  join the room with a human session, `Say` a phrase, advance/await a tick, and
  assert a say event attributed to the item arrives on the human's channel
  carrying the phrase. Assert the parrot does **not** react to its own output
  (no runaway: bounded number of events).
- **enter/leave reach a script:** a greeter item's `on_enter` emits when a second
  user joins.
- **verb dispatch:** a guestbook item; `UseItem(..., "sign", ["hello"])` stores an
  entry; `ItemVerbs` returns `["sign"]`.
- **rate limit:** a script that tries to say 100 times in one tick produces at
  most the cap.
- **permission:** `SetItemScript` by a non-owner non-creator returns
  `ErrPermissionDenied`; by the creator succeeds; a syntactically bad script
  returns a compile error and is not persisted.
- **lazy teardown:** after the last occupant leaves, the room's scripts stop
  ticking (await a short interval and assert no further events).

Run `go test -race ./...` here especially — the runtime is concurrent.

Verify, then stop and report Commit 4.

---

# Commit 5 — `tui: authoring and verb commands`

Goal: let members write scripts and invoke verbs from the terminal. These are
room-subtree commands (they act on items in the current room), so add them to
`roomCommands()` in `internal/tui/world.go`.

### 5a — `use` and `verbs`

```go
{
	Name: "verbs", Group: "World",
	Description: "List the custom verbs an item supports.",
	Arguments:   []commandArgument{argument("item", "Item to inspect.").completedBy(completeCurrentRoomDirectory("items"))},
	Handler:     commandCall(func(m *sessionModel, args []string) { m.listItemVerbs(args) }),
},
{
	Name: "use", Group: "World",
	Description: "Invoke a verb on an item, e.g. `use guestbook sign hello`.",
	Arguments: []commandArgument{
		argument("item", "Item to use.").completedBy(completeCurrentRoomDirectory("items")),
		argument("verb", "Verb to invoke."),
		optionalVariadicArgument("args", "Arguments for the verb."),
	},
	Handler: commandCall(func(m *sessionModel, args []string) { m.useItem(args) }),
},
```

Handlers resolve the current room (`m.requireWorldRoom()`), then call
`m.world.ItemVerbs(...)` / `m.world.UseItem(...)` and `m.fail(err)` on error.
`listItemVerbs` prints the returned names (or "This item has no verbs."). `useItem`
splits `args[0]` item, `args[1]` verb, `args[2:]` as verb args; output comes back
asynchronously as world events, so the handler itself prints nothing on success.

### 5b — `program` (multi-line script editor)

Scripts are multi-line, so reuse the existing **compose** mechanism (the one that
reads a topic/reply body). Follow the `composeNewBody` path in `tui.go`:

- Add a `composeState`: `composeScript`.
- Add fields to `sessionModel` for the in-progress target (room-vs-item + slug).
- A `program <item>` command enters compose mode, printing a hint: "Enter Lua;
  finish with a single '.' on its own line, or 'cancel' to abort." Prompt `| `
  (reuse `currentPrompt`'s compose branch).
- `handleComposition` for `composeScript` appends lines to `m.draftLines` until a
  lone `.`; then join with `\n` and call `m.world.SetItemScript(ctx, roomID, slug, source, true)`.
  A compile error comes back from the service — print it and **stay in / re-enter**
  compose so the author can fix it (or simplest for v1: abort compose and print the
  error so they re-run `program`). Pick the simpler abort-and-report path unless
  the richer flow is easy.
- Add a companion `program-room` command (room-level script), or let `program`
  take an optional item and default to the room when omitted. Prefer an explicit
  `program-room` for clarity.
- Add an `unprogram <item>` / disable path: a command that calls
  `SetItemScript(..., source, false)` keeping the source but disabling it; and/or
  deletes the source. Keep at least a disable.

Do **not** make `itemObject` a directory for this; a command-based editor is
enough and avoids filesystem churn. (The design's `.../script` leaf is optional
future polish.)

### 5c — Showing a script

Extend item display or add a `show-script <item>` command that prints the current
source (owner/creator/admin only — the service should gate reading source too, or
at least the command should). Reading the author-only `log` can be a
`script-log <item>` command returning the runtime's recent error/log lines for
that object.

### 5d — Tests (`internal/tui/world_test.go` or a new file)

Use the existing TUI test harness (a fake `WorldAccess`). Assert:
- `verbs <item>` prints the names returned by the fake.
- `use <item> <verb> a b c` calls the fake `UseItem` with the right verb and args.
- `program <item>` enters compose, a `.` terminator submits the joined source to
  the fake `SetItemScript`, and a compile error from the fake is surfaced.
- completion offers items for the `item` argument.

Verify, run `go test -race ./...`, then stop and report Commit 5.

---

# Final report checklist

When all five commits are done, report:
- each commit's name and the result of its verification cycle;
- the resolved `gopher-lua` version;
- any place you stopped because quoted text did not match, or a test revealed
  behavior differing from this plan (with the actual behavior);
- any deviation you had to make in Commits 3–5 where the sketch met reality
  (gopher-lua API details, the compose flow, the runtime context lifecycle);
- a reminder that nothing has been committed.

# Notes / known limitations to carry forward

- **One runtime goroutine** serializes all scripts; a hot room can starve others.
  Acceptable for v1; revisit with a per-room worker pool if it bites.
- **No hard memory cap** in gopher-lua; bounded only by stack/registry sizes and
  the emit/state caps.
- **Author log is in-memory** (resets on restart) unless persisted; fine for v1.
- Item/room **script source is not shown in normal `show`**; use the dedicated
  command, so casual navigation does not dump code at people.
