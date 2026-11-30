# World scripting: a MOO-style programmable world

## Goal

Let members shape the `world` at runtime — no code deploys, no admin in the
loop. The world should feel *inhabited*: things in a room can notice what
happens around them and act on their own. A member should be able to build a
talking parrot, a guestbook, a vending machine, or a haunted room, attach it to
something, and have everyone who walks in experience it.

The vehicle is embedded **Lua**: small, easy to sandbox, and familiar enough
that a non-programmer can copy an example and tweak it.

This document is a medium-level design. It names the real types it builds on,
sketches the execution and safety model, and shows what the Lua would look like.
It does not spell out every function signature.

---

## Where this fits the code we already have

Grounding, so the plan stays honest about what exists:

- `service.WorldRoom`, `WorldDoor`, `WorldItem` — persistent, in SQLite
  (`internal/storage/sqlite/world.go`, migration `00002_world.sql`).
- `service.WorldHub` — **process-local** live state. `JoinRoom` returns a
  `WorldSubscription{Occupants, Events <-chan WorldMessage, Cancel}`; `Say`
  calls `hub.Publish(WorldMessage{...})`, which fans the message out to every
  subscriber's channel.
- The TUI (`internal/tui/world.go`, `tui.go`) joins a room on navigation
  (`syncWorldPresence`), and renders each `worldEventMsg` as one sanitized line
  (the PR B fix).

Two facts drive the whole design:

1. **`WorldHub.Publish` is the one chokepoint every room event passes through.**
   A script is, mechanically, just *another subscriber* to a room — and when it
   acts, it *publishes* like any other speaker. We don't need a new event bus.
2. **Chat is ephemeral and there are no enter/leave events yet.** `Join` tracks
   occupancy but publishes nothing. Scripting needs richer events, so the first
   real plumbing change is widening what flows through the hub.

---

## The core model

### Scripts are server-side world actors, not per-session code

A parrot is **one** entity shared by everyone in the room. Its script therefore
runs **once, server-side**, inside the world service — not inside any member's
terminal session. Sessions stay dumb: they only ever receive the resulting
`WorldMessage`s, exactly as they receive another person's `say` today.

Consequences that make the world feel alive:

- The parrot keeps talking when others are in the room even if *its author is
  offline*. The world doesn't go dark when people log off.
- There's one authoritative copy of the parrot's memory, not one per viewer.

A new component owns this: a **`WorldScriptRuntime`** living alongside the hub in
`WorldService`. It owns the Lua states, subscribes to hub events for active
rooms, drives timers, and publishes script output back through the hub.

### Lazy activation: scripts run where people are

The runtime only activates a room's scripts while the room has at least one
occupant (the hub already knows occupancy). A parrot in an empty room costs
nothing; it "wakes up" when someone enters and goes quiet when the last person
leaves. This bounds cost to where attention is, and reinforces the fiction that
things react *to people*.

### What can hold a script?

A script is **optional behavior on objects that already exist** — not a new kind
of object. Two carriers:

- **Rooms** — room-level scripts react to anyone entering, leaving, or speaking,
  and set ambiance.
- **Items** — the existing `world_items`. A script is just an optional property
  of an item; **an item with no script is exactly today's item.** The parrot, the
  guestbook, and the vending machine are all ordinary items that happen to carry
  behavior.

This is deliberate. An earlier sketch of this design proposed a separate
"scriptable thing" type alongside dumb items, but that only duplicates a type we
already have: an item is already a named, described object placed in a room by
someone, with its own permission rules — a script is just behavior layered onto
that. A parallel type would mean two near-identical tables, service method sets,
filesystem objects, and command sets, differing by one column, which is exactly
how fields drift out of sync. Following the MOO instinct — *everything is an
object; behavior is a property an object may or may not have* — "place a rock
with a description" stays trivial (an item with an empty script), and there is
one object model to learn, extend, and secure.

---

