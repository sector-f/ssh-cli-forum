package shell

import (
	"context"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type completionCandidate struct {
	Value       string
	IsDirectory bool
}

type completionProvider func(ctx context.Context, sh *shell, preceding []string, prefix string) ([]completionCandidate, error)

// completer adapts the shell's completion to the terminal.
type completer struct {
	sh *shell
	// ctx is the connection's context. completer stores it because the
	// terminal's AutoCompleteCallback cannot pass one.
	ctx context.Context
}

// completionWidth is the width in characters of the list that complete prints
// when several candidates match. The terminal does not report its width to the
// shell.
const completionWidth = 80

// complete is the terminal's AutoCompleteCallback. When the member presses
// Tab, it completes the word at the end of the line and returns the whole new
// line, with the cursor at its end. For any other key, or when nothing
// completes, it returns ok = false and the terminal handles the key itself.
//
// If one candidate matches, complete inserts it, followed by a space, or by a
// slash if it is a directory. If several match and they share more than what
// is typed, complete inserts the shared part. If they share nothing more,
// complete prints the candidates above the prompt and leaves the line as it is.
func (c completer) complete(line string, pos int, key rune) (newLine string, newPos int, ok bool) {
	if key != '\t' {
		return "", 0, false
	}
	// No completion contains a quote, a backslash, or a space, so complete
	// offers nothing on a line that contains a quote or a backslash, or when the
	// cursor is not at the end of the line.
	if pos != len(line) || strings.ContainsAny(line, `'"\`) {
		return "", 0, false
	}
	before, prefix := strings.Fields(line), ""
	if last, _ := utf8.DecodeLastRuneInString(line); len(before) > 0 && !unicode.IsSpace(last) {
		before, prefix = before[:len(before)-1], before[len(before)-1]
	}
	// Refresh the acting user once for this completion so command visibility
	// reflects the current account without a database read per candidate.
	if c.sh.refreshActor(c.ctx) != nil {
		return "", 0, false
	}
	candidates := c.sh.completionOptions(c.ctx, before, prefix)
	switch len(candidates) {
	case 0:
		return "", 0, false
	case 1:
		completed := line + candidates[0].Value[len(prefix):] + " "
		if candidates[0].IsDirectory {
			completed = line + candidates[0].Value[len(prefix):] + "/"
		}
		return completed, len(completed), true
	}

	values := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		values = append(values, candidate.Value)
	}
	if shared := commonPrefix(values); len(shared) > len(prefix) {
		completed := line + shared[len(prefix):]
		return completed, len(completed), true
	}
	c.sh.writeCandidates(candidates)
	return "", 0, false
}

// commonPrefix returns the longest prefix that every string in values starts
// with. It returns a whole number of runes.
func commonPrefix(values []string) string {
	shared := []rune(values[0])
	for _, value := range values[1:] {
		n := 0
		for _, r := range value {
			if n == len(shared) || shared[n] != r {
				break
			}
			n++
		}
		shared = shared[:n]
	}
	return string(shared)
}

// writeCandidates prints the candidates in columns that fit completionWidth.
// It marks each directory with a trailing slash.
func (sh *shell) writeCandidates(candidates []completionCandidate) {
	names := make([]string, 0, len(candidates))
	widest := 0
	for _, candidate := range candidates {
		name := candidate.Value
		if candidate.IsDirectory {
			name += "/"
		}
		names = append(names, name)
		widest = max(widest, utf8.RuneCountInString(name))
	}
	perRow := max(1, completionWidth/(widest+2))
	var rows [][]string
	for len(names) > perRow {
		rows, names = append(rows, names[:perRow]), names[perRow:]
	}
	rows = append(rows, names)
	sh.writeColumns(rows)
}

// Do completes the word at the end of the line. It returns the text to insert
// after the cursor for each candidate, and how many runes of the word are
// already typed. If there is one candidate, readline inserts it. If there are
// several, readline lists them and inserts their common prefix.
func (c completer) Do(line []rune, pos int) ([][]rune, int) {
	text := string(line)
	// No completion contains a quote, a backslash, or a space, so Do offers
	// nothing on a line that contains a quote or a backslash, or when the cursor
	// is not at the end of the line.
	if pos != len(line) || strings.ContainsAny(text, `'"\`) {
		return nil, 0
	}
	before, prefix := strings.Fields(text), ""
	if n := len(before); n > 0 && !unicode.IsSpace(line[len(line)-1]) {
		before, prefix = before[:n-1], before[n-1]
	}
	// Refresh the acting user once for this completion so command visibility
	// reflects the current account without a database read per candidate.
	if c.sh.refreshActor(c.ctx) != nil {
		return nil, 0
	}
	var suffixes [][]rune
	for _, candidate := range c.sh.completionOptions(c.ctx, before, prefix) {
		suffix := candidate.Value[len(prefix):] + " "
		if candidate.IsDirectory {
			suffix = candidate.Value[len(prefix):] + "/"
		}
		suffixes = append(suffixes, []rune(suffix))
	}
	return suffixes, len([]rune(prefix))
}

func (sh *shell) completionOptions(ctx context.Context, before []string, prefix string) []completionCandidate {
	if len(before) == 0 {
		options := make([]completionCandidate, 0)
		for _, name := range commandNamesForContext(sh) {
			options = append(options, completionCandidate{Value: name})
		}
		return matchingCompletionCandidates(options, prefix)
	}

	cmd, ok := sh.lookupAvailableCommand(before[0])
	if !ok || !sh.commandAllowed(cmd) {
		return nil
	}
	precedingArgs := before[1:]
	if len(cmd.Subcommands) > 0 {
		if len(precedingArgs) == 0 {
			var options []completionCandidate
			for _, subcommand := range cmd.Subcommands {
				options = append(options, completionCandidate{Value: subcommand.Name})
			}
			return matchingCompletionCandidates(options, prefix)
		}
		subcommand, found := lookupSubcommand(cmd, precedingArgs[0])
		if !found {
			return nil
		}
		cmd = subcommand
		precedingArgs = precedingArgs[1:]
	}

	arg, ok := commandArgumentAt(cmd, len(precedingArgs))
	if !ok {
		return nil
	}
	if arg.Completer == nil || (arg.CompleteIf != nil && !arg.CompleteIf(precedingArgs)) {
		return nil
	}
	options, err := arg.Completer(ctx, sh, precedingArgs, prefix)
	if err != nil {
		return nil
	}
	return matchingCompletionCandidates(options, prefix)
}

func commandArgumentAt(cmd command, position int) (commandArgument, bool) {
	if position < 0 {
		return commandArgument{}, false
	}
	index := 0
	for _, arg := range cmd.Arguments {
		if arg.Variadic {
			return arg, position >= index
		}
		if position == index {
			return arg, true
		}
		index++
	}
	return commandArgument{}, false
}

func completeFilesystemPaths(ctx context.Context, sh *shell, _ []string, prefix string) ([]completionCandidate, error) {
	fs := sh.fs
	parent := sh.location
	directoryPart := ""
	if slash := strings.LastIndex(prefix, "/"); slash >= 0 {
		directoryPart = prefix[:slash+1]
	}
	if directoryPart != "" {
		if path.IsAbs(directoryPart) {
			parent = fs.root
		}
		resolved, err := fs.Resolve(ctx, parent, directoryPart)
		if err != nil {
			return nil, err
		}
		parent = resolved
	}
	options := make([]completionCandidate, 0)
	if directoryPart == "" {
		options = append(options, completionCandidate{Value: ".."})
	}
	entries, err := fs.Children(ctx, parent)
	if err != nil {
		// If the current location is not a directory, still offer .. so that the
		// member can move to the parent.
		if directoryPart == "" && !isDirectory(parent.object) {
			return options, nil
		}
		return nil, err
	}
	for _, entry := range entries {
		options = append(options, completionCandidate{
			Value: directoryPart + entry.name, IsDirectory: isDirectory(entry.object),
		})
	}
	return options, nil
}

// completeCommandNames offers the commands the member can use here.
func completeCommandNames(_ context.Context, sh *shell, _ []string, _ string) ([]completionCandidate, error) {
	names := commandNamesForContext(sh)
	options := make([]completionCandidate, 0, len(names))
	for _, name := range names {
		options = append(options, completionCandidate{Value: name})
	}
	return options, nil
}

// completeHelpSubcommands offers the subcommands of the command named by the
// help argument before it, limited to those the account may run.
func completeHelpSubcommands(_ context.Context, sh *shell, preceding []string, _ string) ([]completionCandidate, error) {
	if len(preceding) == 0 {
		return nil, nil
	}
	cmd, ok := sh.lookupAvailableCommand(preceding[0])
	if !ok || len(cmd.Subcommands) == 0 {
		return nil, nil
	}
	options := make([]completionCandidate, 0, len(cmd.Subcommands))
	for _, subcommand := range cmd.Subcommands {
		options = append(options, completionCandidate{Value: subcommand.Name})
	}
	return options, nil
}

func completeDirectory(directoryPath string) completionProvider {
	return func(ctx context.Context, sh *shell, _ []string, _ string) ([]completionCandidate, error) {
		fs := sh.fs
		parent, err := fs.Resolve(ctx, fs.root, directoryPath)
		if err != nil {
			return nil, err
		}
		entries, err := fs.Children(ctx, parent)
		if err != nil {
			return nil, err
		}
		options := make([]completionCandidate, 0, len(entries))
		for _, entry := range entries {
			// Offer each entry as a plain name without a trailing slash, even if
			// it is a directory, because the argument is a name and not a path.
			options = append(options, completionCandidate{Value: entry.name})
		}
		return options, nil
	}
}

// completeRoomItems offers the slugs of the items in the current room.
func completeRoomItems(ctx context.Context, sh *shell, _ []string, _ string) ([]completionCandidate, error) {
	room, ok := sh.currentRoom()
	if !ok {
		return nil, nil
	}
	items, err := sh.session.ListItems(ctx, room.id)
	if err != nil {
		return nil, err
	}
	options := make([]completionCandidate, 0, len(items))
	for _, item := range items {
		options = append(options, completionCandidate{Value: item.Slug})
	}
	return options, nil
}

func completeRecentThreadIDs(ctx context.Context, sh *shell, _ []string, _ string) ([]completionCandidate, error) {
	threads, err := sh.session.RecentThreads(ctx, recentThreadLimit)
	if err != nil {
		return nil, err
	}
	options := make([]completionCandidate, 0, len(threads))
	for _, thread := range threads {
		options = append(options, completionCandidate{Value: strconv.Itoa(thread.ID)})
	}
	return options, nil
}

func completeActiveInviteCodes(ctx context.Context, sh *shell, _ []string, _ string) ([]completionCandidate, error) {
	invites, err := sh.session.ListInvites(ctx)
	if err != nil {
		return nil, err
	}
	options := make([]completionCandidate, 0, len(invites))
	for _, invite := range invites {
		if invite.RedeemedBy == "" && invite.RevokedAt.IsZero() {
			options = append(options, completionCandidate{Value: invite.Code})
		}
	}
	return options, nil
}

func matchingCompletionCandidates(candidates []completionCandidate, prefix string) []completionCandidate {
	matches := make([]completionCandidate, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		if candidate.Value == "" {
			continue
		}
		if _, ok := seen[candidate.Value]; ok {
			continue
		}
		seen[candidate.Value] = struct{}{}
		if strings.HasPrefix(candidate.Value, prefix) {
			matches = append(matches, candidate)
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].Value < matches[j].Value })
	return matches
}

// completePermissionKeys offers the permissions of the current location, if it
// has any.
func completePermissionKeys(ctx context.Context, sh *shell, _ []string, _ string) ([]completionCandidate, error) {
	object, ok := sh.location.object.(permissioned)
	if !ok {
		return nil, nil
	}
	settings, err := object.Permissions(ctx, sh.fs)
	if err != nil {
		return nil, err
	}
	options := make([]completionCandidate, 0, len(settings))
	for _, setting := range settings {
		options = append(options, completionCandidate{Value: setting.Key})
	}
	return options, nil
}

func completeAudienceWords(context.Context, *shell, []string, string) ([]completionCandidate, error) {
	return []completionCandidate{
		{Value: "everyone"}, {Value: "nobody"}, {Value: "only"}, {Value: "everyone-except"},
	}, nil
}
