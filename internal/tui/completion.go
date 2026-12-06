package tui

import (
	"errors"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type completionCandidate struct {
	Value       string
	IsDirectory bool
}

type completionProvider func(m *sessionModel, preceding []string, prefix string) ([]completionCandidate, error)

type commandToken struct {
	Value     string
	Start     int
	End       int
	Quote     rune
	OpenQuote bool
}

type completionContextInfo struct {
	Before     []string
	Prefix     string
	TokenStart int
	Quote      rune
	OpenQuote  bool
}

func (m *sessionModel) completeInput() {
	line := m.input.Value()
	context, ok := completionContextAt(line, m.input.Cursor())
	if !ok {
		return
	}
	// Refresh the acting user once for this completion so command visibility
	// reflects the current account without a database read per candidate.
	m.refreshActor()
	candidates := m.completionOptions(context.Before, context.Prefix)
	if len(candidates) == 0 {
		return
	}

	var replacement string
	addSpace := false
	if len(candidates) == 1 {
		replacement, addSpace = renderCompletion(candidates[0], context.Quote, context.OpenQuote)
	} else {
		values := make([]string, 0, len(candidates))
		for _, candidate := range candidates {
			values = append(values, candidate.Value)
		}
		common := longestCommonPrefix(values)
		if len([]rune(common)) <= len([]rune(context.Prefix)) {
			m.addOutput(strings.Join(displayCompletionCandidates(candidates), "  "))
			return
		}
		replacement = renderPartialCompletion(common, context.Quote, context.OpenQuote)
	}

	runes := []rune(line)
	newLine := string(runes[:context.TokenStart]) + replacement
	if addSpace {
		newLine += " "
	}
	m.input.SetValue(newLine)
	m.input.SetCursor(len([]rune(newLine)))
}

func completionContext(line string, cursor int) ([]string, string, int, bool) {
	context, ok := completionContextAt(line, cursor)
	if !ok {
		return nil, "", 0, false
	}
	return context.Before, context.Prefix, context.TokenStart, true
}

func completionContextAt(line string, cursor int) (completionContextInfo, bool) {
	runes := []rune(line)
	if cursor < 0 || cursor != len(runes) {
		return completionContextInfo{}, false
	}
	tokens, err := tokenizeCommand(line, true)
	if err != nil {
		return completionContextInfo{}, false
	}

	trailingSpace := cursor == 0 || unicode.IsSpace(runes[cursor-1])
	// Whitespace inside an unfinished quoted argument belongs to that argument.
	if len(tokens) > 0 && tokens[len(tokens)-1].OpenQuote {
		trailingSpace = false
	}
	if trailingSpace {
		return completionContextInfo{Before: tokenValues(tokens), TokenStart: cursor}, true
	}
	if len(tokens) == 0 {
		return completionContextInfo{TokenStart: cursor}, true
	}
	current := tokens[len(tokens)-1]
	return completionContextInfo{
		Before: tokenValues(tokens[:len(tokens)-1]), Prefix: current.Value,
		TokenStart: current.Start, Quote: current.Quote, OpenQuote: current.OpenQuote,
	}, true
}

// tokenizeCommand is the common parser for command execution and completion.
// Incomplete quotes are accepted only while completing an input line.
func tokenizeCommand(line string, allowIncomplete bool) ([]commandToken, error) {
	runes := []rune(line)
	tokens := make([]commandToken, 0, 4)
	var current strings.Builder
	var quote, tokenQuote rune
	var tokenStart int
	var tokenStarted, escaped bool

	startToken := func(index int) {
		if !tokenStarted {
			tokenStarted, tokenStart = true, index
		}
	}
	flush := func(end int) {
		if !tokenStarted {
			return
		}
		tokens = append(tokens, commandToken{
			Value: current.String(), Start: tokenStart, End: end,
			Quote: tokenQuote, OpenQuote: quote != 0,
		})
		current.Reset()
		quote, tokenQuote = 0, 0
		tokenStarted, escaped = false, false
	}

	for i, r := range runes {
		if escaped {
			current.WriteRune(r)
			escaped = false
			continue
		}
		if quote != 0 {
			switch r {
			case '\\':
				escaped = true
			case quote:
				quote = 0
			default:
				current.WriteRune(r)
			}
			continue
		}
		if unicode.IsSpace(r) {
			flush(i)
			continue
		}
		startToken(i)
		switch r {
		case '\'', '"':
			if tokenQuote == 0 {
				tokenQuote = r
			}
			quote = r
		default:
			current.WriteRune(r)
		}
	}
	if escaped {
		current.WriteRune('\\')
	}
	if quote != 0 && !allowIncomplete {
		return nil, errors.New("unterminated quoted argument")
	}
	flush(len(runes))
	return tokens, nil
}

func tokenValues(tokens []commandToken) []string {
	values := make([]string, len(tokens))
	for i, token := range tokens {
		values[i] = token.Value
	}
	return values
}

func (m *sessionModel) completionOptions(before []string, prefix string) []completionCandidate {
	if len(before) == 0 {
		options := make([]completionCandidate, 0)
		for _, name := range commandNamesForContext(m) {
			options = append(options, completionCandidate{Value: name})
		}
		return matchingCompletionCandidates(options, prefix)
	}

	cmd, ok := m.lookupAvailableCommand(before[0])
	if !ok || !m.commandAllowed(cmd) {
		return nil
	}
	precedingArgs := before[1:]
	if len(cmd.Subcommands) > 0 {
		if len(precedingArgs) == 0 {
			var options []completionCandidate
			for _, subcommand := range cmd.Subcommands {
				if m.commandAllowed(cmd, subcommand) {
					options = append(options, completionCandidate{Value: subcommand.Name})
				}
			}
			return matchingCompletionCandidates(options, prefix)
		}
		subcommand, found := lookupSubcommand(cmd, precedingArgs[0])
		if !found || !m.commandAllowed(cmd, subcommand) {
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
	options, err := arg.Completer(m, precedingArgs, prefix)
	if err != nil {
		return nil
	}
	return matchingCompletionCandidates(options, prefix)
}

func (m *sessionModel) completionCandidates(before []string, prefix string) []string {
	options := m.completionOptions(before, prefix)
	values := make([]string, len(options))
	for i, option := range options {
		values[i] = option.Value
		if option.IsDirectory {
			values[i] += "/"
		}
	}
	return values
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

func completeFilesystemPaths(m *sessionModel, _ []string, prefix string) ([]completionCandidate, error) {
	if m == nil {
		return nil, nil
	}
	fs := m.filesystem()
	parent := m.currentLocation()
	directoryPart := ""
	if slash := strings.LastIndex(prefix, "/"); slash >= 0 {
		directoryPart = prefix[:slash+1]
	}
	if directoryPart != "" {
		if path.IsAbs(directoryPart) {
			parent = fs.Root()
		}
		resolved, err := fs.Resolve(parent, directoryPart)
		if err != nil {
			return nil, err
		}
		parent = resolved
	}
	options := make([]completionCandidate, 0)
	if directoryPart == "" {
		options = append(options, completionCandidate{Value: ".."})
	}
	entries, err := fs.Children(parent)
	if err != nil {
		// A non-directory current location still permits moving to its parent.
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

// completeCommandNames offers the commands available in the current context
// and to the current account — the same set the command prompt completes.
func completeCommandNames(m *sessionModel, _ []string, _ string) ([]completionCandidate, error) {
	if m == nil {
		return nil, nil
	}
	names := commandNamesForContext(m)
	options := make([]completionCandidate, 0, len(names))
	for _, name := range names {
		options = append(options, completionCandidate{Value: name})
	}
	return options, nil
}

// completeHelpSubcommands offers the subcommands of the command named by the
// help argument before it, limited to those the account may run.
func completeHelpSubcommands(m *sessionModel, preceding []string, _ string) ([]completionCandidate, error) {
	if m == nil || len(preceding) == 0 {
		return nil, nil
	}
	cmd, ok := m.lookupAvailableCommand(preceding[0])
	if !ok || len(cmd.Subcommands) == 0 {
		return nil, nil
	}
	options := make([]completionCandidate, 0, len(cmd.Subcommands))
	for _, subcommand := range cmd.Subcommands {
		if m.commandAllowed(cmd, subcommand) {
			options = append(options, completionCandidate{Value: subcommand.Name})
		}
	}
	return options, nil
}

func completeDirectory(directoryPath string) completionProvider {
	return func(m *sessionModel, _ []string, _ string) ([]completionCandidate, error) {
		if m == nil {
			return nil, nil
		}
		fs := m.filesystem()
		parent, err := fs.Resolve(fs.Root(), directoryPath)
		if err != nil {
			return nil, err
		}
		entries, err := fs.Children(parent)
		if err != nil {
			return nil, err
		}
		options := make([]completionCandidate, 0, len(entries))
		for _, entry := range entries {
			// A navigable directory can still be a scalar command argument.
			options = append(options, completionCandidate{Value: entry.name})
		}
		return options, nil
	}
}

func completeCurrentRoomDirectory(directoryName string) completionProvider {
	return func(m *sessionModel, preceding []string, prefix string) ([]completionCandidate, error) {
		if m == nil {
			return nil, nil
		}
		node, ok := m.currentWorldRoomNode()
		if !ok {
			return nil, nil
		}
		return completeDirectory(node.Path()+"/"+directoryName)(m, preceding, prefix)
	}
}

func completeRecentTopicIDs(m *sessionModel, _ []string, _ string) ([]completionCandidate, error) {
	if m == nil || m.boards == nil {
		return nil, nil
	}
	topics, err := m.boards.RecentThreads(m.ctx, recentTopicLimit)
	if err != nil {
		return nil, err
	}
	options := make([]completionCandidate, 0, len(topics))
	for _, topic := range topics {
		options = append(options, completionCandidate{Value: strconv.Itoa(topic.ID)})
	}
	return options, nil
}

func completeActiveInviteCodes(m *sessionModel, _ []string, _ string) ([]completionCandidate, error) {
	if m == nil || m.users == nil {
		return nil, nil
	}
	invites, err := m.users.ListInvites(m.ctx)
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
	prefix = strings.ToLower(prefix)
	for _, candidate := range candidates {
		if candidate.Value == "" {
			continue
		}
		if _, ok := seen[candidate.Value]; ok {
			continue
		}
		seen[candidate.Value] = struct{}{}
		if strings.HasPrefix(strings.ToLower(candidate.Value), prefix) {
			matches = append(matches, candidate)
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].Value < matches[j].Value })
	return matches
}

func displayCompletionCandidates(candidates []completionCandidate) []string {
	values := make([]string, len(candidates))
	for i, candidate := range candidates {
		values[i] = candidate.Value
		if candidate.IsDirectory {
			values[i] += "/"
		}
	}
	return values
}

func renderCompletion(candidate completionCandidate, quote rune, openQuote bool) (string, bool) {
	value := candidate.Value
	if candidate.IsDirectory {
		value += "/"
	}
	if quote != 0 {
		escaped := escapeCompletionValue(value, quote)
		if openQuote {
			if candidate.IsDirectory {
				return string(quote) + escaped, false
			}
			return string(quote) + escaped + string(quote), true
		}
		if candidate.IsDirectory {
			return string(quote) + escaped + string(quote), false
		}
		return string(quote) + escaped + string(quote), true
	}
	if needsCompletionQuotes(candidate.Value) {
		escaped := escapeCompletionValue(value, '"')
		if candidate.IsDirectory {
			return "\"" + escaped, false
		}
		return "\"" + escaped + "\"", true
	}
	return value, !candidate.IsDirectory
}

func renderPartialCompletion(value string, quote rune, openQuote bool) string {
	if quote != 0 {
		result := string(quote) + escapeCompletionValue(value, quote)
		if !openQuote {
			result += string(quote)
		}
		return result
	}
	if needsCompletionQuotes(value) {
		return "\"" + escapeCompletionValue(value, '"')
	}
	return value
}

func needsCompletionQuotes(value string) bool {
	for _, r := range value {
		if unicode.IsSpace(r) || r == '"' || r == '\'' {
			return true
		}
	}
	return false
}

func escapeCompletionValue(value string, quote rune) string {
	var result strings.Builder
	for _, r := range value {
		if r == '\\' || r == quote {
			result.WriteRune('\\')
		}
		result.WriteRune(r)
	}
	return result.String()
}

func matchingCandidates(candidates []string, prefix string) []string {
	options := make([]completionCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		options = append(options, completionCandidate{Value: candidate})
	}
	matches := matchingCompletionCandidates(options, prefix)
	values := make([]string, len(matches))
	for i, match := range matches {
		values[i] = match.Value
	}
	return values
}

func longestCommonPrefix(values []string) string {
	if len(values) == 0 {
		return ""
	}
	prefix := values[0]
	for _, value := range values[1:] {
		for !strings.HasPrefix(value, prefix) && prefix != "" {
			prefix = prefix[:len(prefix)-1]
		}
	}
	return prefix
}

// completePermissionKeys offers the permissions of the current location, if it
// has any.
func completePermissionKeys(m *sessionModel, _ []string, _ string) ([]completionCandidate, error) {
	if m == nil {
		return nil, nil
	}
	object, ok := m.currentLocation().object.(permissioned)
	if !ok {
		return nil, nil
	}
	settings, err := object.Permissions(m.filesystem())
	if err != nil {
		return nil, err
	}
	options := make([]completionCandidate, 0, len(settings))
	for _, setting := range settings {
		options = append(options, completionCandidate{Value: setting.Key})
	}
	return options, nil
}

func completeAudienceWords(*sessionModel, []string, string) ([]completionCandidate, error) {
	return []completionCandidate{
		{Value: "everyone"}, {Value: "nobody"}, {Value: "only"}, {Value: "everyone-except"},
	}, nil
}