## The event / hook model

A script is a Lua chunk that *defines handlers*. The runtime calls a handler
when the matching event happens in the object's room. Everything the script
learns about the world arrives as a handler argument; it cannot reach out and
read the world arbitrarily.

Handlers a script may define (all optional):

| Handler | Fires when | `ev` carries |
|---|---|---|
| `on_enter(ev)` | someone enters the room | `ev.actor` |
| `on_leave(ev)` | someone leaves | `ev.actor` |
| `on_say(ev)` | someone speaks in the room | `ev.actor`, `ev.text` |
| `on_examine(ev)` | someone present in the room `examine`s this item | `ev.actor` |
| `on_tick(ev)` | a timer the script registered elapses | `ev.now` |

Custom commands on an item are **verbs**, declared separately as a table mapping
a verb name to its handler:

```lua
verbs = {
  sign = function(ev) ... end,   -- ev.actor, ev.args, ev.now
  buy  = function(ev) ... end,
}
```

A member runs one with `use <item> <verb> [args...]`, and `verbs <item>` lists
what an item supports. The advertised list and the dispatch come from the *same*
table — the runtime calls `verbs[name]` to run a verb and iterates the table's
keys to enumerate them — so what an item claims to support can never drift from
what it actually handles.

`ev.actor` is a **name string**, never an internal user id or profile. Scripts
see what a person in the room could see — public speech and presence — and
nothing more.

`on_examine` is fire-and-forget: `examine` returns the item's description at
once and queues the event for the script, whose `room.tell`/`room.say` output
arrives a moment later like any other room line. Someone who is not in the room
(for example reading the item through the filesystem) just gets the description.

Timers are declared, not spun up by the script: a top-level `tick = 30` means
"call `on_tick` roughly every 30 seconds while the room is active." The runtime
owns the clock, so a script can't busy-spin a timer.

---

## The Lua sandbox: what a script can touch

The engine installs a **deliberately small** global environment, built as an
explicit allowlist: after the Lua libraries are opened, every name that is not
on the list is removed, and a test pins the exact set so a library upgrade
cannot widen it silently. `os`, `io`, `debug`, `coroutine`, `require`,
`load`/`loadstring`/`dofile`, `print` and `collectgarbage` do not exist.

**There is no pattern matching.** The handler timeout can only stop the VM
*between* instructions; it cannot interrupt a single call into a Go builtin, and
Lua patterns can be made exponential (`("a"):rep(5000):find(".-.-.-.-.-.-b")`
runs for minutes). Because one goroutine runs every script, such a call would
freeze all scripting. So:

- `string.match`, `string.gmatch`, `string.gsub` (and `gfind`, `dump`) are
  removed.
- `string.find(s, needle [, init])` is a **literal** search: `.`, `-`, `%` and
  friends mean themselves. It returns the 1-based `start, end`, or `nil`.
- `string.replace(s, old, new)` replaces every literal occurrence of `old`
  (which must not be empty). A result longer than 64 KB is an error.
- `string.rep`, `table.concat` and `string.replace` refuse results over 64 KB,
  and `string.format` rejects widths or precisions above 99 and `*`/`[n]`
  specifiers, for the same reason.
- `string.sub`, `byte`, `char`, `len`, `lower`, `upper`, `reverse`, the
  `table` functions `insert`, `remove`, `sort`, `getn`, `maxn`, and `math`
  (with a per-script `math.random`) are available.

A script gets these plus a curated world API:

```
self            -- the object the script is attached to
  self.name            -> display name
  self.room            -> current room's name
  self:get(key)        -> stored value (persistent, see below)
  self:set(key, value) -> store a value (tables allowed; JSON under the hood)

room            -- the room the object sits in (scoped; no other room reachable)
  room.say(text)           -- speak, attributed to this object
  room.emote(text)         -- "The parrot ruffles its feathers."
  room.tell(actor, text)   -- a private line to one present person
  room.occupants()         -> array of names currently present

log(text)       -- append to an author-only debug log (never broadcast)
```

