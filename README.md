# SSH Community Forum

SSH Community Forum is a self-hosted discussion service that people use through an SSH connection. Discussions are organized into boards and topics.

Members sign in with SSH keys. An administrator creates invitation codes for new accounts and manages the boards and member accounts.

## Requirements

To run the server from source, install:

- Go 1.24.4 or newer.
- A C compiler and CGO support, required by the SQLite driver.
- An OpenSSH client to connect to the server.

## Set up the server

Run the following commands from the repository directory. They create the database, initialize its schema, and create the first administrator account:

```sh
go run ./cmd/forumctl --db ./forum.db db migrate

go run ./cmd/forumctl --db ./forum.db admin bootstrap \
  --username admin \
  --public-key-file ~/.ssh/id_ed25519.pub
```

The public-key file should be an OpenSSH public key, normally the `.pub` file corresponding to the private key you will use to connect.

Create at least one board and an invitation for the first member:

```sh
go run ./cmd/forumctl --db ./forum.db board create general "General Discussion" "Topics for the community"
go run ./cmd/forumctl --db ./forum.db invite create --expires-in 168h
```

The invitation command prints a code. Share it with the person you are inviting. Each invitation can be redeemed once and expires after the selected lifetime; the default is seven days.

Start the SSH server:

```sh
go run ./cmd/server
```

The server listens on `127.0.0.1:2222` by default and uses `./forum.db`, relative to its working directory. These defaults match the database setup commands above. The server applies pending database migrations when it starts.

On first startup, the server creates an Ed25519 SSH host key pair at `id_ed25519` and `id_ed25519.pub` in the working directory. Keep the private key file: clients use it to identify the server, and replacing it changes the server's host key.

The server accepts these flags:

| Flag | Default | Description |
| --- | --- | --- |
| `--listen` | `127.0.0.1:2222` | SSH listen address. |
| `--db` | `./forum.db` | SQLite database path. |
| `--host-key-path` | `id_ed25519` | Path to the SSH host private key. The server creates an Ed25519 key pair at this path if it does not exist. |

Relative database and host-key paths are resolved from the server's working directory. For example, to listen for connections on all network interfaces while keeping the server data under `/var/lib/ssh-community-forum`:

```sh
go run ./cmd/server \
  --listen 0.0.0.0:2222 \
  --db /var/lib/ssh-community-forum/forum.db \
  --host-key-path /var/lib/ssh-community-forum/id_ed25519
```

The default listener accepts connections only from the same machine. For direct remote access, set `--listen` to an externally reachable address and restrict access with an appropriate firewall. Alternatively, connect through an SSH tunnel. Run this on the remote client and leave it connected:

```sh
ssh -L 2222:127.0.0.1:2222 sysadmin@forum-host
```

Then connect to `127.0.0.1:2222` from another terminal as described below.

## Connect as administrator

The administrator account uses the username and public key supplied to `admin bootstrap`:

```sh
ssh -i ~/.ssh/id_ed25519 -p 2222 admin@127.0.0.1
```

From the SSH interface, administrators can create invitations and manage boards and accounts. The same operations are also available through `forumctl`.

## Create a member account

On the member's machine, connect using the SSH key that should be associated with the account:

```sh
ssh -i ~/.ssh/id_ed25519 -p 2222 signup@127.0.0.1
```

Enter the invitation code when prompted, then choose a username. Usernames must be 3–20 characters and may contain letters, numbers, underscores, and hyphens.

After signup, connect using the new username and the same SSH key:

```sh
ssh -i ~/.ssh/id_ed25519 -p 2222 alice@127.0.0.1
```

Replace `alice` with the username chosen during signup. Omit `-i` when the key is already selected by your SSH client.

## Use the forum

After connecting, enter `help` to see the commands available to your account. The main commands are:

| Command | Description |
| --- | --- |
| `pwd` | Show the current location. |
| `ls [path]` | List the entries in a directory. |
| `cd <path>` | Move to a directory or topic. |
| `show [path]` | Display the current resource or the resource at a path. |
| `recent` | Show recently active topics. |
| `whoami` | Show your account name, role, and status. |
| `help [command]` | Show available commands or details for one command. |

The forum is organized as a browsable path tree:

