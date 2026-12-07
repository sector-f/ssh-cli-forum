# SSH Community Forum

SSH Community Forum is a self-hosted discussion service that people use through an SSH connection. Discussions are organized into boards and threads.

Members sign in with SSH keys. An administrator creates invitation codes for new accounts and manages the boards and member accounts.

## Requirements

To run the server from source, install:

- Go 1.24.4 or newer.
- A C compiler and CGO support, required by the SQLite driver.
- An OpenSSH client to connect to the server.

## Set up the server

Run the following command from the repository directory. It creates the database, applies the schema, and creates the first administrator account:

```sh
go run ./cmd/forumctl --db ./forum.db admin bootstrap \
  --username admin \
  --public-key-file ~/.ssh/id_ed25519.pub
```

The public-key file should be an OpenSSH public key, normally the `.pub` file corresponding to the private key you will use to connect.

Start the SSH server:

```sh
go run ./cmd/server
```

The server listens on `127.0.0.1:2222` by default and uses `./forum.db`, relative to its working directory. The server applies pending database migrations when it starts.

Ctrl-C or SIGTERM disconnects everyone and stops the server. It waits up to 10 seconds for sessions to finish before it closes the database. A second Ctrl-C stops it at once.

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

From the SSH interface, administrators can create invitations and manage boards and accounts.

Once connected, create at least one board and an invitation for the first member, inside the SSH session:

```
board create general "General Discussion" "Threads for the community"
invite create
```

The invitation command prints a code. Share it with the person you are inviting. Each invitation can be redeemed once and expires after the selected lifetime; the default is seven days.

## Create a member account

On the member's machine, connect using the SSH key that should be associated with the account:

```sh
ssh -i ~/.ssh/id_ed25519 -p 2222 signup@127.0.0.1
```

Enter the invitation code when prompted, then choose a username. Usernames must be 3–20 characters and may contain letters, numbers, underscores, and hyphens. If the name is not valid or is already taken, signup asks for another. An invalid or expired invitation ends signup with an error. When the account is created, signup tells you to connect again as the new member.

After signup, connect using the new username and the same SSH key:

```sh
ssh -i ~/.ssh/id_ed25519 -p 2222 alice@127.0.0.1
```

Replace `alice` with the username chosen during signup. Omit `-i` when the key is already selected by your SSH client.

## Use the forum

After connecting, enter `help` to see the commands available to your account. The main commands are:

| Command | Description |
| --- | --- |
| `pwd` | Print the path you are at. |
| `ls [path]` | List what is in the current directory, or in `path`. |
| `cd [path]` | Go to `path`. With no path, go to `/`. |
| `show [path]` | Display the board, thread, room, or profile at `path`. With no path, display the current one. |
| `recent` | Show recently active threads. A thread is at `/boards/<board>/<id>`. |
| `whoami` | Show who you're signed in as. |
| `who` | See who's here: the connected members, and the room each is in. |
| `config show` | Show your settings. |
| `config timezone <zone>` | Show times in another time zone. |
| `config bio` | Write the bio others see on your profile. |
| `help [command]` | Show available commands or details for one command. |

When you connect, the forum greets you and, if you have been here before, says how many new threads, replies, and conversations with unread messages there are since you were last here. If other members are in the chat room, it names them. You start at `/`.

The forum is organized as a browsable path tree:

- `/boards` contains the boards. Use `show /boards` to see each board's slug, name, status, and description.
- `/boards/<slug>` is a board. Use `show` to see its description and threads, or `ls` to list its thread IDs.
- `/boards/<slug>/<thread-id>` is a thread. Use `show` to read the opening post and replies.
- `/users` contains member profiles. Use `ls /users` to list usernames and `show /users/<username>` to view a profile: the member's bio, when they joined, and when they were last seen (the last time they connected or disconnected), or "online now" while they are connected.
- `/chat` is the chat room that everyone shares.
- `/users/<username>/room` is that member's own room.

For example, these commands display the threads in the General Discussion board and open thread 42:

```text
show /boards
cd /boards/general
show
cd 42
show
```

You can also pass a path directly to `show` or `ls` without changing your current location. Absolute paths begin with `/`; relative paths begin at your current location. Use `cd ..` to move to the parent directory.