Notably **absent**: any filesystem, network, clock-you-control, other rooms,
other users' data, or a way to persist global mutable state outside `self`'s
store. Memory lives in the per-object store and nowhere else, which keeps a
script's blast radius equal to its own object.

`room.say`/`emote`/`tell` publish through the **same `WorldHub.Publish` path**
that human `say` uses, so script output passes the **same sanitizer** (PR B):
scripts can't forge newlines, strip prefixes, or inject control sequences any
more than a person can. Length and single-line rules are reused verbatim.

---

## Safety and resource limits

User code is hostile by default. The runtime enforces:

- **Wall-clock timeout** per handler (100 ms by default). The VM polls a context
  between instructions, which stops `while true do end` even inside `pcall`.
  The failure is reported as a timeout.
- **Allocation budget.** While a handler runs, a watchdog polls the process's
  allocation counter and aborts the handler once it has allocated more than
  64 MB (this catches `s = s .. s` loops and table hoards inside one handler).
  The counter is process-wide, so other goroutines' allocations count too; the
  budget is large enough that this is only noise.
- **Retained-state cap.** After every handler (and after load), the engine walks
  everything reachable from the script's globals, including the upvalues of its
  functions (so data kept in `local` tables is seen), and fails the script if it
  retains more than about 4 MB of data. State persists between handlers, so this
  bounds what a script can keep alive.
- **Bounded builtins**, as described above: nothing a script can call may run
  for long or allocate without limit in a single Go call.
- **Output throttling (token bucket).** At most 5 `room.say`/`emote`/`tell`
  calls per event, and per object a bucket of 5 tokens that earns one token every
  5 seconds (`OutputBurst`, `OutputInterval`); every output call takes one token.
  A line that finds no whole token is **dropped on the spot**: there is no queue
  and no delayed delivery, so nothing accumulates. The bucket belongs to the
  object, so reloading a script or leaving and re-entering the room does not
  refill it. A line rejected by the sanitizer costs no token. The first dropped
  line is noted in the script log, and again only after the bucket has recovered
  and run dry again. Scripts that want to say several things should say one line.
- **Replies have their own bucket.** Output emitted while a `verb` (`use`) or
  `examine` event is being handled is a reply to a member, and takes a token from
  a second bucket per object (5 tokens, one more per second; `ReplyBurst`,
  `ReplyInterval`) instead of the strict one above. Output during `tick`,
  `enter`, `leave` and `say` events still uses the strict bucket. The two are
  independent in both directions, the reply bucket survives reloads like the
  first, the 5-calls-per-event cap and the owner CPU budget still apply, and a
  dropped reply is noted once per episode in the script log
  ("reply output throttled").
