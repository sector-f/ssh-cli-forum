package shell

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// boardsDirectory lists the boards. It is a dynamic directory, so its children
// come from the database.
type boardsDirectory struct{}

func (boardsDirectory) Commands() []command { return nil }

// Display returns the board listing as a table.
func (boardsDirectory) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	boards, err := fs.session.ListBoards(ctx)
	if err != nil {
		return "", err
	}
	if len(boards) == 0 {
		return "No boards have been created.", nil
	}

	rows := [][]string{{"SLUG", "NAME", "STATUS", "DESCRIPTION"}}
	for _, board := range boards {
		rows = append(rows, []string{board.Slug, board.Name, board.Status, board.Description})
	}
	return strings.Join(columns(rows), "\n"), nil
}

func (boardsDirectory) Lookup(ctx context.Context, fs virtualFilesystem, name string) (filesystemObject, error) {
	board, err := fs.session.BoardBySlug(ctx, name)
	if err != nil {
		return nil, err
	}
	return boardObject{id: board.ID}, nil
}

func (boardsDirectory) ReadDir(ctx context.Context, fs virtualFilesystem) ([]filesystemEntry, error) {
	boards, err := fs.session.ListBoards(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(boards))
	for _, board := range boards {
		entries = append(entries, filesystemEntry{
			name:   board.Slug,
			object: boardObject{id: board.ID},
		})
	}
	return entries, nil
}

// boardObject is one board, which holds its threads. It is a dynamic directory,
// so its children come from the database.
type boardObject struct {
	id int
}

func (boardObject) Commands() []command { return boardCommands() }

func (b boardObject) Permissions(ctx context.Context, fs virtualFilesystem) ([]service.PermissionSetting, error) {
	return fs.session.BoardPermissions(ctx, b.id)
}

func (b boardObject) SetPermission(ctx context.Context, fs virtualFilesystem, key string, base service.Audience, except []string) error {
	return fs.session.SetBoardPermission(ctx, b.id, key, base, except)
}

func (b boardObject) Lookup(ctx context.Context, fs virtualFilesystem, name string) (filesystemObject, error) {
	id, err := strconv.Atoi(name)
	if err != nil {
		return nil, errNoEnt
	}
	thread, err := fs.session.Thread(ctx, id)
	if err != nil {
		return nil, err
	}
	if thread.BoardID != b.id {
		return nil, errNoEnt
	}
	return threadObject{id: id}, nil
}

func (b boardObject) ReadDir(ctx context.Context, fs virtualFilesystem) ([]filesystemEntry, error) {
	threads, err := fs.session.ListThreads(ctx, b.id)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(threads))
	for _, thread := range threads {
		entries = append(entries, filesystemEntry{
			name:   strconv.Itoa(thread.ID),
			object: threadObject{id: thread.ID},
		})
	}
	return entries, nil
}

// Display returns the board metadata followed by its threads. The directory
// entries remain independently available through ls and path navigation.
func (b boardObject) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	board, err := fs.session.Board(ctx, b.id)
	if err != nil {
		return "", err
	}

	var content strings.Builder
	if board.Description != "" {
		fmt.Fprintf(&content, "%s: %s\n", board.Name, board.Description)
	} else {
		fmt.Fprintf(&content, "%s\n", board.Name)
	}
	if board.Status == service.BoardArchived {
		content.WriteString("Status: archived\n")
	}
	settings, err := b.Permissions(ctx, fs)
	if err != nil {
		return "", err
	}
	writePermissions(&content, settings)

	threads, err := fs.session.ListThreads(ctx, b.id)
	if err != nil {
		return "", err
	}

	if len(threads) == 0 {
		content.WriteString("No threads yet. Type 'new' to start one.")
		return strings.TrimRight(content.String(), "\n"), nil
	}

	rows := [][]string{{"ID", "THREAD", "REPLIES", "LAST ACTIVITY"}}
	for _, thread := range threads {
		rows = append(rows, []string{
			strconv.Itoa(thread.ID), truncate(thread.Title, 46), strconv.Itoa(thread.ReplyCount), relativeTime(thread.LastActivityAt),
		})
	}
	content.WriteString(strings.Join(columns(rows), "\n"))
	return content.String(), nil
}

type threadObject struct {
	id int
}

func (threadObject) Commands() []command { return threadCommands() }

func (t threadObject) Permissions(ctx context.Context, fs virtualFilesystem) ([]service.PermissionSetting, error) {
	return fs.session.ThreadPermissions(ctx, t.id)
}

func (t threadObject) SetPermission(ctx context.Context, fs virtualFilesystem, key string, base service.Audience, except []string) error {
	return fs.session.SetThreadPermission(ctx, t.id, key, base, except)
}

