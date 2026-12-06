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
- `/chat` is the commons, a room everyone can talk and build in.
- `/users/<username>/room` is that member's own room. By default anyone can visit it and only its owner (and administrators) can build in it; the owner can change who may enter or build with `access` (see [Permissions](#permissions)).
- A room's `items/` directory exposes the things in it.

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

From inside a topic, run `reply` and enter the reply body using the same period and cancellation rules. Members can delete their own topics and replies, and administrators can delete any; use `help delete-topic` and `help delete-reply` for command usage.

### Rooms

Every member has a personal room at `/users/<username>/room`, and everyone shares the commons at `/chat`. Rooms hold items (a name and a description), and rooms and items persist across sessions and server restarts. A room holds at most 50 items.

Use `cd` to move between rooms, then explore:

```text
cd /chat
look
place-item "strange device" "A small device covered in unfamiliar markings."
examine strange-device
say Hello, everyone.
```

`cd /users/<your-username>/room` takes you to your own room, where by default only you can place items.

- `look` shows the room's title, description, items, and the people in it.
- `say` talks to everyone in the room. Occupancy and conversation are live: people appear in a room only while connected there, messages are not stored as history, and everyone in a room sees a line when another member enters or leaves it.
- `place-item`, `describe`, and `remove-item` build the room. In your own room you can do all three; in someone else's room you can by default only look around and talk, though its owner can change that with `access`, and a room can be closed to entry entirely. In the commons everyone can place items, and an item's creator can remove it. Only administrators can `describe` the commons or remove other people's items there.
- `examine` reads an item's description.

### Permissions

Use `access` to see or change who may do something at your current location. With no arguments it shows the current rules:

```text
cd /users/alice/room
access
```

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
| Board | `post` | Who may start topics and reply in the board. | Administrators. |
| Topic | `post` | Who may reply to the topic. | Administrators. |

If an owner or administrator changes `enter` so that someone already inside can no longer enter, that person is moved out of the room and stops hearing it.

An administrator closes a board to posting, or locks a single topic, with `access post nobody` while standing in it; `access post everyone` reopens it. The `read_only` board status is a legacy setting: posting no longer consults it. Archiving a board still stops all posting.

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
```

The server and database-management commands apply pending migrations automatically, except for `db status`, which only reports the current migration state. Database files and backups contain member and forum data; limit filesystem access to trusted administrators.

## Development

Run the test suite and static analysis from the repository directory:

```sh
go test ./...
go vet ./...
```