- `/boards` contains the boards. Use `show /boards` to see each board's slug, name, and status.
- `/boards/<slug>` is a board. Use `show` to see its description and topics, or `ls` to list its topic IDs.
- `/boards/<slug>/<topic-id>` is a topic. Use `show` to read the opening post and replies.
- `/users` contains member profiles. Use `ls /users` to list usernames and `show /users/<username>` to view a profile.
- `/world` contains the shared world. Use `cd /world` to create rooms and `show` to list the rooms.
- `/world/rooms/<slug>` is a room. Its `items/` and `doors/` directories expose the things in the room and its connections.

For example, these commands display the topics in the General Discussion board and open topic 42:

```text
show /boards
cd /boards/general
show
cd 42
show
```

You can also pass a path directly to `show` or `ls` without changing your current location. Absolute paths begin with `/`; relative paths begin at your current location. Use `cd ..` to move to the parent directory.

### Create topics and replies

From inside a board, run `new`. Enter a title, then enter the body one line at a time. Finish the body by entering a single period (`.`) on its own line. Enter `/cancel` at a prompt to abandon the draft. To include a period on its own line in the body, enter two periods (`..`).

From inside a topic, run `reply` and enter the reply body using the same period and cancellation rules. Members can delete their own topics and replies; use `help delete-topic` and `help delete-reply` for command usage.

### Shared world

The shared world starts empty. Members can create rooms, connect rooms with bidirectional doors, leave described items for others to discover, and talk with people in the same room. Rooms, doors, and items persist across sessions and server restarts. Room occupancy and room conversation are live: people appear in a room only while connected there, and room messages are not stored as history.

From `/world`, create a room with `create-room`:

```text
cd /world
create-room "Workshop" "A cluttered workshop filled with old electronics."
```

Then enter the room and explore it:

```text
cd /world/rooms/workshop
look
place-item "strange device" "A small device covered in unfamiliar markings."
examine strange-device
say Hello, everyone.
```

To connect the Workshop to an existing room named `community-lounge`, create a door:

```text
create-door lounge community-lounge workshop
```

This creates the `lounge` door in the Workshop and a reciprocal `workshop` door in the Community Lounge. Use `go lounge` to travel through it. You can also browse `items/` and `doors/` with `ls` and `show`.

Every member can create rooms and place items in any room. A room's owner can change its description with `describe` and create doors from it. The member who placed an item can remove it with `remove-item`; the room owner and administrators can remove any item in that room.

### Scripting

Items and rooms can run a small Lua script. Scripts run on the server, only while someone is in the room, and react to people entering, leaving, and speaking, to a timer, and to custom verbs. Each object has its own persistent memory.

```text
script write parrot
| tick = 30
| function on_say(ev) self:set("heard", ev.text) end
| function on_tick(ev)
|   local heard = self:get("heard")
|   if heard then room.say(heard) end
| end
| .
```

End the script with a single `.` on its own line (`..` types a literal `.`), or `/cancel` to abort. If the script does not compile, nothing is saved but your draft is kept: the error's line number is the draft's line number, so use `/list` to see the draft with line numbers, `/edit N <new text>` to replace line N, `/undo` to drop the last line, then `.` to try again. These three commands only exist while you are writing a script.

