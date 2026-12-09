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

When you press Ctrl-C or send SIGTERM, the server disconnects everyone and stops. It waits up to 10 seconds for sessions to finish before it closes the database. If you press Ctrl-C a second time, the server stops immediately.

On first startup, the server creates an Ed25519 SSH host key pair at `id_ed25519` and `id_ed25519.pub` in the working directory. Keep the private key file. Clients use the host key to identify the server, so if you replace the file, the server presents a different host key to clients.

The server accepts these flags:

| Flag | Default | Description |
| --- | --- | --- |
| `--listen` | `127.0.0.1:2222` | SSH listen address. |
| `--db` | `./forum.db` | SQLite database path. |
| `--host-key-path` | `id_ed25519` | Path to the SSH host private key. The server creates an Ed25519 key pair at this path if it does not exist. |

The server resolves relative database and host-key paths from its working directory. For example, to listen for connections on all network interfaces while keeping the server data under `/var/lib/ssh-community-forum`:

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
board create general "General Discussion" Threads for the community
invite create
```

The invitation command prints a code. Share it with the person you are inviting. Each invitation can be redeemed once. It expires after the duration that you pass to `invite create`, or after seven days by default.

## Create a member account

On the member's machine, connect using the SSH key that should be associated with the account:

```sh
ssh -i ~/.ssh/id_ed25519 -p 2222 signup@127.0.0.1
```

Enter the invitation code when prompted, then choose a username. Usernames must be 3–20 characters long and may contain letters, numbers, underscores, and hyphens. If the name is not valid or is already taken, signup asks for another name. If the invitation code is invalid, expired, revoked, or already used, signup prints an error and disconnects. After signup creates the account, it tells you to connect again as the new member.

After signup, connect using the new username and the same SSH key:

```sh
ssh -i ~/.ssh/id_ed25519 -p 2222 alice@127.0.0.1
```

Replace `alice` with the username that you chose during signup. You can omit `-i` if your SSH client already selects that key.

## Use the forum

After connecting, enter `help` to see the commands available to your account. The main commands are:

| Command | Description |
| --- | --- |
| `pwd` | Print the path you are at. |
| `ls [path]` | List what is in the current directory, or in `path`. |
| `cd [path]` | Go to `path`, or to `/` if you omit `path`. |
| `show [path]` | Display the board, thread, room, or profile at `path`, or at your current location if you omit `path`. |
| `recent` | Show recently active threads. Each thread's path is `/boards/<board>/<id>`. |
| `whoami` | Show who you're signed in as. |
| `who` | List the connected members and the room that each member is in. |
| `config show` | Show your settings. |
| `config timezone <zone>` | Choose the time zone that the forum shows times in. |
| `config bio` | Write the bio others see on your profile. |
| `help [command]` | Show available commands or details for one command. |

When you connect, the forum greets you. If you have been here before, the greeting also says how many new threads and replies other members posted since your last visit, and how many of your conversations have unread messages. If other members are in the chat room, the greeting names them. Every session starts at `/`.

The forum is organized as a browsable path tree:

- `/boards` contains the boards. Use `show /boards` to see each board's slug, name, status, and description.
- `/boards/<slug>` is a board. Use `show` to see its description and threads, or `ls` to list its thread IDs.
- `/boards/<slug>/<thread-id>` is a thread. Use `show` to read the opening post and replies.
- `/users` contains member profiles. Use `ls /users` to list usernames and `show /users/<username>` to view a profile. A profile shows the member's bio, when they joined, and when they were last seen, which is the last time they connected or disconnected. While the member is connected, the profile shows "online now" instead of a time.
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

The forum shows each time as a date, a time, and a time zone, such as `2026-12-06 14:05 UTC`, and converts it to your own time zone (see [Settings](#settings)). The `recent` command and thread lists show relative times instead, such as "5m ago".

### The command line

The prompt supports line editing. Press Tab to complete a command, a path, a username, or an ID. If several candidates match, Tab fills in the part that they share, and pressing Tab again lists them. Use the up and down arrows to bring back earlier commands. Press Ctrl-C to discard what you have typed. To disconnect, run `exit` or press Ctrl-D on an empty line. The shell never adds the text of a post or message to the history. While you enter a title or a subject, Tab inserts four spaces, and the up and down arrows don't bring back commands. At the prompt, the forum doesn't run a line that you paste with its line break. Type the command, or paste it and press Enter yourself.

### Create threads and replies

From inside a board, run `new` and enter a title. To abandon the thread at the title prompt, enter `/cancel`, press Ctrl-C, or press Ctrl-D on an empty line.

After the title, the forum opens an editor below the prompt. Type freely, and move with the arrow keys, Home, End, Page Up, and Page Down. The editor wraps lines to fit the window, and Tab inserts four spaces. Paste from your terminal as usual. Press Ctrl-D to post. Press Esc or Ctrl-C to cancel, and the forum asks first if you have written anything. Titles and subjects can be up to 120 characters long, and bodies, replies, and messages can be up to 20,000 characters long.

If you change the width of the window while you write, the forum clears the screen, shows the most recent lines again, and reopens the editor with your draft.

From inside a thread, run `reply` to write a reply in the same editor. Members can delete their own threads and replies, and administrators can delete any thread or reply. Run `help delete-thread` and `help delete-reply` to see how to use these commands. `show` prints a number next to each reply, as in `[7] bob · …`, and you pass that number to `delete-reply`.

### Private conversations

Use `msg <username>` to start a private conversation with another member. Enter a subject, then write the first message in the same editor that threads use, where Ctrl-D sends the message. Only the two members in a conversation can read it; administrators cannot.

Your conversations live in `/self/messages` (`/self` is a shortcut for your own `/users/<username>`). The name of each conversation is its ID, and both members see the same ID:

```text
ls /self/messages
cd /self/messages/3
reply
```

`show /self/messages` lists your conversations, most recently active first. A `*` before the ID marks a conversation with messages that you haven't read. Running `show` on a conversation marks it as read, but sending a message does not. Inside a conversation, `reply` adds a message. From `/self/messages`, you can also run `reply <id>` without opening the conversation. When someone writes to you while you are connected, the shell prints a notice on each of your connections, such as `* bob sent you a message: /self/messages/3`. Notices that arrive while you write appear when you close the editor.

### Rooms

Every member has a personal room at `/users/<username>/room`, and everyone shares the chat room at `/chat`. A room holds items, and each item has a name and a description. Rooms and items persist across sessions and server restarts. A room can hold at most 50 items.

Use `cd` to move between rooms. When you enter a room, the forum shows it, as `look` does. Then explore:

```text
cd /chat
look
place-item "strange device" A small device covered in unfamiliar markings.
examine strange-device
say Hello, everyone.
```

`cd /users/<your-username>/room` takes you to your own room, where by default only you can place items.

The forum takes the text of `say`, `emote`, and `describe`, and the description that you give `place-item`, exactly as you type it. You can write apostrophes and quotation marks without escaping them, and if you put quotation marks around the whole text, the forum keeps them as part of the text. An item name that contains spaces does need quotes.

- `look` shows the room's title, description, items, and the people in it. If an item's short name differs from its name, `look` lists the item as `name (short-name)`. Use the short name with `examine` and `remove-item`.
- `say` talks to everyone in the room. People appear in a room only while they are connected there. The server does not store anything said in a room. Everyone in a room sees a line when another member enters or leaves it.
- `emote <action>` (or `me <action>`) shows everyone in the room an action that you perform. For example, other members see `emote waves` as `* alice waves`. In a room, a line that starts with `:` is a shortcut for `emote`, so `:waves` does the same thing. Like `say`, `emote` reaches only the people who are in the room at that moment.
- `place-item`, `describe`, and `remove-item` change a room. In your own room, you can use all three. In other rooms, the owner uses `access` to decide who can place items. In the chat room, anyone can place items and remove their own items, and only administrators can describe the room or remove other members' items.
- `examine` reads an item's description, and says who placed the item and when.

### Permissions

Use `access` to see or change who may do something at your current location. If you run `access` with no arguments, it shows the current rules:

```text
cd /users/alice/room
access
```

`access` shows each rule as `everyone`, `nobody`, `only alice, bob`, or `everyone except bob`.

To change one rule, name the permission and say who it applies to:

```text
access <permission> everyone
access <permission> nobody
access <permission> only <user>...
access <permission> everyone-except <user>...
```

`only` and `everyone-except` take one or more usernames. The owner and administrators always have every permission, regardless of the rule.

| Location | Permission | Controls | Who can change it |
| --- | --- | --- | --- |
| Room | `enter` | Who may enter the room. | The room's owner, or an administrator. |
| Room | `place` | Who may place items in the room. | The room's owner, or an administrator. |
| Board | `post` | Who may start threads and reply in the board. | Administrators. |
| Thread | `post` | Who may reply to the thread. | Administrators. |

If an owner or administrator changes `enter` so that someone already inside can no longer enter, the server moves that person out of the room, and that person stops seeing what happens in it.

To close a board to posting or to lock a single thread, an administrator goes to the board or thread and runs `access post nobody`. Running `access post everyone` reopens it. When an administrator archives a board, nobody can post in it, including administrators.

### Settings

`config show` prints your settings, including your bio.

The forum shows times in UTC until you choose a time zone. `config timezone <zone>` takes an IANA name such as `America/New_York`, `Europe/London`, or `UTC`:

```text
config timezone America/New_York
```

The new time zone applies to all of your connections, starting with your next command. Other members can't see your time zone.

`config bio` sets the bio that appears on your profile. It opens the same editor as a post, where Ctrl-D saves the bio, and Esc or Ctrl-C keeps your current one. A bio can be up to 1,000 characters long. The editor starts empty, and if you press Ctrl-D with an empty bio, the forum removes your current bio.

## Administrator commands

Administrator accounts have additional commands in the SSH interface:

| Command | Description |
| --- | --- |
| `board create <slug> <name> [description]` | Create a board. Put quotes around a name that contains spaces. The forum takes the description exactly as you type it, so don't put quotes around it. |
| `board archive <slug>` | Archive a board. |
| `invite create [duration]` | Create an invitation. The default duration is seven days. |
| `invite list` | List invitation codes and their status, and show when each invitation that can still be used expires. |
| `invite revoke <code>` | Revoke an invitation. |
| `users` | List member accounts. |
| `user suspend <username>` | Suspend an account. The server disconnects the member when they run their next command. |
| `user activate <username>` | Reactivate an account. |

## Manage the database with forumctl

`forumctl` works directly on the SQLite database. Use it to set up the database, back it up, and regain access after someone loses a key. Administrators manage everything else, including boards, invitations, and accounts, over SSH. Use `--db` to select the database file, or omit it to use `./forum.db`.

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

The server applies pending migrations when it starts. Database files and backups contain member and forum data, so limit filesystem access to trusted administrators.

### Restore a backup

1. Stop the server.
2. Copy the backup over the database file.
3. Delete the `-wal` and `-shm` files next to the database file (for `forum.db`, those are `forum.db-wal` and `forum.db-shm`). If you leave them, SQLite applies them to the restored database.
4. Start the server.

## Recover access

A member who loses their SSH key can't connect, and if that member is the only administrator, nobody can sign in to fix it. On the server's machine, replace the key with `forumctl`:

```sh
go run ./cmd/forumctl --db ./forum.db user set-key \
  --username admin \
  --public-key-file ~/.ssh/new_key.pub
```

The old key stops working, and the member can connect with the new key. Sessions that are already open stay open.

## Development

Run the tests and checks from the repository directory. If the code is formatted correctly, `gofmt -l .` prints nothing:

```sh
go test ./...
go test -race ./...
go vet ./...
gofmt -l .
```