Times are shown as `2026-12-06 14:05 UTC`: date, time, and time zone, in your own time zone (see [Settings](#settings)). Times such as "5m ago" in `recent` and in thread lists are relative.

### The command line

The prompt supports line editing. Press Tab to complete a command, a path, a username, or an ID, and use the up and down arrows to bring back earlier commands. Ctrl-D on an empty line, or Ctrl-C at the prompt, disconnects. The text of a post or message is never added to the history.

### Create threads and replies

From inside a board, run `new`. Enter a title, then enter the body one line at a time. Finish the body by entering a single period (`.`) on its own line. Enter `/cancel` at a prompt, or press Ctrl-C, to abandon the draft. To include a period on its own line in the body, enter two periods (`..`). Titles and subjects are limited to 120 characters, and bodies, replies, and messages to 20,000.

From inside a thread, run `reply` and enter the reply body using the same period and cancellation rules. Members can delete their own threads and replies, and administrators can delete any; use `help delete-thread` and `help delete-reply` for command usage. `show` prints a number next to each reply (`[7] bob · …`), and `delete-reply` takes that number.

### Private conversations

Use `msg <username>` to start a private conversation with another member. Enter a subject, then the first message using the same period and cancellation rules as threads. Only the two members in a conversation can read it; administrators cannot.

Your conversations live in `/self/messages` (`/self` is a shortcut for your own `/users/<username>`). Each conversation is named by its ID, which both members see:

```text
ls /self/messages
cd /self/messages/3
reply
```

`show /self/messages` lists your conversations, most recently active first. A `*` before the ID marks a conversation with messages you haven't read. `show` on a conversation marks it read; sending a message doesn't. Inside a conversation, `reply` adds a message. From `/self/messages` you can also run `reply <id>` without opening the conversation. When someone writes to you while you are connected, the shell tells you on every connection you have, for example `* bob sent you a message: /self/messages/3`.

### Rooms

Every member has a personal room at `/users/<username>/room`, and everyone shares the chat room at `/chat`. Rooms hold items (a name and a description), and rooms and items persist across sessions and server restarts. A room holds at most 50 items.

Use `cd` to move between rooms, then explore:

```text
cd /chat
look
place-item "strange device" "A small device covered in unfamiliar markings."
examine strange-device
say Hello, everyone.
```

`cd /users/<your-username>/room` takes you to your own room, where by default only you can place items.

- `look` shows the room's title, description, items, and the people in it. An item whose short name differs from its name is listed as `name (short-name)`; use the short name with `examine` and `remove-item`.
- `say` talks to everyone in the room. People appear in a room only while they are connected there. Nothing said is stored, and everyone in a room sees a line when another member enters or leaves it.
- `emote <action>`, or `me <action>`, shows everyone in the room something you do: `emote waves` appears to them as `* alice waves`. In a room, a line that starts with `:` is a shortcut, so `:waves` does the same. Like `say`, it reaches only the people in the room at that moment.
- `place-item`, `describe`, and `remove-item` change a room. In your own room you can do all three. In other rooms the owner decides, with `access`. In the chat room anyone can place items and remove their own; administrators can do the rest.
- `examine` reads an item's description.

### Permissions

Use `access` to see or change who may do something at your current location. With no arguments it shows the current rules:

```text
cd /users/alice/room
access
```

Each rule is shown as `everyone`, `nobody`, `only alice, bob`, or `everyone except bob`.

To change one rule, name the permission and say who it applies to:

```text
access <permission> everyone
access <permission> nobody
access <permission> only <user>...
access <permission> everyone-except <user>...
```

`only` and `everyone-except` take one or more usernames. The owner and administrators always pass, whatever the rule says.

| Location | Permission | Controls | Who can change it |
| --- | --- | --- | --- |
| Room | `enter` | Who may enter the room. | The room's owner, or an administrator. |
| Room | `place` | Who may place items in the room. | The room's owner, or an administrator. |
| Board | `post` | Who may start threads and reply in the board. | Administrators. |
| Thread | `post` | Who may reply to the thread. | Administrators. |

If an owner or administrator changes `enter` so that someone already inside can no longer enter, that person is moved out of the room and stops hearing it.

An administrator closes a board to posting, or locks a single thread, with `access post nobody` while standing in it; `access post everyone` reopens it. Archiving a board stops all posting, including by administrators.

### Settings

`config show` prints your settings, including your bio.

Times are shown in UTC until you choose a time zone. `config timezone <zone>` takes an IANA name such as `America/New_York`, `Europe/London`, or `UTC`:

```text
config timezone America/New_York
```

The choice applies to every connection you have, from your next command. Other members can't see your time zone.

`config bio` writes the bio that appears on your profile, using the same editor as a post: end it with a line containing only `.`, or type `/cancel` to keep the bio you have. A bio can be up to 1,000 characters. An empty bio removes it.

## Administrator commands

Administrator accounts have additional commands in the SSH interface:

| Command | Description |
| --- | --- |
| `board create <slug> <name> [description]` | Create a board. |
| `board archive <slug>` | Archive a board. |
| `invite create [duration]` | Create an invitation. The default duration is seven days. |
| `invite list` | List invitation codes and their status, with an expiry for those that can still be used. |
| `invite revoke <code>` | Revoke an invitation. |
| `users` | List member accounts. |
| `user suspend <username>` | Suspend an account. The member is disconnected at their next command. |
| `user activate <username>` | Reactivate an account. |

## Manage the database with forumctl

`forumctl` works directly on the SQLite database, for setting it up, backing it up, and getting back in after a lost key. Everything else, including boards, invitations, and accounts, is managed over SSH. Use `--db` to select the database file; it defaults to `./forum.db`.

```sh
# Apply pending schema migrations
go run ./cmd/forumctl --db ./forum.db db migrate

# Show which migrations have been applied
go run ./cmd/forumctl --db ./forum.db db status

# Back up the database
go run ./cmd/forumctl --db ./forum.db db backup ./forum-backup.db

# Create the first administrator account
go run ./cmd/forumctl --db ./forum.db admin bootstrap \
  --username admin \
  --public-key-file ~/.ssh/id_ed25519.pub
```

The server applies pending migrations when it starts. Database files and backups contain member and forum data; limit filesystem access to trusted administrators.

### Restore a backup

1. Stop the server.
2. Copy the backup over the database file.
3. Delete the `-wal` and `-shm` files next to the database file (for `forum.db`, those are `forum.db-wal` and `forum.db-shm`). SQLite would otherwise apply them to the restored database.
4. Start the server.

## Recover access

A member who loses their SSH key can't connect, and if that member is the only administrator, nobody can sign in to fix it. On the server's machine, replace the key with `forumctl`:

```sh
go run ./cmd/forumctl --db ./forum.db user set-key \
  --username admin \
  --public-key-file ~/.ssh/new_key.pub
```

The old key stops working and the member connects with the new one. A session that is already open stays open.

## Development

Run the tests and checks from the repository directory. `gofmt -l .` should print nothing:

```sh
go test ./...
go test -race ./...
go vet ./...
gofmt -l .
```