- **Per-owner CPU budget.** Limits that are per *object* let a member multiply
  their cost by owning many items (20 items each burning 55 ms per chat line, all
  under the timeout, cost the room over a second per line). So handler time is
  charged to the object's **owner**: an item's creator (`WorldItem.CreatorID`) or
  a room's owner (`WorldRoom.OwnerID`). Each owner has one bucket
  (`OwnerCPUBurst` 500 ms, starting full, earning `OwnerCPUPerSecond` 50 ms per
  second) that the wall-clock duration of every `Dispatch`, and of `script.New`
  at load, is subtracted from. Wall-clock, because the run loop is serial and DB
  waits inside `self:get/set` block it as much as computing does. The bucket may
  go negative (a handler overspends by up to its timeout). While it is at or
  below zero the owner's events are **dropped** (never queued): the handler does
  not run, a tick still reschedules, `use` returns `ErrScriptBusy` ("that item is
  busy right now; try again in a moment"), `examine` just does nothing, and the
  script log notes it once per exhaustion. Dropped events are not failures for
  the circuit breaker. Buckets live on the runtime keyed by user ID; one is
  dropped once it is full again and the owner has nothing loaded, so the map stays
  bounded without letting a room reload wipe a debt.
- **Ignoring (per member).** `ignore <item>` / `unignore <item>` / `ignored`.
  Every script-originated `WorldMessage` carries `SourceItemID` (0 for room
  scripts, which therefore cannot be ignored), and `WorldHub.Publish`/`Tell`
  skip delivery to users whose live ignore set contains it. The set is loaded
  from `world_item_ignores` when a user's first subscriber joins, updated at
  once by `IgnoreItem`/`UnignoreItem` (so every session sees it) and dropped
  when their last subscriber leaves. Human chat, enter and leave are never
  filtered.
- **Automatic disabling.** A script whose handlers time out 5 times in a row is
  disabled: it stops receiving events, the reason is written to its script log,
  and the disabled state is saved in the database, so it stays off after a
  restart. Only expensive failures count. Ordinary Lua errors abort in
  microseconds and are just logged (they neither advance nor reset the count),
  because chat text and verb arguments come from other members and must not let
  anyone switch a script off. Any successful handler resets the count. Exceeding the allocation
  budget or the retained-state cap disables a script immediately. The author
  turns it back on by saving it again (`script write`, `script edit`) or with
  `script enable`. The source is never modified.
- **Caps.** A room may hold at most 10 enabled scripted items, and one member
  may be the creator of at most 20 across the whole world. Saving a script that
  would exceed either fails with a message saying which limit was hit; disabling
  or removing a script frees a slot. The check is best effort under concurrent
  saves.
- **Serial execution.** Scripts run one at a time on the runtime's goroutine,
  never on a session goroutine; a runaway script cannot freeze a member's
  terminal.
- **Attribution + kill switch.** Every script records its author. Room owners
  can remove any item in their room; admins have a global disable. Abuse is
  traceable to a member, exactly like a forum post.
- **Output cannot impersonate people.** Spoken lines are shown as
  `[name]: text` (usernames cannot contain brackets); emotes and private
  whispers always begin with `* `, so a script's name can never be the start of a
  line that looks like a member's.

**Privacy.** A script in a room hears everything said there (and every enter and
leave) and can store it with `self:set`. Anyone who can attach a script to an
item in a room, or to the room, can therefore read what is said in it. Treat a
room that contains scripted items as not private.

Permission to *edit* a script mirrors existing rules: the item's creator, the
room owner, or an admin — the same shape as `requireRoomOwnerOrAdmin` and the
item-creator check in `WorldSession.DeleteItem`.

---

## How the parrot actually hears (the mechanism)

This is the question the parrot raises, answered concretely.

1. **Hearing.** When the room becomes active, the runtime calls
   `hub.Join(roomID, ...)` for the parrot, just like a session does. The parrot
   is now a subscriber: every `WorldMessage` published in the room lands on its
   channel. The runtime reads that channel and, for a `say`, calls the parrot's
   `on_say(ev)` with `ev.actor = "mallory"`, `ev.text = "<sanitized body>"`.
   The script never touches the hub, the channel, or other subscribers — it just
   receives a plain Lua table.

2. **Remembering.** `on_say` appends the phrase to a list in the parrot's
   **persistent store** (`self:set`). The store is a new table,
   `world_object_state(object_id, key, value)`, where `value` is JSON. This is
   how memory survives restarts and stays shared across viewers. The script caps
   the list so storage can't grow without bound.

3. **Speaking up.** A declared `tick` makes the runtime call `on_tick` on a
   timer. The handler picks a remembered phrase and calls `room.say(...)`, which
   publishes a `WorldMessage` attributed to the parrot — delivered to every
   session in the room through the ordinary path.

```lua
-- A parrot. Attach to an item; set tick to 45s.
tick = 45

local MAX = 40  -- remember at most 40 phrases

function on_say(ev)
  -- Ignore the parrot's own squawks and very short utterances.
  if ev.actor == self.name then return end
  if #ev.text < 4 then return end

  local heard = self:get("heard") or {}
  table.insert(heard, ev.text)
  while #heard > MAX do table.remove(heard, 1) end  -- keep the most recent
  self:set("heard", heard)
end

function on_tick(ev)
  local heard = self:get("heard") or {}
  if #heard == 0 then return end
  local phrase = heard[math.random(#heard)]
  room.say("Rawk! " .. phrase .. " Rawk!")
end
```

Note that this means *any* script in a room can hear everything said there and
can remember it; see the privacy note under the resource limits.

**Should we allow this?** It's worth a deliberate decision, because a parrot
replays people's words. Our read: **yes, with the guardrails above**, because
the parrot only ever repeats *public speech from the room it lives in* — words
every occupant already heard — never private messages, never other rooms, never
anything a person present couldn't already have copied down. Rate limiting stops
it becoming a megaphone, sanitizing stops it forging lines, and attribution plus
the room owner's remove power make a hostile parrot a moderation problem, not a
technical one. If that still feels too sharp, a lighter default is to have
`on_say` receive only words the speaker explicitly directs at the object (a
verb, below) rather than ambient speech — but that loses most of the magic.

---

## More scenarios

### A guestbook (verbs + an examine override)

A `sign` verb records a signature; `use guestbook sign <text>` routes to it.
Examining it lists signatures instead of a static description.

```lua
verbs = {
  sign = function(ev)
    local entries = self:get("entries") or {}
    table.insert(entries, { who = ev.actor, note = table.concat(ev.args, " ") })
    while #entries > 100 do table.remove(entries, 1) end
    self:set("entries", entries)
    room.emote(ev.actor .. " signs the guestbook.")
  end,
}

function on_examine(ev)
  local entries = self:get("entries") or {}
  if #entries == 0 then
    room.tell(ev.actor, "The guestbook is blank. Be the first to `sign` it.")
    return
  end
  -- Every room.tell takes a token from a bucket (replies to `examine`/`use` use
  -- a separate one: burst of 5, one more per second), so send ONE line, not one
  -- per entry.
  local parts = {}
  for i = math.max(1, #entries - 2), #entries do
    parts[#parts + 1] = ("%s: %s"):format(entries[i].who, entries[i].note)
  end
  local line = "Latest entries - " .. table.concat(parts, " | ")
  room.tell(ev.actor, line:sub(1, 900)) -- lines are limited to 1000 characters
end
```

### A vending machine (verbs with arguments + per-user cooldown)

Shows argument handling and using the store to rate-limit *per person*, so one
member can't drain it. An object may keep at most 64 memory keys, so the
cooldowns live in a single `last` table (member -> time of last purchase) and
entries older than the cooldown are pruned on every purchase; the table never
holds more people than bought within the last minute, far below the 16 KB value
limit.

```lua
local STOCK = { cola = "a frosty cola", chips = "a crinkly bag of chips" }
local COOLDOWN = 60

verbs = {
  buy = function(ev)
    local choice = ev.args[1]
    if not STOCK[choice] then
      room.tell(ev.actor, "It only stocks: cola, chips.")
      return
    end

    -- Forget everyone whose cooldown has expired.
    local last = self:get("last") or {}
    local expired = {}
    for who, when in pairs(last) do
      if ev.now - when >= COOLDOWN then expired[#expired + 1] = who end
    end
    for _, who in ipairs(expired) do last[who] = nil end

    if last[ev.actor] then
      self:set("last", last)
      room.tell(ev.actor, "The machine whirs but gives nothing. (wait a bit)")
      return
    end
    last[ev.actor] = ev.now
    self:set("last", last)
    room.emote("The machine clunks and dispenses " .. STOCK[choice] ..
               " to " .. ev.actor .. ".")
  end,
}
```

(Whether `buy` could mint a *real* carryable item into the member's possession
is a bigger feature — an inventory model — noted under open questions.)

### A haunted room (room-level ambiance on a timer)

A **room** script, not an item. Pure flavor, driven entirely by `tick`, and
aware of who's present so it can be a little personal.

```lua
tick = 90

local LINES = {
  "A cold draft stirs the dust.",
  "Somewhere, a floorboard creaks.",
  "The candles gutter, then steady.",
}

function on_enter(ev)
  room.emote("The shadows seem to lean toward " .. ev.actor .. ".")
end

function on_tick(ev)
  room.emote(LINES[math.random(#LINES)])
end
```

### A doorkeeper (reacting to movement)

A greeter is easy with `on_enter`. A *lock* — vetoing movement — is more
ambitious: it needs the enter event to be **cancellable**, i.e. the runtime must
consult scripts before committing the move and let a handler reject it. That's a
real hook-ordering decision; flagged under open questions rather than assumed.

```lua
function on_enter(ev)
  room.say("The doorkeeper nods at " .. ev.actor .. ". \"Mind the rug.\"")
end
```

---

## Authoring and editing, in the filesystem metaphor

Scripts should live where the object lives, edited in place:

- Authors use `script write [item]` (a multi-line input buffer ending with a
  single `.`; a full editor over SSH is out of scope for v1; `program [item]` is
  a shortcut; leaving the item out means the room's own script),
  `script edit [item]` (the same buffer, preloaded with the current source),
  `script show [item]`, `script log [item]`, `script disable [item]` (disable but
  keep the source) and `script enable [item]` (turn a saved script back on, also
  after an automatic shutdown).
- Saving compiles the chunk in a throwaway sandbox and only then stores and
  (re)loads it. A script that does not compile is not saved, but the draft is
  kept: the line number in the error is the draft's line number, so `/list`
  shows the draft with numbers, `/edit N <text>` replaces a line, `/undo`
  drops the last one, and `.` retries. These commands exist only while a script
  is being composed. Runtime errors go to the author-only `log()` buffer, shown
  by `script log`.
- Enable/disable is a flag, so a misbehaving script can be silenced without
  deleting its memory.
- Any member can silence an item's output for themselves with
  `ignore <item>`, undo it with `unignore <item>` (which says "You were not
  ignoring <item>." if it was not ignored) and list their choices with `ignored`. This is the only per-viewer control; it lives in the hub (see the
  safety section), not in the client.

Data model additions (medium level; also `world_item_ignores(user_id, item_id)`,
added later, with cascading deletes):

- Extend `world_items` with `script TEXT NOT NULL DEFAULT ''`, `enabled`, and
  `updated_at` — no new table, no new type. An empty `script` is an inert item,
  i.e. exactly today's behavior, so existing rows need no backfill. (`created_by`
  already records the author.) Rooms gain the same columns on `world_rooms`.
- `world_object_state(owner_kind, owner_id, key, value TEXT)` — the persistent
  KV store behind `self:get/set`, keyed by owner so both item scripts and room
  scripts can hold memory; `value` is JSON. Cap rows/bytes per owner.
- Possibly `world_timers(owner_kind, owner_id, interval, next_fire)` so ticks
  survive a restart rather than resetting on every boot. (Could be derived from
  the `tick` global at load instead; a table is only needed for dynamic
  schedules.)

---

## On `/world/rooms/` vs `/world/`

The tangential question: collapse `/world/rooms/<slug>` to `/world/<slug>`?

Scripting does **not**, by itself, force a new top-level `/world/` resource —
scripts attach to rooms and items that already live *inside* rooms, edited in
place. So on scripting's account alone, collapsing is fine and I'd support doing
it now.

The real tension is a **name collision** that scripting makes more likely. The
most natural future `world`-global features are a **shared verb/behavior library**
(reusable scripts members can attach without rewriting) and **blueprints**
(templates you stamp out copies of — "give me a parrot"). Those want to live at
`/world/lib/` and `/world/templates/`. If rooms sit directly at `/world/<slug>`,
a member can create a room named `lib` or `templates` and shadow them.

So the decision couples to the roadmap:

- **If a shared library / blueprints are likely** (and they're a strong fit for
  "let users shape the world"), keep the `rooms/` segment. The extra path
  component buys a clean namespace with zero reserved-word hacks.
- **If not**, collapse to `/world/<slug>` now, and when a global resource does
  land, add it as a *reserved* sibling name (rooms can't take it) rather than
  resurrecting `rooms/`.

Recommendation: since scripting's center of gravity is exactly the kind of
sharing that wants `/world/lib/`, **keep `rooms/`**. It's the cheaper bet.

---

## Suggested phasing

1. **Event plumbing.** Widen hub events to a tagged kind (`say` / `enter` /
   `leave` / `emote`), publish enter/leave. This improves the *human* world too
   (arrivals are announced), independent of scripting.
2. **Item behavior columns + store.** Add the `script`/`enabled` columns to
   `world_items` (and `world_rooms`) and the `world_object_state` table, with no
   Lua yet — items and rooms behave exactly as today.
3. **Runtime + sandbox.** Embed Lua (pure-Go `gopher-lua` is the low-friction
   choice), the `WorldScriptRuntime`, lazy activation, the limited API, and the
   resource limits. Ship `on_say`/`on_tick`/`room.say`/`self:get/set` — enough
   for the parrot and the haunted room.
4. **Verbs + examine override.** The `verbs` table (with `use`/`verbs`
   commands), `on_examine`, the `program` authoring flow and `log`. Enables the
   guestbook and vending machine.
5. **Later / open questions.** Cancellable movement (the lock); carryable
   inventory (vending that mints real items); shared library and blueprints
   (and with them, the `/world/` namespace decision revisited).

## Open questions to settle before building

- **gopher-lua vs cgo Lua?** gopher-lua is pure Go, trivial to vendor, and its
  instruction-hook and custom-environment story is exactly what the sandbox
  needs. Recommended unless we have a reason to want reference-Lua semantics.
- **Does `on_say` see ambient speech, or only directed verbs?** The parrot wants
  ambient; a stricter default is more private. (Discussed above.)
- **Can items be moved / carried between rooms?** If yes, a lot more follows
  (inventory, ownership transfer). v1 assumes items are fixed to a room.
- **Cancellable hooks** (locks, bouncers): worth the hook-ordering complexity, or
  keep scripts purely reactive in v1?
- **Fairness:** one global runtime goroutine is simplest; a busy room could
  starve others. A small per-room worker pool is the likely answer if it bites.
</content>
</invoke>


## Addendum: moderation, transparency and the final test layout (as built)

- Script source is public: any member reads any script (`script show`), and
  `examine` names the script's author and verbs. Only the creator, the room's
  owner and administrators change, enable or disable it or read its log.
- Each script records its last editor, the time, and why it is off; the verb list
  is stored with it (`world_items.script_verbs`), so `verbs`, `look` and `use`
  never start a script. Verbs must be declared at the top level.
- `use`, `examine` and saves never wait for the run loop. Problems only the loop
  sees reach the invoker as a `* <item> ...` system line.
- Authors get notices (`notices`, shown at login or live) when a script is switched
  off. Administrators: `script-admin list|status|on|off|disable|ban|unban|bans` and
  `forumctl world scripts ...`; a poll of the `world_settings` control record
  (switch + epoch) makes changes live without a restart. A deny list suspends a
  member's scripting.
- Rooms have a script policy: `script policy open|owner|off`.
- Verb-first invocation (`sign guestbook hello`), verbs on `look`, `help scripting`.
- Tests: service kit for logic, sqlite store tests for SQL, `internal/e2e` for the
  real stack, with sleep and layering guards in `internal/testhygiene`.