| Command | Description |
| --- | --- |
| `script show [item]` | Print the script source, with who last edited it and when. **Any member** may read any script. |
| `script write [item]` | Write a new script, replacing the old one when saved (`program [item]` is a shortcut). The item's creator or the room owner (or an administrator) may do this; only the owner or an administrator may script the room itself. |
| `script edit [item]` | Like `script write`, but starts with the current source loaded into the draft, so you can fix a line instead of retyping everything. |
| `script disable [item]` | Turn a script off but keep its source. |
| `script enable [item]` | Turn a saved script back on (after `script disable` or an automatic shutdown). The script is compiled again first. |
| `script policy [open\|owner\|off]` | Show or set what scripts this room runs (room owner or administrator). `open` (the default): any member's scripts. `owner`: only scripts whose last editor is the room's owner; nobody else can enable one. `off`: none, the room's own included. Changing it takes effect at once and never deletes or switches off anything stored, so setting it back restores the scripts. A non-default policy shows in `look` and `script show`; a quiet script's log says why. |
| `script log [item]` | Show recent `log()` output and errors (the script's editors only, because a script may log what it hears; cleared on restart). |

Leave the `[item]` out to act on the room's own script instead of an item's. `help script` lists these; Tab completes the subcommand and the item.

| `notices` | Show new notices about your scripts (for example that one was switched off, and why). Unread notices are also shown when you log in, and at once if you are connected when it happens. |
| `verbs <item>` | List the custom verbs an item supports. |
| `use <item> <verb> [args...]` | Invoke one of an item's verbs. You can also type the verb first: `sign guestbook hello` does the same when the room has an item `guestbook` with a `sign` verb. Real commands always win, so a verb named like one (`say`, `look`) is only reachable through `use`. `look` lists scripted items with their verbs (`Guestbook — sign, read`). |
| `ignore <item>` | Stop seeing what an item's script says (its `say`, `emote` and `tell` lines). Only you are affected, in every session you have open, and it is remembered. |
| `unignore <item>` | Hear the item's script again. Says so ("You were not ignoring <item>.") if you were not ignoring it. |
| `ignored` | List the items you are ignoring in the current room. |

`help scripting` prints a compact reference (the commands, handlers, API, limits and three small worked examples) inside the SSH session; the numbers in it come from the same defaults the server uses.

Script API: globals `self` (`name`, `room`, `self:get(key)`, `self:set(key, value)` for JSON-able values), `room` (`room.say(text)`, `room.emote(text)`, `room.tell(member, text)`, `room.occupants()`), and `log(text)`. Define handlers `on_enter`, `on_leave`, `on_say`, `on_examine`, `on_tick` (each receives an event table with `kind`, `actor`, `text`, `now`; `on_examine` runs when a member who is in the room uses `examine` on the item), set `tick = <seconds>` (minimum 10), and declare verbs as `verbs = { sign = function(ev) ... end }` (`ev.args` holds the arguments). Verbs must be declared at the top level of the script: the list is recorded when the script is saved, and that stored list is what `verbs` advertises and what `use` accepts.

Scripts are sandboxed: there is no `os`, `io`, `require`, `load` or `print`, and no Lua pattern matching. `string.find(s, text)` is a literal search, `string.replace(s, old, new)` replaces every literal occurrence, and `string.match`, `string.gmatch` and `string.gsub` do not exist (patterns can be made to run for minutes in a way the time limit cannot interrupt). Strings built by `string.rep`, `string.replace` or `table.concat` are limited to 64 KB. `string.format` accepts at most 32 conversions, widths and precisions up to 99, no `*` or `[n]`, a format string of at most 64 KB, and only string (at most 64 KB each), number, boolean and nil arguments, so pass tables through `tostring()` first.

Limits: 100ms per handler, 64 MB allocated per handler, about 4 MB of data kept in a script's variables, at most 5 lines of output per event, and 64 memory keys. Each item's output is also throttled: it may say one line per 5 seconds, with a burst of 5 lines available at the start; extra lines are dropped, never delayed or queued, and the count belongs to the item, so reloading its script or emptying the room does not reset it (`room.say`, `room.emote` and `room.tell` each use one). What an item says in direct reply to a member who runs `use` or `examine` on it is throttled separately and more generously: one line per second, with a burst of 5, so a busy item still answers the person talking to it (the two limits are independent: the item's ordinary chatter cannot use up its replies, nor its replies its chatter). A script that has several things to say should send one line, not one line per entry.

Run time is shared fairly between members. Each member earns a fixed amount of script run time (50 ms per second, saved up to 500 ms) and all the scripts they own use it together: an item's script is paid for by the member who created the item, and a room's script by the room's owner. Loading a script and running its handlers both count, and the time is measured on the clock, including time spent waiting on the database. When a member's time runs out, their scripts skip events (nothing is queued or replayed) until it builds up again, `script log` says so, and `use` on one of their items answers "* <item> is busy right now; try again in a moment.". Other members' scripts are not affected, and a script that stays within its owner's budget is never throttled. Events skipped this way do not count towards the automatic disabling described above. Ordinary errors (including bad input from other members) are only written to `script log`. A script whose handlers time out five times in a row, or that exceeds a memory limit, is disabled automatically: the reason appears in `script log` and in a notice to the author (see `notices`), it stays off after a restart, and the author turns it back on by saving it again or with `script enable`. A room can hold at most 10 enabled scripted items, and one member can be the creator of at most 20 across all rooms; saving a script beyond either limit is refused.

Any member can `ignore` any item to silence its script for themselves; a room's own script cannot be ignored. Ignoring never changes what anyone else sees, and chat, arrivals and departures from members are never hidden by it.

Script output is labelled with the object's name (`[parrot]: ...`; emotes and whispers begin with `* `) and scripts never hear other scripts.

For how the scripting engine and its limits work internally, see [`internal/script/README.md`](internal/script/README.md).

**Privacy:** any script in a room can hear everything said there and can remember it, so treat a room with scripted items as not private. To keep this honest, script source is public: any member can read what any script does (`script show`, and `examine` names the script's author and verbs), but only the item's creator, the room's owner and administrators can change, enable or disable it or read its log.

## Administrator commands

Administrator accounts have additional commands in the SSH interface:

| Command | Description |
| --- | --- |
| `board list` | List boards. |
| `board create <slug> <name> [description]` | Create a board. |
| `board archive <slug>` | Archive a board. |
| `invite create [duration]` | Create an invitation. The default duration is seven days. |
| `invite list` | List invitation codes and their status. |
| `invite revoke <code>` | Revoke an invitation. |
| `users` | List member accounts. |
| `user suspend <username>` | Suspend an account. |
| `user activate <username>` | Reactivate an account. |
| `script-admin list` | List every scripted room and item: path (`room` or `room/item`), owner, last editor, on/off, size, last edit, and why it is off. |
| `script-admin status` / `on` / `off` | Show, or set, the server-wide scripting switch. While off no script runs (rooms still display normally); nothing is deleted. |
| `script-admin disable <target> [reason...]` | Switch off one script (`room` or `room/item`). The reason is stored with it and the author gets a notice. |
| `script-admin ban <user> [reason...]` | Suspend a member's scripting: they can no longer enable scripts and every script they last edited is switched off. Everyone else can script immediately; this is a deny list. |
| `script-admin unban <user>` | Lift a suspension. Their scripts stay off until they enable them again. |
| `script-admin bans` | List suspended members. |

## Manage the database with forumctl

`forumctl` manages the SQLite database directly. Use `--db` to select the database file; it defaults to `./forum.db`.

```sh
# Apply pending schema migrations
go run ./cmd/forumctl --db ./forum.db db migrate

# Show which migrations have been applied
go run ./cmd/forumctl --db ./forum.db db status

# Back up the database
go run ./cmd/forumctl --db ./forum.db db backup ./forum-backup.db

# Manage boards
go run ./cmd/forumctl --db ./forum.db board list
go run ./cmd/forumctl --db ./forum.db board create programming "Programming" "Software and systems"
go run ./cmd/forumctl --db ./forum.db board archive programming

# Manage invitations
go run ./cmd/forumctl --db ./forum.db invite create --expires-in 168h
go run ./cmd/forumctl --db ./forum.db invite list
go run ./cmd/forumctl --db ./forum.db invite revoke INVITATION_CODE

# Manage accounts
go run ./cmd/forumctl --db ./forum.db user list
go run ./cmd/forumctl --db ./forum.db user suspend alice
go run ./cmd/forumctl --db ./forum.db user activate alice

# Switch world scripting on or off for the whole server (a running server notices within a second)
go run ./cmd/forumctl --db ./forum.db world scripts status
go run ./cmd/forumctl --db ./forum.db world scripts off
go run ./cmd/forumctl --db ./forum.db world scripts on

# Moderate scripts (targets are `room` or `room/item`; a running server notices within a second)
go run ./cmd/forumctl --db ./forum.db world scripts list
go run ./cmd/forumctl --db ./forum.db world scripts disable workshop/parrot too noisy
go run ./cmd/forumctl --db ./forum.db world scripts ban alice spamming the lounge
go run ./cmd/forumctl --db ./forum.db world scripts bans
go run ./cmd/forumctl --db ./forum.db world scripts unban alice
```

`world scripts ban` records the administrator it is made by with `--by <username>`, by default the oldest active administrator account. Notices that forumctl creates are shown to the member the next time they log in or run `notices`.

The server and database-management commands apply pending migrations automatically, except for `db status`, which only reports the current migration state. Database files and backups contain member and forum data; limit filesystem access to trusted administrators.

## Development

Run the test suite and static analysis from the repository directory:

```sh
go test ./...
go vet ./...
```

Tests are layered, and each behaviour is tested in the lowest layer that can show it: the Lua engine (`internal/script`), the script runtime and sessions on deterministic fakes with a fake clock (`internal/service`), SQL and persistence rules on a real database but without the runtime (`internal/storage/sqlite`), a small real-stack suite (`internal/e2e`), and the terminal (`internal/tui`). No test sleeps, and two guards in `internal/testhygiene` enforce that and the layering. See section 10 of [`internal/script/README.md`](internal/script/README.md).