// Display returns the thread's opening post and all replies.
func (t threadObject) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	thread, err := fs.session.Thread(ctx, t.id)
	if err != nil {
		return "", err
	}

	replies, err := fs.session.ListReplies(ctx, t.id)
	if err != nil {
		return "", err
	}

	var content strings.Builder
	separator := strings.Repeat("-", 72)
	fmt.Fprintf(&content, "[%d] %s\n", thread.ID, thread.Title)
	fmt.Fprintf(&content, "Started by %s · %s · %s\n",
		thread.Author.Username, fs.formatTime(thread.CreatedAt), plural(len(replies), "reply", "replies"))
	settings, err := t.Permissions(ctx, fs)
	if err != nil {
		return "", err
	}
	writePermissions(&content, settings)
	fmt.Fprintf(&content, "%s\n", separator)
	fmt.Fprintf(&content, "%s:\n", thread.Author.Username)
	fmt.Fprintf(&content, "%s\n", thread.Body)
	fmt.Fprintf(&content, "%s\n", separator)
	for _, reply := range replies {
		fmt.Fprintf(&content, "[%d] %s · %s\n",
			reply.ID, reply.Author.Username, fs.formatTime(reply.PostedAt))
		fmt.Fprintf(&content, "%s\n", reply.Body)
		fmt.Fprintf(&content, "%s\n", separator)
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

func (sh *shell) currentBoard() (boardObject, bool) {
	board, ok := sh.location.object.(boardObject)
	return board, ok
}

func (sh *shell) currentThread() (threadObject, bool) {
	thread, ok := sh.location.object.(threadObject)
	return thread, ok
}

func boardCommands() []command {
	return []command{
		{
			Name:        "new",
			Group:       "Board",
			Description: "Create a thread in the current board.",
			Handler:     func(sh *shell, ctx context.Context, _ []string) { sh.startNewThread(ctx) },
		},
	}
}

func threadCommands() []command {
	return []command{
		{
			Name:        "reply",
			Group:       "Thread",
			Description: "Reply to the current thread.",
			Handler:     func(sh *shell, ctx context.Context, _ []string) { sh.startReply(ctx) },
		},
		{
			Name:        "delete-thread",
			Group:       "Thread",
			Description: "Delete this thread, or another thread by its number.",
			Arguments: []commandArgument{
				optionalArgument("thread-id", "Thread to delete, or the current thread if omitted.").
					completedBy(completeRecentThreadIDs),
			},
			Handler: (*shell).deleteOwnThread,
		},
		{
			Name:        "delete-reply",
			Group:       "Thread",
			Description: "Delete one of your replies by its number.",
			Arguments:   []commandArgument{argument("reply-id", "Reply to delete.")},
			Handler:     (*shell).deleteOwnReply,
		},
	}
}

const recentThreadLimit = 100

func (sh *shell) listRecentThreads(ctx context.Context) {
	threads, err := sh.session.RecentThreads(ctx, recentThreadLimit)
	if err != nil {
		sh.fail(err)
		return
	}
	if len(threads) == 0 {
		sh.addOutput("No recent threads.")
		return
	}
	sh.addOutput("RECENT ACTIVITY")
	rows := [][]string{{"ID", "BOARD", "THREAD", "REPLIES", "LAST ACTIVITY"}}
	for _, thread := range threads {
		rows = append(rows, []string{
			strconv.Itoa(thread.ID), thread.BoardSlug, truncate(thread.Title, 46),
			strconv.Itoa(thread.ReplyCount), relativeTime(thread.LastActivityAt),
		})
	}
	sh.writeColumns(rows)
}

func (sh *shell) startNewThread(ctx context.Context) {
	currentBoard, ok := sh.currentBoard()
	if !ok {
		sh.addOutput("'new' is only available inside a board.")
		return
	}
	// Refuse before the member writes anything. The service checks the
	// permission again when it saves the thread.
	if err := sh.session.CanCreateThread(ctx, currentBoard.id); err != nil {
		sh.fail(err)
		return
	}
	title, ok := sh.ask("Thread title: ", "A thread title is required.", service.ValidateTitle)
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	sh.addOutput(composeHint("post"))
	body, ok := sh.readBody()
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	threadID, err := sh.session.CreateThread(ctx, currentBoard.id, title, body)
	if err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput(fmt.Sprintf("Thread created: [%d]", threadID))
	target, err := sh.fs.Resolve(ctx, sh.location, strconv.Itoa(threadID))
	if err != nil {
		sh.fail(err)
		return
	}
	sh.location = target
	sh.showCurrent(ctx)
}

func (sh *shell) startReply(ctx context.Context) {
	thread, ok := sh.currentThread()
	if !ok {
		sh.addOutput("'reply' is only available inside a thread.")
		return
	}
	// Refuse before the member writes anything. The service checks the
	// permission again when it saves the reply.
	if err := sh.session.CanReply(ctx, thread.id); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput(composeHint("post"))
	body, ok := sh.readBody()
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	if err := sh.session.CreateReply(ctx, thread.id, body); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Reply posted.")
	sh.showCurrent(ctx)
}

func (sh *shell) deleteOwnThread(ctx context.Context, args []string) {
	id, err := sh.targetID(args)
	if err != nil {
		sh.fail(err)
		return
	}
	if err := sh.session.DeleteThread(ctx, id); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Thread deleted.")
	if current, ok := sh.currentThread(); ok && current.id == id {
		sh.location = sh.location.Parent()
	}
}

func (sh *shell) deleteOwnReply(ctx context.Context, args []string) {
	id, err := strconv.Atoi(args[0])
	if err != nil {
		sh.fail(fmt.Errorf("invalid reply number %q", args[0]))
		return
	}
	if err := sh.session.DeleteReply(ctx, id); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Reply deleted.")
}

func (sh *shell) targetID(args []string) (int, error) {
	if len(args) == 0 {
		thread, _ := sh.currentThread()
		return thread.id, nil
	}
	id, err := strconv.Atoi(args[0])
	if err != nil {
		return 0, fmt.Errorf("invalid thread ID %q", args[0])
	}
	return id, nil
}
