# internal/script: the Lua engine

This package runs one world object's Lua behaviour inside a sandbox. It is the
innermost layer of the forum's scripting feature: it knows nothing about rooms,
the hub, SQLite or the terminal UI. Everything it needs from the outside is
injected through two small interfaces. The code that connects it to the rest of
the program lives in `internal/service` (see [How it plugs in](#6-how-it-plugs-into-the-rest-of-the-program)).

Read this if you are new to the repo and need to understand the Lua part, or if
you are about to change it. Names in `code font` are real identifiers; the
section on limits lists defaults as they are in the code today.

## 1. Purpose and non-goals

A **script** is optional behaviour a member attaches to a world **item** or
**room**: a parrot that repeats things, a guestbook, a vending machine. It
reacts to people entering, leaving, speaking and examining, to a timer, and to
custom verbs (`use guestbook sign hello`). Each object has its own small
persistent memory.

`internal/script` provides exactly this:

- compile a source string in a fresh, locked-down Lua state (`New`);
- run one handler at a time for an `Event` under time, allocation and
  retained-memory limits (`Dispatch`);
- expose the object's declared `tick` interval and verb names (`TickSeconds`,
  `Verbs`);
- convert between Lua values and JSON for the persistent memory.

It deliberately does **not**:

- know who is in a room, deliver messages, or rate-limit output across events
  (the `Emitter` it is given does that);
- talk to a database (the `Store` it is given does that);
- decide when a script runs, which scripts exist, who owns them, or what happens
  when one misbehaves repeatedly (that is `service.WorldScriptRuntime`);
- run more than one handler at a time per `Script`, or schedule anything.

Keeping the engine pure is what makes it testable in isolation and keeps the
sandbox argument local to one package.

## 2. Package map

| File | Contents |
| --- | --- |
| `script.go` | The whole engine: `Script`, `Options`, `Store`, `Emitter`, `Event`, `New`, `Dispatch`, `Verbs`, `TickSeconds`, `Close`; the sandbox (`newSandbox`, allowlists, `restrict`, `wrapBounded`, the `bound*` checks, `strFindLiteral`, `strReplaceLiteral`); the `self`/`room`/`log` API (`installAPI`); the allocation watchdog (`watchAllocations`); `protectedCall`; the retained-state audit (`stateSize`, `checkState`); the error sentinels. |
| `convert.go` | The Lua <-> JSON bridge used by `self:get`/`self:set`: `luaToJSON` / `appendJSON` / `appendTableJSON` and `jsonToLua` / `toLua`. |
| `script_test.go` | Engine tests (sandbox, bounded builtins, budgets, memory, verbs, ticks). |

Key types and functions:

| Name | What it is |
| --- | --- |
| `Script` | One compiled sandboxed object script: a gopher-lua `LState`, its `Options`, a `Store`, an `Emitter`, a private `math/rand` generator and a mutex. |
| `Options` | `Name` (`self.name`), `Room` (`self.room`), `Timeout` (100 ms), `MaxEmits` (5 per handler), `MaxAllocBytes` (64 MB), `MaxStateBytes` (4 MB). Zero values take those defaults. |
| `Store` | `Get(key) (value, ok, err)` / `Set(key, value) error`. Values are opaque JSON strings; the engine does the conversion. Implemented by the runtime's `objectStore`. |
| `Emitter` | `Say`, `Emote`, `Tell(actor, text)`, `Occupants`, `Log`. How a script affects the world. Implementations own rate limiting and routing; the engine only caps calls per handler. Implemented by the runtime's `objectEmitter`. |
| `Event` | `Kind` (`enter`, `leave`, `say`, `examine`, `tick`, `verb`), `Actor`, `Text`, `Verb`, `Args`, `Now` (unix seconds). |
| `New(src, opts, store, emit)` | Builds the sandbox, installs the API, loads the chunk and **runs its top level once** under the handler budget, then audits retained state. Syntax errors and top-level runtime errors come back here so authors see them before saving. |
| `(*Script).Dispatch(ev)` | Runs `on_<kind>` (or `verbs[ev.Verb]` for kind `verb`) if it is a Lua function; a missing handler is a no-op returning nil. Errors, timeouts and panics are returned, never propagated. |
| `(*Script).Verbs()` | Sorted names in the global `verbs` table whose values are functions. This is the same lookup `Dispatch` uses, so listing and dispatch cannot drift apart. |
| `(*Script).TickSeconds()` | The global `tick` as an integer (>= 1, <= 2^30), else 0. The caller decides what a "second" is. |
| `(*Script).Close()` | Releases the Lua state. Idempotent. |
| `ErrTimeout`, `ErrMemoryBudget`, `ErrStateTooLarge` | Sentinels, always wrapped with detail; test with `errors.Is`. See [section 4](#4-why-the-sandbox-is-shaped-the-way-it-is). |
| `MaxValueBytes` (16 KiB), `MaxKeyLength` (64) | Limits on one `self:set` value and key. |

## 3. The Lua environment a script sees

### Globals

| Global | Meaning |
| --- | --- |
| `self` | `self.name`, `self.room` (strings), `self:get(key)`, `self:set(key, value)`. |
| `room` | `room.say(text)`, `room.emote(text)`, `room.tell(actor, text)`, `room.occupants()` (a table of names). |
| `log(text)` | Author-only debug log (text truncated to 500 bytes). |
| `verbs` | Optional table `{ name = function(ev) ... end }`. |
| `tick` | Optional number of seconds between `on_tick` events. The runtime enforces a floor (10 s by default). |

`room.say/emote/tell` may be called with `.` or `:`; a leading table argument is
skipped. Output is limited to `Options.MaxEmits` calls per handler run; the first
call beyond that writes "emit limit of N per event reached; further output
dropped" to the log and is ignored.

### Handlers

Define any of `on_enter`, `on_leave`, `on_say`, `on_examine`, `on_tick` as
global functions. Each is called with one event table:

| Field | Meaning |
| --- | --- |
| `kind` | `"enter"`, `"leave"`, `"say"`, `"examine"`, `"tick"` or `"verb"` |
| `actor` | The member who caused it (empty for ticks). |
| `text` | What was said (`say` only). |
| `verb`, `args` | The verb and an array of string arguments (`verb` events; `args` is always a table). |
| `now` | Unix seconds. |

A verb handler receives the same table. A `verb` event whose name is not a
function in `verbs` is a no-op in the engine; the service layer checks the verb
against the script's verb list first and reports `ErrVerbUnknown`. That list is
`Verbs()` as found when the script was compiled for a save, and it is **stored**
with the script (`world_items.script_verbs`), so verbs must be declared at the
top level (`verbs = { ... }`): a handler that adds entries to `verbs` later is
not advertised.

### Memory

`self:set(key, value)` stores `value` as JSON; `self:get(key)` returns it (or
`nil`). Keys are 1 to 64 bytes. Values may be `nil`, booleans, finite numbers,
strings and tables nested at most 16 deep; a table is an array if its keys are
exactly `1..n`, otherwise all keys must be strings (an empty table is stored as
an array). Functions, userdata, `NaN`, infinity, cycles and mixed tables are
errors. A value must be at most 16 KiB of JSON. The runtime separately limits an
object to 64 distinct keys. Memory is the only thing that survives a reload, a
room going idle or a server restart; Lua variables do not.

### Libraries, and where they differ from stock Lua

Available: the base functions `assert error getfenv getmetatable ipairs next
pairs pcall rawequal rawget rawset select setfenv setmetatable tonumber tostring
type unpack xpcall` (plus `_VERSION`), `string`, `table` and `math` restricted to
allowlists (`allowedGlobals`, `allowedString`, `allowedTable`, `allowedMath` in
`script.go`). Never opened: `os`, `io`, `debug`, `coroutine`, `channel`,
`package`/`require`; also absent: `load`, `loadstring`, `dofile`, `print`.

Deliberate differences:

- `string.find(s, needle [, init [, plain]])` is a **literal** search; the `plain`
  argument is accepted and ignored.
- `string.replace(s, old, new)` is new: it replaces every literal occurrence
  (`old` must not be empty).
- `string.match`, `gmatch`, `gsub`, `gfind` and `string.dump` do **not exist**.
- `string.rep`, `string.replace` and `table.concat` refuse results over 64 KiB.
- `string.format` takes at most 32 conversions, widths and precisions up to 99,
  no `*` or `[n]`, a format string of at most 64 KiB, and only string (at most
  64 KiB each), number, boolean or nil arguments. Pass tables through
  `tostring()` first.
- `math.random`/`randomseed` use a per-script generator so one script cannot
  reseed everyone's.

### Example

```lua
-- A door that counts visitors and greets them once an hour.
tick = 60

function on_enter(ev)
  local visits = (self:get("visits") or 0) + 1
  self:set("visits", visits)
  local last = self:get("greeted") or {}
  if (ev.now - (last[ev.actor] or 0)) > 3600 then
    last[ev.actor] = ev.now
    self:set("greeted", last)
    room.say(("Welcome, %s. You are visitor number %d."):format(ev.actor, visits))
  end
end

verbs = {
  count = function(ev)
    room.tell(ev.actor, "Visits so far: " .. tostring(self:get("visits") or 0))
  end,
}
```

## 4. Why the sandbox is shaped the way it is

### The central constraint

gopher-lua stops a runaway handler by cancelling a `context.Context` that the VM
**polls between instructions**. That works for `while true do end`, even inside
`pcall`. It does **not** help while execution is inside a single call into a Go
function: a builtin such as `string.rep`, `table.concat` or a pattern matcher
runs to completion, however long that takes, and neither the timeout nor the
allocation watchdog can interrupt it. Because one run-loop goroutine executes
every script for every room, one such call would freeze the whole feature.

Every rule below follows from that.

1. **Allowlists, not blocklists.** After the libraries are opened, `restrict`
   deletes every global, `string`, `table` and `math` key that is not in the
   allowlists. A gopher-lua upgrade that adds a function therefore cannot widen
   the sandbox. `TestSandboxExposesOnlyAllowlistedFunctions` compares the live
   key sets with the expected lists, so adding or exposing anything is a
   deliberate, reviewed change.
2. **Pattern functions are removed.** Lua patterns can backtrack exponentially
   inside one uninterruptible Go call. `match/gmatch/gsub/gfind` are gone and
   `find` is literal. `TestBacktrackingPatternsCannotWedgeTheRuntime` proves a
   pattern-looking needle returns immediately.
3. **Bound *before* the call.** `wrapBounded` replaces `string.rep`,
   `string.format` and `table.concat` with wrappers that run a check on the
   arguments and raise a Lua error if the call would be too large, and only then
   forward to the original. `string.replace` computes the result size before
   building it. The functions that spread over many values (`unpack`,
   `string.byte`, `string.char`, `select`) are bounded by the fixed Lua registry
   (`RegistrySize` 8192); the call stack is capped at 128 frames.
4. **Only plain values reach `format`.** A table would be rendered by Go inside
   the call; a string argument sets the output size.

### The three budgets

| Mechanism | How | Error |
| --- | --- | --- |
| **Timeout** | `context.WithTimeout(Options.Timeout)` on the Lua state in `protectedCall`. Wall clock, so DB waits inside `self:get/set` count. | `ErrTimeout` ("script timed out (limit 100ms)") |
| **Allocation watchdog** | `watchAllocations` runs a goroutine that samples the runtime metric `/gc/heap/allocs:bytes` every 2 ms and cancels the handler's context with cause `ErrMemoryBudget` once more than `MaxAllocBytes` were allocated since it started. `stop()` waits for the goroutine to exit, so none outlives the handler. | `ErrMemoryBudget` |
| **Retained-state audit** | After `New` and after every `Dispatch`, `stateSize` walks everything reachable from the globals: table keys, values, metatables and the **upvalues of Lua closures** (scripts often hide data in captured locals). Strings count their length; tables and entries add small constants. It stops as soon as the total passes `MaxStateBytes`, so the audit itself is bounded. | `ErrStateTooLarge` |

Details worth knowing:

- The allocation counter is **process-wide**. Other goroutines' allocations
  during a handler also count. With a 64 MB budget and ~100 ms handlers this is
  noise, but it is not exact attribution.
- A script can `pcall` away the abort error, so `protectedCall` checks
  `context.Cause` even when the call returned normally.
- A handler that both fails and leaves too much state returns both errors
  (`fmt.Errorf("%w; %w", ...)`), so `errors.Is` finds either.
- Timeout and memory errors are reported with a human-readable suffix; the Lua
  error object of an ordinary failure is returned as a plain error (for example
  `script:3: attempt to index a nil value`).

### What each sentinel means to the caller

| Error | Meaning | Runtime reaction |
| --- | --- | --- |
| `ErrTimeout` | The handler ran past its wall-clock budget. Holds the run loop for the full budget. | Counts toward the consecutive-timeout breaker. |
| `ErrMemoryBudget` | The handler allocated more than its budget. | Disables the script at once. |
| `ErrStateTooLarge` | The script keeps too much data in its variables between handlers. | Disables the script at once. |
| any other error | The script's own bug, or bad input (chat text and verb arguments come from other members). | Logged; neither trips nor resets the breaker. |
| `"script is closed"` | `Dispatch` after `Close` (not a sentinel). | Cannot happen in the runtime: closed scripts are removed from dispatch. |

## 5. Execution model and concurrency

- A `Script` has a mutex; `Dispatch`, `Verbs`, `TickSeconds` and `Close` take it.
  It makes accidental overlap safe, but the **design** is single-goroutine: the
  runtime's one run loop drives every `Script`, so there is no real contention
  and Lua code never runs concurrently with Lua code anywhere in the process.
- The `Emitter` and `Store` are called **from inside** a handler, on the run-loop
  goroutine. They must not call back into the same `Script`.
- `Close` takes the mutex, so it waits for a handler that is running and then
  frees the state. After `Close`, `Dispatch` returns an error. `Close` is
  idempotent.
- A handler's Lua error, timeout or budget violation comes back as the return
  value of `Dispatch`. A Go **panic** in a handler path is recovered and returned
  as `script panic: ...`. The `Script` is not discarded by the engine after an
  error or timeout; the caller decides whether to keep it (the runtime keeps it,
  except for the breaker cases in section 7).
- `New` also runs under the handler budget, so a top-level infinite loop is
  rejected at save time rather than at first event.
- The emit counter (`emits`, `capped`) is reset at the start of every protected
  call.

## 6. How it plugs into the rest of the program

```
 SSH session (internal/tui)             internal/service                       internal/storage/sqlite
 ---------------------------   -----------------------------------------   -----------------------------
 script / say / use /         WorldSession  -- WorldAccess interface        world_items.script(_enabled)
 examine / ignore ...   --->   WorldHub (publish/subscribe, ignore sets)     world_rooms.script(_enabled)
                               WorldScriptRuntime (ONE run-loop goroutine)   world_object_state
                                  |  owns every script engine                world_item_ignores
                                  v
                               internal/script  (this package)
```

### The runtime

`service.WorldScriptRuntime` (`internal/service/world_script.go`) owns every Lua
state. A single goroutine, `run`, executes hub events, due ticks and verb
requests. Hub events, lifecycle notices and requests are funnelled through the
`inbox` channel (1024 entries) as closures, in order; due ticks come from a ticker
(`TickCheck`, 1 s) that the loop selects on beside the inbox. Its state (`rooms`,
`limits`, `owners`) is touched only by that goroutine.
`NewWorldServiceWithConfig` creates it (`NewWorldScriptRuntime` registers it as
the hub's `WorldObserver`) and `WorldService.Close` stops it.

Tunables live in `WorldScriptConfig`; zero fields take the defaults in
`withDefaults`. Two seams exist for tests and change nothing in production:

- **Time.** `WorldScriptConfig.Clock` (default `clock.Real{}`) is the runtime's
  only time source: the tick ticker (created in `Start`), the output and budget
  buckets, `schedule`, `charge`, the stamps on messages the runtime publishes and
  on author-log lines. The engine's own handler timeout and allocation watchdog
  stay on real time. Runtimes are always built by `NewWorldScriptRuntime`, which fills the clock default in.
- **The engine.** `scriptEngine` / `scriptFactory` (`Dispatch`, `Verbs`,
  `TickSeconds`, `Close`); `*script.Script` satisfies it and `rt.compile` is the
  only place an engine is built (`loadObject`, the idle-room compile in
  `ItemVerbs`, `CheckSource`).

`WorldService.Sync` is a test-only barrier on the inbox; see section 10.

**Invariant: nothing a member does waits for the run loop.** Every command a
member can type returns without waiting for the loop, even if the loop is stuck in
a handler: `use` and `examine` only queue; `verbs` and `ScriptInfo.Verbs` read
stored data; saving a script compiles its source in the member's own goroutine
(`rt.compileLimited`: a throwaway engine with `nopStore` and `discardEmitter`,
touching nothing the loop owns, at most 2 at a time, waiting respects the
caller's context). `TestMemberCommandsDoNotWaitForTheRunLoop` wedges the loop
inside a handler and checks this. **The one exception** is lifecycle enqueues
(`Join`'s room activation, `Reload`, `Forget`): they must not be lost, so they are
lossless and wait for space, which can block only when the 1024-slot inbox is
full.

### The control record

Server-wide controls live in the database (`world_settings`, migration
`00009`): `scripting_enabled` (`1`/`0`, absent = on) and `script_epoch` (an
integer, absent = 0). `forumctl world scripts on|off|status` (and, in a later
step, the in-app admin commands) change them through `service.ScriptAdmin`. The
runtime reads both in one query (`GetWorldScriptControl`) at the start of every
`tick` (once per `TickCheck`; once more when the loop starts, and whenever
`rt.Refresh()` is called) and acts on a change:

- switched **off**: every room is deactivated (scripts closed), `loadRoom` loads
  nothing while off, and the state is cached in an atomic so `WorldSession`
  methods can return `ErrScriptingDisabled` from `setScript` (when enabling) and
  `UseItem` without a database call;
- switched **on**: every room that has occupants (`hub.activeRoomIDs()`) is
  loaded again from the database;
- **epoch** changed while on: every loaded room is reloaded. This is how any
  out-of-process change (a script disabled, a ban, a policy change) takes effect
  live. Whoever makes such a change bumps the epoch.

A poll that fails to read the record changes nothing (scripts keep running: it
fails open), but it is not silent: `WorldScriptConfig.Logf` (wired to the server
log in `internal/app`) gets one line when polling starts failing and one when it
recovers, not one per tick, and `ScriptingStatus` (`script-admin status` in the
app) carries `ControlFailingSince`/`ControlError` while it lasts. `forumctl`
reads the database itself and prints only the record.

### Per-room policy

`world_rooms.script_policy` (migration `00011`, a CHECK for the three values) is
`open` (default), `owner` or `off`. `script policy [value]` shows or sets it (room
owner or administrator; `SetScriptPolicy` reloads the room). It is enforced twice:
at **save/enable** (`setScript` refuses with `ErrScriptsRestricted`: under `owner`
only the room's owner may enable a script, not even an administrator, because the
script's last editor would not be the owner; under `off` nobody) and at **load**
(`loadRoom` does not load a script the policy keeps out and writes `not running:
<why>` to its log).
The stored flags are never changed by a policy, so setting it back restores
everything. Switching a script off is always allowed. There is one definition of
what a policy lets run, `service.ScriptMayRun`; the load and save checks, the
per-room cap and what members see all follow it. The per-room cap
(`CountRunnableWorldItemScripts`) counts only the scripts the policy lets run, so
strangers' quiet scripts cannot hold the owner's slots (its SQL is tested against
`ScriptMayRun`); the per-member cap does not depend on the policy. The service
computes `WorldItem.ScriptActive` (enabled, allowed by the policy, scripting not
switched off); `look` shows an enabled-but-inactive item as `(script not running
here)`, `examine` says the same, and verbs of such an item are neither listed nor
usable (`use` returns `ErrItemNotScripted`). `script show` says why it is not
running.

### Why scripts only run while a room has occupants

`WorldHub` (`internal/service/world.go`) calls the observer's `RoomActivated`
when a room gets its first subscriber and `RoomIdled` when it loses the last, and
`Observe` for every published event. The runtime builds a room's scripts on
activation and closes them on idle, so an empty room costs nothing and nothing
runs unattended. Lifecycle notices are queued losslessly (the sender waits for
space); ordinary events and `Examine` are dropped if the inbox is full.

```
 first member joins                              last member leaves
 -------------------                             --------------------
 WorldSession.JoinRoom                           subscription.Cancel
   hub.Join -> room had no subscribers             hub: room has no subscribers
   observer.RoomActivated(room)  (enqueue)         observer.RoomIdled(room)  (enqueue)
        |                                               |
        v  run loop                                     v  run loop
   activate(room)                                  still no Occupants?  then
     loadRoom: GetWorldRoomByID,                     deactivate(room)
       ListWorldItems                                  Script.Close() for each object
     for each enabled script:                          delete rt.rooms[room]
       loadObject -> rt.compile (script.New)       (memory stays in world_object_state;
       charge load time to the owner                output throttle, owner budgets and
       schedule first tick                          logs stay in memory)
```

`loadRoom` creates one `scriptObject` per enabled script (the room's own script,
then each item). `loadObject` wires in an `objectStore`, an `objectEmitter`, the
object's output throttle from `rt.limits`, and records the **owner** (an item's
`CreatorID`, a room's `OwnerID`). A script that fails to load is logged to its
author log and skipped.

### Store and Emitter implementations

- `objectStore` implements `Store` on `world_object_state(owner_kind, owner_id,
  key, value, updated_at)`. `Set` enforces `MaxStateKeys` (64) for new keys.
  `readOnlyStore` / `nopStore` / `discardEmitter` back the throwaway scripts used
  to list verbs of an idle room and to check source.
- `objectEmitter` implements `Emitter`. Every output call validates the text with
  `sanitizeWorldLine` (trimmed, non-empty, at most 1000 characters, no control
  characters), then takes a token, then publishes. A rejected line costs no
  token. Which bucket the token comes from depends on what the handler is
  answering: output emitted while a `verb` or `examine` event is being handled is
  a **reply** and uses the object's reply bucket; output during any other event
  (`tick`, `enter`, `leave`, `say`) uses the strict ambient bucket. The runtime
  sets `objectEmitter.reply` just around `Dispatch` for those two kinds
  (`WorldScriptRuntime.invoke`) and clears it however the handler ends.

### How output re-enters the hub

Script output goes through the same `WorldHub.Publish` (or `Tell`) as human
chat, as a `WorldMessage` with `fromScript: true` and `SourceItemID` set for item
scripts. The runtime's `Observe` ignores `fromScript` messages, so scripts never
hear scripts and cannot loop. Lines are shaped so a script can never impersonate
a member:

| Call | Line the room sees | Why it is unforgeable |
| --- | --- | --- |
| `room.say(t)` | `[name]: t` (`Username` is `"[name]"`) | `[` and `]` cannot occur in a username. |
| `room.emote(t)` | `* name t` | Emotes begin with a fixed `* ` marker. Human chat is always rendered `user: body`, never as an emote. |
| `room.tell(who, t)` | `* name whispers to you: t`, delivered only to `who` | Same marker. |

The object's name is chosen by a member and may contain `:`, so it is never the
first thing on a line. `sanitizeWorldLine` removes newlines and control
characters, so one message cannot become two lines or carry terminal escapes
(the TUI also strips control characters again before display).

### Persistence of source

Scripts live in the `script` and `script_enabled` columns of `world_items` and
`world_rooms` (migration `00004`); memory in `world_object_state`; per-member
ignores in `world_item_ignores` (`00005`). Later migrations add, in order:

| Migration | Adds |
| --- | --- |
| `00006_world_script_provenance` | `script_author_id` (0 only while a row has no script), `script_updated_at`, `script_disabled_reason` on items and rooms: who last saved a script, when, and why it is off (`disabled by <user>`, `disabled automatically: ...`, `disabled by an administrator: ...`, `scripting suspended by an administrator: ...`). Enabling records author and time and clears the reason; disabling keeps the author and time. |
| `00007_world_script_verbs` | `world_items.script_verbs`: a JSON array written at every save (`'[]'` = none); NULL, which only a never-scripted item has, reads as no verbs. |
| `00008_world_script_notices` | `world_script_notices` (per member, `read_at` NULL = unread, newest 50 kept, cascades with the member). |
| `00009_world_settings` | `world_settings(key, value)`: `scripting_enabled` (`1`/`0`, absent = on) and `script_epoch` (integer, absent = 0). |
| `00010_world_script_bans` | `world_script_bans` (deny list; cascades with the member). |
| `00011_world_room_script_policy` | `world_rooms.script_policy` (`open`/`owner`/`off`, CHECK constrained). |

The author log is **in memory only** (50 lines per object, 500 bytes each) and
resets on restart; what a restart does not lose is the disabled reason, the notice
and everything above.

### Notices, bans and the settings table

- **Notices.** When `trip` switches a script off (and the source-conditional
  disable actually changed a row) the runtime stores a notice for the script's last
  editor, else the item's creator, else the room's owner, and `hub.NotifyUser`
  shows it at once, one `* [notice] ...` line per connected session, marking it
  read. Otherwise it waits: `tui.NewProgram` adds unread notices to the welcome
  text and the `notices` command prints them; each is shown once. Administrator
  actions create notices the same way (a ban sends one, listing the scripts).
- **Bans.** A deny list: new members script at once. `ScriptAdmin.Ban` inserts the
  ban, switches off every enabled script the member last edited, notifies them and
  bumps the epoch; `setScript` refuses `enabled = true` from a banned member with
  `ErrScriptingSuspended` (switching off is allowed). `Unban` leaves their scripts
  off. Administrative mutations degrade safely: once any state is written the
  epoch is bumped on every exit path (and the in-process session still calls
  `Refresh`), `Ban` keeps switching off the remaining scripts when one fails and
  returns the partial list with the joined errors, and running it again is the
  retry (only scripts still on are switched off; a member already banned is told
  only about newly switched-off scripts). These are separate store statements, not a
  transaction. `Unban` bumps nothing: the ban row is read from the database at each
  enable, so no running room depends on it.
- **Settings.** `scripting_enabled` and `script_epoch` are read by the runtime's
  poll (see "The control record" above). Anything that changes script state out
  of process bumps the epoch; `service.ScriptAdmin`, built over the narrow
  `ScriptAdminStore`, is the one implementation used by `forumctl world scripts
  ...` and by the in-app `script-admin` commands (whose `WorldSession` methods
  re-check the admin capability and call `rt.Refresh()`).

### Authoring flow

```
 script write [item]  (TUI compose mode, draft kept on error)
   -> WorldSession.SetItemScript / SetRoomScript          internal/service/world_script_session.go
        setScript:  scriptTarget (creator or room owner/admin only)
                    length <= WorldScriptMaxLength (16 KiB)
                    if enabling: checkScriptCaps (per room / per creator)
                    runtime.CheckSource  (compile + run top level in a throwaway sandbox,
                                          in the caller's goroutine, at most 2 at a time;
                                          errors -> *ScriptError; returns the script's verbs)
                    store.SetWorld*Script
                    runtime.Reload(roomID)  (rebuilds the room's scripts if it is active)
```

`script enable` re-saves the stored source through the same path. A script that
the breaker disabled is re-enabled the same way.

### Verbs, `use`, `verbs`, examine

The global `verbs` table is the **single source** for both dispatch and listing:
`Script.Verbs()` reads it, and `Dispatch` looks the handler up in it.

- `verbs <item>` -> `WorldSession.ItemVerbs`: answers from the verb list stored
  with the script (`world_items.script_verbs`) with no runtime involvement.
- `use <item> <verb> args` -> `WorldSession.UseItem` is **fire-and-forget**, like
  `examine`. In the caller's goroutine it validates the actor, their presence, the
  item, that its script is enabled, the verb text (40 characters) and arguments (at
  most 16 of 500 characters, no control characters), and that the verb is one of
  the stored verbs (`ErrVerbUnknown`, instantly, for a typo). Then it queues a
  closure (never waiting: `ErrScriptBusy` if the inbox is full) and returns nil.
  The loop re-checks the live script and dispatches a `verb` event. Problems only
  the loop can see reach the invoker as a **system line** through `hub.Tell` (an
  emote with no speaker and no source item, so it is neither script output nor
  hideable with `ignore`):
  `* <item> is busy right now; try again in a moment.` (the owner's budget is spent),
  `* <item> did not respond (its script failed).` (the handler returned an error),
  `* <item> no longer responds to commands.` (the script is not running any more;
  `* <item> does not respond to "<verb>".` for a verb the live script lacks).
- `examine` -> `WorldSession.ExamineItem` -> `runtime.Examine` queues an
  `examine` event when the item has an enabled script and the examiner is in the
  room. It is fire-and-forget; the output arrives as ordinary room events.
- Output emitted by a `verb` or `examine` handler is a **reply** to a member and
  is throttled by the object's reply bucket rather than the ambient one (see
  section 7), so an item whose chatter has used up its ambient bucket still
  answers `use` and `examine`.

### Sequence: a human speaks and a script replies

```
 member's TUI      WorldSession      WorldHub                 run loop (WorldScriptRuntime)         Script (Lua)
      |  say hi         |                |                              |                                |
      |---------------->| sanitize       |                              |                                |
      |                 |--Publish------>| deliver to every subscriber  |                                |
      |                 |                |--Observe(msg)--> enqueue(f) --> inbox                         |
      |                 |                |   (not fromScript)           |                                |
      |                 |                |                              | handleEvent -> dispatch(obj)   |
      |                 |                |                              |  owner budget positive?        |
      |                 |                |                              |--Dispatch(Event{say})--------->|
      |                 |                |                              |                  on_say(ev) -> room.say("hello")
      |                 |                |                              |                 (per-handler emit cap)
      |                 |                |<--objectEmitter.Say----------+<-------------------------------|
      |                 |                |   sanitizeWorldLine; token bucket; build "[name]" message     |
      |<----------------------------------- Publish(fromScript, SourceItemID) skips users who ignore it  |
      |                 |                |--Observe: ignored (fromScript)                                |
      |                 |                |                              | charge elapsed time to owner   |
      |                 |                |                              | breaker bookkeeping; prune()   |
```

## 7. Resource and fairness controls

Defaults are from the code. "Config" names are fields of `WorldScriptConfig`
unless noted.

| Control | Default | Enforced in | When it trips |
| --- | --- | --- | --- |
| Handler timeout | 100 ms (`Timeout` / `Options.Timeout`) | `script.protectedCall` (context polled between instructions) | Handler aborted, `ErrTimeout`; counts toward the breaker. |
| Allocation budget | 64 MB per handler (`MaxAllocBytes`) | `script.watchAllocations` | Handler aborted, `ErrMemoryBudget`; script disabled immediately. |
| Retained state | 4 MB (`MaxStateBytes`) | `script.checkState` after load and every handler | `ErrStateTooLarge`; script disabled immediately. |
| Per-handler output cap | 5 calls (`MaxEmits`) | `Script.emitText` | Extra calls ignored; one log line. |
| Per-item output token bucket (ambient) | burst 5, one token per 5 s (`OutputBurst`, `OutputInterval`) | `objectEmitter.allow`, state in `rt.limits` (survives reload and idle) | Line dropped, never queued; log line on first drop and again only after recovery. `say`, `emote` and `tell` each take a token; invalid lines take none. Used for output during `tick`, `enter`, `leave` and `say` events. |
| Per-item reply token bucket | burst 5, one token per 1 s (`ReplyBurst`, `ReplyInterval`) | `objectEmitter.allow` (same state, second bucket) | Same rules, its own log line ("reply output throttled"). Used for any `say`, `emote` or `tell` emitted while a `verb` or `examine` event is handled. Independent of the ambient bucket in both directions; the per-handler cap and the owner CPU budget still apply. |
| Per-owner CPU budget | earns 50 ms/s, holds 500 ms, starts full (`OwnerCPUPerSecond`, `OwnerCPUBurst`) | `WorldScriptRuntime.dispatch` / `charge`, buckets in `rt.owners` | Events for that owner's objects are dropped (not queued) while the budget is at or below zero; the invoker of a verb is told "* <item> is busy right now; try again in a moment."; not a breaker failure. Load time is charged too. |
| Circuit breaker: timeouts | 5 in a row (`MaxConsecutiveTimeouts`) | `dispatch` / `trip` | Script closed, removed, `script_enabled` cleared in the database (only if the stored source is still the failing one). A success resets the count. |
| Circuit breaker: memory | first violation | `dispatch` / `trip` | Same, immediately. |
| Scripted items per room | 10 enabled (`MaxScriptedItemsPerRoom`) | `WorldSession.checkScriptCaps` (save time) | Save refused with `ErrTooManyScripts`. Room scripts are not counted. |
| Scripted items per member | 20 enabled, by creator, world-wide (`MaxScriptedItemsPerMember`) | `checkScriptCaps` | Same. Best effort: concurrent saves could slip one past. |
| Memory keys per object | 64 (`MaxStateKeys`) | `objectStore.Set` | `self:set` of a new key errors ("memory is full"). |
| Memory value / key size | 16 KiB JSON / 64 bytes | `script.apiSet`, `memoryKey` | Lua error. |
| Script source size | 16 KiB (`WorldScriptMaxLength`) | `setScript` | `ErrScriptTooLong`. |
| Output line | 1000 chars, no control chars | `sanitizeWorldLine` | Line rejected, logged, no token used. |
| Built-in call sizes | 64 KiB strings; `format` 32 conversions, width 99 | `script.bound*`, `strReplaceLiteral` | Lua error before the Go call. |
| Event backlog | inbox of 1024 | `WorldScriptRuntime.enqueue` | Ordinary events and `Examine` dropped when the loop is far behind. |
| Ignore (per member) | none by default | `WorldHub.Publish` / `Tell` | A member's ignored items' output is not delivered to that member. Items only. |

**Owner.** For an item, the member who created it (`WorldItem.CreatorID`); for a
room script, the room's owner (`WorldRoom.OwnerID`). All of an owner's objects,
in every room, spend one bucket. The cost is the wall-clock duration of each
`Dispatch` (and of the engine's construction at load), measured on the runtime's
clock and subtracted after the fact, so a handler
can overspend by up to its timeout and the balance may go negative. Buckets are
created when an owner's first object loads and deleted by `sweepOwners` (run each
tick) once they are full again and the owner has nothing loaded, so an overspent
bucket survives room reloads and idling but the map stays bounded.

**Why plain Lua errors do not count against the breaker.** A script's failure
inputs (chat text, verb arguments) come from other members. If any error counted,
anyone could switch someone else's honest script off by sending it bad input. A
timeout or a memory violation, by contrast, is expensive: it holds the shared run
loop for the whole budget, so those are the failures that justify disabling. A
plain error aborts in microseconds, is written to the author's log and is
otherwise ignored; it neither advances nor resets the count. Dropped events (budget
exhausted) never ran, so they are not failures either.

`tokenBucket` (`internal/service/token_bucket.go`) implements both the output
throttle and the owner budget. It never reads the clock (`take(now)`, `spend(now,
d)`, `positive(now)`, `full(now)`), uses integer credit with a carried
remainder so refill is exact, caps at capacity, ignores a clock that has gone
backwards, and uses 128-bit intermediate arithmetic so a huge jump cannot
overflow.

## 8. Security model and known limitations

The threat model is a member (or a group of them) writing scripts to annoy
others, exhaust the server or reach outside the sandbox. The design relies on
the sandbox surface being small and every long-running Go entry point being
bounded; these are the known gaps.

- **One run-loop goroutine for every room.** Fairness controls limit how much a
  member can take, but a slow script slows everyone for as long as it runs (up to
  the timeout). There is no preemption inside a Go call, which is why builtins
  are bounded.
- **Wall-clock accounting includes database waits.** `self:get`/`self:set` do
  SQLite round trips on the loop; a slow disk is charged to the script's owner
  and also delays other rooms. The owner budget measures wall time, not CPU time.
- **The allocation counter is process-wide**, so a handler can be blamed for
  other goroutines' allocations, and a handler that allocates a lot in one Go call
  is only caught afterwards.
- **The breaker's database write runs on the loop** (`trip` calls
  `Disable*Script`), so a stuck database delays everyone.
- **Script source is public to members**: any member who can see the room may
  read an item's or room's source, author and edit time (`ItemScript`,
  `RoomScript`); lists (`ListItems`, `GetItemBySlug`, `ListRooms`) still blank the
  source to stay light. Only the item's creator, the room's owner and
  administrators (`ScriptInfo.CanEdit`) may change, enable or disable a script or
  read its log, because the log can hold chat the script chose to record. **Any
  script in a room hears everything said there and can remember it**; a room with
  scripts is not private, which is why what a script does is open to read. Scripts
  never hear other scripts.
- **`getfenv` and `setfenv` remain** in the allowlist (gopher-lua base library).
  They only reach functions and tables inside the same sandbox, but they have not
  been audited for subtler abuse than reading and rewriting a script's own
  globals; treat them as a candidate for removal.
- **Ignore covers items only.** Room scripts produce messages with no
  `SourceItemID` and cannot be ignored.
- **The ordinary-error log and rate state are in memory** and reset on restart
  (the breaker's disable flag is persisted).
- **Dropped means gone.** Throttled output, over-budget events and a full inbox
  all drop work silently apart from the author log; scripts cannot rely on every
  event arriving.
- **A member can trigger replies at the reply rate.** `use` and `examine` are
  member-initiated, so the output they cause is allowed faster than ambient
  output (1 line/s, burst 5, instead of 1 per 5 s). That is bounded three ways:
  the per-object reply bucket (a crowd of members shares one bucket per item, so
  sustained reply output per item is at most 1 line/s however many people poke it, plus the burst),
  the per-handler cap of 5 emits, and the owner CPU budget, which every verb or
  examine handler is charged against. A reply bucket cannot be used to get extra
  ambient output: only output emitted *during* a verb or examine event is a
  reply, and the mark is cleared when the handler returns.
- Five back-to-back 100 ms timeouts consume the owner's whole 500 ms burst, so
  with the defaults the timeout breaker can fire only just before the budget runs
  out. If events are dropped in between, the timeout count simply waits (dropped
  events neither advance nor reset it) and the breaker fires once the budget
  refills and the script runs again.

## 9. How to extend safely

### Add an API function to `self` or `room`

1. Implement it in `installAPI` (`script.go`) as a closure over `*Script`. Use
   `L.Check*` for arguments; raise errors with `L.RaiseError`/`L.ArgError`.
2. If it can reach the outside world, add a method to the `Emitter` or `Store`
   interface and implement it in `service.objectEmitter`/`objectStore` **and** in
   `discardEmitter`, `nopStore`, `readOnlyStore`, and the test `recorder` /
   `memStore`.
3. Anything that allocates or loops must be bounded before it runs (see below),
   and anything that produces output must go through `emitText`'s per-handler cap
   and `sanitizeWorldLine` + the token bucket in the runtime.
4. If it adds a global or table key, update the expected key sets in
   `TestSandboxExposesOnlyAllowlistedFunctions` (only needed for library tables).
5. Document it in the top-level `README.md` Scripting section.

### Add an event kind

1. Engine: add the kind to the `switch` in `Dispatch` (the handler name is
   `on_<kind>`), to `Event`'s comment, and add any new fields to `eventTable`.
2. Runtime: translate the source into `script.Event` in
   `WorldScriptRuntime.handleEvent` (hub events), `tick`, or a new entry point
   that calls `dispatch`. Hub events reach the runtime only through `Observe`,
   which today forwards enter, leave and human say. Remember `fromScript` messages
   must not be fed back.
3. Decide how a refused event behaves under the owner budget (it is dropped by
   `dispatch`) and whether a caller needs a result.
4. Tests in `script_test.go` (engine) and deterministic runtime tests on the kit
   in `internal/service` (see section 10); only add to `internal/e2e` if the
   behaviour needs real Lua and real SQLite together. Docs in the top-level README
   and this file.

### Add or expose a builtin

The rule: **it must be bounded before the Go call starts.**

1. Prefer not to expose it. If you must, add it to the allowlist
   (`allowedGlobals`/`allowedString`/...) and update `expectedKeys` in
   `TestSandboxExposesOnlyAllowlistedFunctions`.
2. Work out the worst-case time and memory of one call on hostile arguments. If it
   is not tiny, add a `bound*` check and register it with `wrapBounded`, or write
   your own implementation (as `strFindLiteral` does).
3. Add a regression test in the style of `TestBacktrackingPatternsCannotWedgeTheRuntime`
   using `newUnclosed` and `dispatchWithin`, so a wedged builtin fails in 2 s
   instead of hanging the test binary.
4. If the function can return or build large values, make sure the retained-state
   audit and allocation watchdog still see them.

### Change a limit

1. Change the default in `withDefaults` (service) or the `default*` constant
   (script), and the field comment.
2. Update the table in [section 7](#7-resource-and-fairness-controls), the
   top-level `README.md` "Limits" paragraph, and the design doc if you keep one.
3. Update or add tests. Tests shrink durations through `WorldScriptConfig`; do
   not make a test depend on a default being large or small unless it sets it.
4. If the limit changes what a *valid* script can do (a size, a count), say so in
   the commit message.

## 10. Testing guide

**No test sleeps.** A sleep is either too short (flaky) or too long (slow), and
it hides what the test is waiting for. `internal/testhygiene` (an ordinary test,
so `go test ./...` runs it) parses every `_test.go` in the module and fails on
any `time.Sleep`, resolving an aliased or dot-imported `time` and flagging a
reference like `f := time.Sleep` as well as a call. The only escape is a
searchable comment with a reason, on the same line or the line above:
`time.Sleep(d) // sleep-ok: <reason>`. There are none. The tools below exist so
you never need one.

There are four layers, and a test belongs in the lowest one that can show the
behaviour:

| Where | What it covers |
| --- | --- |
| `internal/script/script_test.go` | Engine: sandbox contents, bounded builtins, timeouts, allocation budget, retained state, memory/JSON, verbs, ticks. Helpers: `memStore`, `recorder` (captures `says`, `emotes`, `tells`, `logs`), `mustNew`, `newWith` (custom options), `newUnclosed` + `dispatchWithin` (fail fast if a builtin wedges), `runTick`. |
| `internal/clock/clock_test.go` | `clock.Fake`: tick order, `Advance` vs `Elapse`, stopped tickers, concurrency. |
| `internal/service/*_test.go` (the **service kit**) | **All runtime and session logic**, with no Lua, SQLite or sleeping: `world_script_kit_test.go` is the kit; the `world_script_{cpu,breaker,throttle,ticks,lifecycle,reply,verbs,control,notice,policy}_test.go` files cover the owner budget, circuit breaker, throttles, ticks, activation, verbs, the control record, notices and policy; `world_script_session_test.go` covers who may read, change and administer scripts (strangers, creators, owners, administrators, bans, targets, caps, ignores) on a `WorldSession`; `world_script_responsive_test.go` and `world_script_runtime_test.go` cover the "nothing waits on the loop" invariant and `Sync` on a started runtime. Also `token_bucket_test.go`, and the white-box `world_script_budget_test.go`, `world_script_prune_test.go`, `world_hub_ignore_test.go`. See "The service test kit". |
| `internal/storage/sqlite/*_test.go` | **The store only**: SQL and persistence rules of `*Store` methods, seeded through the store's own exported methods (`world_store_{scripts,admin,ignores}_test.go` and `world_store_helpers_test.go`): provenance columns, the source-conditional disable and verb backfill, `script_verbs` NULL vs `[]`, control record and epoch, bans, notices (insert, prune, cascade), the policy CHECK, enabled-script counts, ignore rows and cascades, migrations. They never build a `WorldService`. |
| `internal/e2e/*_test.go` | **The small real-stack suite** (about a dozen tests): real Lua, real SQLite, hub and runtime behind real `WorldSession`s, using only exported APIs: what no fake can show (a hostile item name cannot forge a chat line, a real timeout or memory violation trips the breaker and the database remembers, a second service on the same file after a "restart", a change through a second database handle reaching the running service, policy and ban through real sessions). Keep it small. |
| `internal/tui/*_test.go` | Terminal commands against a fake `WorldAccess` (`scriptWorld`): commands, completion, help (including that every example in `help scripting` compiles and behaves and every command it names exists). |

Two guards in `internal/testhygiene` keep the layout honest, both ordinary tests
that parse every `_test.go` with `go/ast`: the **sleep guard** above, and the
**layering guard**, which fails if a test in `internal/storage/sqlite` references
`NewWorldService` or `NewWorldServiceWithConfig` (the exception list, with
`world_test.go` and `world_authorization_test.go`, is pre-existing debt to rehome;
the guard also fails if a listed file stops needing the exemption).

### Waiting for the runtime: `WorldService.Sync`

The runtime's inbox is a FIFO drained by one goroutine, and every producer
(`Publish`/`Observe`, `Join`/`Cancel`, `Examine`, `Reload`, `Forget`) enqueues
*before* the call that caused the work returns. So a no-op closure sent through
the same inbox is a barrier: `WorldService.Sync(ctx)` returns only after
everything sent earlier has been handled, and whatever that produced is already
in subscribers' buffered `Events` channels (delivery is synchronous). It does not
cover ticks (those come from the clock, below) or events dropped because the
inbox was full. Production code never calls it.

In `internal/e2e`, `w.sync()` wraps it and `drain(sub)` returns, without
blocking, whatever is queued on a subscription. The idiom replaces every "sleep
and hope" and every timed collection window:

```go
w.say(w.alice, "anyone?")
w.sync()                                    // the runtime has handled the say
if got := scriptLines(drain(alice), "bot"); len(got) != 0 { t.Fatalf(...) }
if n := w.counter(item, "calls"); n != 1 { t.Fatalf(...) }   // exact, not ">= 1"
```

"Nothing happens" is now a real assertion: after the barrier there is nothing
left that could still be about to happen. `mustFind(t, msgs, what, match)` is the
positive counterpart. Harness (`internal/e2e/harness_test.go`): `newWorld(t,
tweak...)` (a room owned by alice with members alice, bob, carol and the
administrator dave, seeded through `Store.CreateInvite`/`CreateUser`), `w.item(name,
src)` (as bob), `w.itemAs(session, ...)`, `w.join(session)`, `w.say(session, text)`,
`w.scriptLog`, `w.counter`, `w.startService()` (a second service on the same
database, as after a restart), `scriptLines`.

### Time: `internal/clock`

The runtime reads time only through `WorldScriptConfig.Clock` (default
`clock.Real{}`): its tick timer, budget and throttle refills, scheduling, and the
timestamps and log lines it produces. The script engine's own handler timeout
and allocation watchdog stay on real time on purpose (they police real CPU).

`clock.Fake` moves only when the test says so, in two ways that must not be
confused:

- `fake.Advance(d)` is time passing *between* events. It moves `Now` to the end of
  the step, then delivers each due ticker tick in chronological order through a
  blocking, unbuffered send, so when it returns the run loop has received every
  tick and a following `Sync` is ordered after them. `Now` is constant during the
  step (see the type comment for why). Never call it from the goroutine that
  receives the ticks. In the e2e tests, `w.advance(d)` is `sync`, `Advance`,
  `sync`: the first sync makes sure a freshly loaded script scheduled its first
  tick from the time the test sees.
- `fake.Elapse(d)` is time passing *inside* an operation. It moves `Now`, never
  blocks and never delivers ticks, so it is safe to call from the loop itself:
  this is how a fake engine says "this handler took 60 ms". Tick boundaries it
  crossed are delivered by the next `Advance`.

```go
w := newWorld(t)                            // a fake clock; w.clock is the *clock.Fake
w.item("counter", `tick = 1  function on_tick() self:set("n", (self:get("n") or 0) + 1) end`)
w.join(w.alice)
w.advance(3 * time.Second)                  // three ticks, instantly
// w.counter(item, "n") == 3; advance a minute after everyone leaves and it is still 3
```

A real Lua handler takes no fake time, so a fake clock cannot exhaust a CPU
budget end to end. That is what the engine seam is for.

### The service test kit (`package service`)

`scriptEngine` / `scriptFactory` (`world_script.go`) are the runtime's only way
to build a script; `*script.Script` is the production implementation and the
runtime's `newScript` field is the seam. The kit
(`world_script_kit_test.go`) supplies:

- `fakeStore`: an in-memory `WorldStore` embedding the nil interface, so any
  method the runtime should not reach panics. It has the real store's
  source-conditional `Disable*` semantics and helpers to add rooms and items
  with scripts and owners and to inspect the "database".
- `fakeEngine` built from a `*fakeScript` behaviour: per-source `verbs`/`tick`,
  `loadErr`/`loadCost`, a `cost` (fake time per dispatch) and a `run(ev, out)`
  body that can call `out.Say/Emote/Tell/Log` and return any error
  (`timeoutErr()`, `script.ErrMemoryBudget`, `errPlain`, ...). Engines record
  every event and every `Close`, so tests assert exactly what ran, what was
  dropped, and that scripts are closed on idle, trip and reload. `k.slow(cost,
  kinds...)` is a handler that takes fake time only for some event kinds.
- A runtime that is **never started**: the test goroutine is the run loop. The
  hub still enqueues closures on `rt.inbox` exactly as in production; `k.pump()`
  runs them in order until the inbox is empty. `k.use` queues a verb through
  `rt.UseItem` and pumps, so the run loop's answer is a system line to read with
  `systemLines(sub)`; `k.verbs` and `k.check` run the (loop-free) throwaway compile
  on a helper goroutine while pumping, so every closure still runs on one
  goroutine. `k.joinSession(room, user)` gives a real `WorldSession` that has
  joined the room (its `UseItem` is where the synchronous checks live).
  `k.advance(d)` steps the fake clock and feeds its ticker to `rt.tick`.
  Fixtures: `k.join`, `k.leave`, `k.say`, `k.examine`, `scriptLines(sub)`,
  `k.logOf`, `k.engineOf(src)`. The fake store and engine factory are safe to call
  from several goroutines, because compile checks run in members' goroutines. You
  can also call loop-owned methods directly (`rt.activate`, `rt.tick`, `rt.reload`,
  `rt.deactivate`).

```go
k := newKit(t)
k.store.addRoom(1, "Workshop", kitAlice)
src := k.script(k.slow(300*time.Millisecond, "say"))     // each say costs 300 ms of fake time
k.store.addItem(1, 10, "burner", kitBob, src)
k.join(1, "alice")
k.say(1, "alice", "go"); k.say(1, "alice", "go"); k.say(1, "alice", "go")
// the third event was dropped: bob's 500 ms burst is spent (balance -85 ms)
k.advance(1700*time.Millisecond)                          // balance exactly zero: still dropped
k.advance(time.Millisecond)                               // positive again: the next say runs
```

When you write a test here, make it able to fail: temporarily break the
production behaviour (skip the budget check, make a plain error count as a
timeout, make the throttle never refill) and watch the test go red before you
trust it.

**End-to-end tests** in `internal/e2e` use the fake
clock by default (`w.clock`); a test that needs real time installs its own via
`tweak` (`c.Clock = clock.Real{}`) and then must not wait for it. Shrink limits
through `WorldScriptConfig` (`Timeout`, `OutputBurst`, `MaxConsecutiveTimeouts`,
...), keep real-Lua timeouts short (`20ms` is plenty), and prefer an assertion
that does not depend on machine speed (a one-nanosecond budget instead of a
calibrated busy loop). Under `-race` gopher-lua runs many times slower.

**A fake-clock bucket test** builds the bucket with a start time, then passes the
times to the methods:

```go
b := newOutputBucket(5*time.Second, 5, epoch)
for i := 0; i < 5; i++ { b.take(epoch) }          // drain the burst
if b.take(epoch.Add(4999 * time.Millisecond)) { t.Fatal("token appeared early") }
if !b.take(epoch.Add(5 * time.Second)) { t.Fatal("no token after one interval") }
```

**A sandbox-escape or regression test** compiles a hostile script with a short
timeout and runs it under a deadline, so failure is a clear message and not a hung
`go test`:

```go
s := newUnclosed(t, `function on_tick() local _ = ("a"):rep(1e9) end`)
if err := dispatchWithin(t, s); err == nil { t.Fatal("expected an error") }
```

Run:

```sh
go build ./... && go vet ./... && go test ./... && gofmt -l internal cmd   # gofmt must print nothing
go test -race ./...
go test -race -count=3 ./internal/storage/sqlite/ ./internal/script/ ./internal/service/ ./internal/clock/ ./internal/tui/ ./internal/e2e/
```
