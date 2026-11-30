package tui

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func worldCommands() []command {
	return []command{
		{
			Name: "create-room", Group: "World",
			Description: "Create a room in the shared world.",
			Arguments: []commandArgument{
				argument("name", "Room name."),
				optionalArgument("description", "Room description."),
			},
			Handler: commandCall(func(m *sessionModel, args []string) { m.createWorldRoom(args) }),
		},
	}
}

func roomCommands() []command {
	return []command{
		{
			Name: "look", Group: "World",
			Description: "Look around the current room.",
			Handler:     commandCallNoArgs(func(m *sessionModel) { m.lookWorldRoom() }),
		},
		{
			Name: "say", Group: "World",
			Description: "Say something to everyone in the current room.",
			Arguments:   []commandArgument{variadicArgument("message", "Message to send.")},
			Handler:     commandCall(func(m *sessionModel, args []string) { m.sayInWorldRoom(args) }),
		},
		{
			Name: "go", Group: "World",
			Description: "Go through a door in the current room.",
			Arguments:   []commandArgument{argument("door", "Door to go through.").completedBy(completeCurrentRoomDirectory("doors"))},
			Handler: func(m *sessionModel, args []string) (bool, tea.Cmd) {
				return false, m.goThroughDoor(args)
			},
		},
		{
			Name: "create-door", Group: "World",
			Description: "Create a bidirectional door to another room.",
			Arguments: []commandArgument{
				argument("name", "Name of the door in this room."),
				argument("destination-room", "Room to connect to.").completedBy(completeDirectory("/world/rooms")),
				optionalArgument("return-door-name", "Name of the door from the other room."),
			},
			Handler: commandCall(func(m *sessionModel, args []string) { m.createWorldDoor(args) }),
		},
		{
			Name: "place-item", Group: "World",
			Description: "Place an item in the current room.",
			Arguments: []commandArgument{
				argument("name", "Item name."),
				variadicArgument("description", "Item description."),
			},
			Handler: commandCall(func(m *sessionModel, args []string) { m.placeWorldItem(args) }),
		},
		{
			Name: "describe", Group: "World",
			Description: "Change the current room's description.",
			Arguments:   []commandArgument{variadicArgument("description", "New room description.")},
			Handler:     commandCall(func(m *sessionModel, args []string) { m.describeWorldRoom(args) }),
		},
		{
			Name: "examine", Group: "World",
			Description: "Read an item's description.",
			Arguments:   []commandArgument{argument("item", "Item to examine.").completedBy(completeCurrentRoomDirectory("items"))},
			Handler:     commandCall(func(m *sessionModel, args []string) { m.examineWorldItem(args) }),
		},
		{
			Name: "remove-item", Group: "World",
			Description: "Remove an item you placed, or any item in a room you own.",
			Arguments:   []commandArgument{argument("item", "Item to remove.").completedBy(completeCurrentRoomDirectory("items"))},
			Handler:     commandCall(func(m *sessionModel, args []string) { m.removeWorldItem(args) }),
		},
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
				argument("verb", "Verb to invoke. You can also type the verb first, 'sign guestbook hello', when the room has such an item; real commands always win, so a verb named like one (say, look) is only reachable through use."),
				optionalVariadicArgument("args", "Arguments for the verb."),
			},
			Handler: commandCall(func(m *sessionModel, args []string) { m.useItem(args) }),
		},
		{
			Name: "ignore", Group: "World",
			Description: "Stop seeing what an item's script says (only you are affected).",
			Arguments:   []commandArgument{argument("item", "Item to ignore.").completedBy(completeCurrentRoomDirectory("items"))},
			Handler:     commandCall(func(m *sessionModel, args []string) { m.ignoreItem(args[0], true) }),
		},
		{
			Name: "unignore", Group: "World",
			Description: "Hear an ignored item's script again.",
			Arguments:   []commandArgument{argument("item", "Item to stop ignoring.").completedBy(completeCurrentRoomDirectory("items"))},
			Handler:     commandCall(func(m *sessionModel, args []string) { m.ignoreItem(args[0], false) }),
		},
		{
			Name: "ignored", Group: "World",
			Description: "List the items you are ignoring in this room.",
			Handler:     commandCallNoArgs(func(m *sessionModel) { m.listIgnoredItems() }),
		},
		{
			Name: "script", Group: "World",
			Description: "Read, write and manage scripts on items and on the room. Leave the item out to act on the room's own script.",
			Subcommands: []command{
				{
					Name: "show", Description: "Show a script's source and who last edited it (any member may read any script).",
					Arguments: []commandArgument{scriptItemArgument("Item whose script to show.")},
					Handler:   commandCall(func(m *sessionModel, args []string) { m.showScript(scriptTargetFor(args)) }),
				},
				{
					Name: "write", Description: "Write a new script, replacing the old one when saved (item creator or room owner).",
					Arguments: []commandArgument{scriptItemArgument("Item to write a script for.")},
					Handler:   commandCall(func(m *sessionModel, args []string) { m.startScript(scriptTargetFor(args), false) }),
				},
				{
					Name: "edit", Description: "Edit the existing script: its source is loaded into the draft (/list, /edit N text, /undo).",
					Arguments: []commandArgument{scriptItemArgument("Item whose script to edit.")},
					Handler:   commandCall(func(m *sessionModel, args []string) { m.startScript(scriptTargetFor(args), true) }),
				},
				{
					Name: "enable", Description: "Turn a saved script back on (after 'script disable' or an automatic shutdown).",
					Arguments: []commandArgument{scriptItemArgument("Item whose script to enable.")},
					Handler:   commandCall(func(m *sessionModel, args []string) { m.enableScript(scriptTargetFor(args)) }),
				},
				{
					Name: "disable", Description: "Turn a script off, keeping its source.",
					Arguments: []commandArgument{scriptItemArgument("Item whose script to disable.")},
					Handler:   commandCall(func(m *sessionModel, args []string) { m.disableScript(scriptTargetFor(args)) }),
				},
				{
					Name: "policy", Description: "Show or set what scripts this room runs: open (any member's), owner (only the owner's) or off (none). Room owner or administrator.",
					Arguments: []commandArgument{optionalArgument("policy", "open, owner or off; leave out to show the current policy.").completedBy(completePolicies)},
					Handler:   commandCall(func(m *sessionModel, args []string) { m.scriptPolicy(args) }),
				},
				{
					Name: "log", Description: "Show a script's recent log and error lines (its editors only).",
					Arguments: []commandArgument{scriptItemArgument("Item whose script log to show.")},
					Handler:   commandCall(func(m *sessionModel, args []string) { m.showScriptLog(scriptTargetFor(args)) }),
				},
			},
		},
		{
			Name: "program", Group: "World",
			Description: "Shortcut for 'script write': write or replace an item's (or the room's) Lua script.",
			Arguments:   []commandArgument{scriptItemArgument("Item to program.")},
			Handler:     commandCall(func(m *sessionModel, args []string) { m.startScript(scriptTargetFor(args), false) }),
		},
	}
}

// scriptItemArgument is the optional item argument every script command takes:
// leaving it out means the room's own script.
func scriptItemArgument(description string) commandArgument {
	return optionalArgument("item", description+" Leave out for the room's own script.").
		completedBy(completeCurrentRoomDirectory("items"))
}

// scriptTargetFor is the object a script command's optional item argument names.
func scriptTargetFor(args []string) scriptTarget {
	if len(args) == 0 {
		return scriptTarget{room: true}
	}
	return scriptTarget{slug: args[0]}
}

// scriptTarget names the object a scripting command acts on: the current room
// itself, or one of its items.
type scriptTarget struct {
	room   bool
	roomID int
	slug   string
}

func (t scriptTarget) label() string {
	if t.room {
		return "the room"
	}
	return t.slug
}

// noticeLines renders unread notices as output lines, or nil if there are none.
func noticeLines(notices []service.ScriptNotice) []string {
	if len(notices) == 0 {
		return nil
	}
	noun := "notices"
	if len(notices) == 1 {
		noun = "notice"
	}
	lines := []string{fmt.Sprintf("You have %d new %s:", len(notices), noun)}
	for _, n := range notices {
		lines = append(lines, "  "+n.Text)
	}
	return lines
}

// welcomeNotices adds the member's unread script notices to the welcome output
// and marks them read. A failure to fetch them must not get in the way of logging in.
func (m *sessionModel) welcomeNotices() {
	if m.world == nil {
		return
	}
	notices, err := m.world.TakeScriptNotices(m.ctx)
	if err != nil {
		return
	}
	if lines := noticeLines(notices); lines != nil {
		m.addOutput("")
		for _, line := range lines {
			m.addOutput(line)
		}
	}
}

// showNotices implements the notices command: it prints the unread notices (and
// so marks them read).
func (m *sessionModel) showNotices() {
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return
	}
	notices, err := m.world.TakeScriptNotices(m.ctx)
	if err != nil {
		m.fail(err)
		return
	}
	lines := noticeLines(notices)
	if lines == nil {
		m.addOutput("You have no new notices.")
		return
	}
	for _, line := range lines {
		m.addOutput(line)
	}
}

// ignoreItem hides (or, with ignore false, restores) an item's script output for
// this member. The service applies it to all of the member's sessions.
func (m *sessionModel) ignoreItem(slug string, ignore bool) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	if !ignore {
		wasIgnored, err := m.world.UnignoreItem(m.ctx, room.id, slug)
		if err != nil {
			m.fail(err)
			return
		}
		if !wasIgnored {
			m.addOutput("You were not ignoring " + slug + ".")
			return
		}
		m.addOutput("No longer ignoring " + slug + ".")
		return
	}
	if err := m.world.IgnoreItem(m.ctx, room.id, slug); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Ignoring " + slug + ". Use 'unignore " + slug + "' to hear it again.")
}

func (m *sessionModel) listIgnoredItems() {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	items, err := m.world.IgnoredItems(m.ctx, room.id)
	if err != nil {
		m.fail(err)
		return
	}
	if len(items) == 0 {
		m.addOutput("You are not ignoring anything in this room.")
		return
	}
	m.addOutput("Ignoring:")
	for _, item := range items {
		m.addOutput("  " + item.Slug + " (" + item.Name + ")")
	}
}

func (m *sessionModel) listItemVerbs(args []string) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	verbs, err := m.world.ItemVerbs(m.ctx, room.id, args[0])
	if err != nil {
		m.fail(err)
		return
	}
	if len(verbs) == 0 {
		m.addOutput("This item has no verbs.")
		return
	}
	m.addOutput("Verbs: " + strings.Join(verbs, ", "))
}

func (m *sessionModel) useItem(args []string) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	// Any output comes back asynchronously as world events.
	if err := m.world.UseItem(m.ctx, room.id, args[0], args[1], args[2:]); err != nil {
		m.fail(err)
	}
}

// startScript begins composing a script for target. With edit, the target's
// current source is loaded into the draft instead of starting empty.
func (m *sessionModel) startScript(target scriptTarget, edit bool) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	// Check permission now so a member who cannot save a script is not made to
	// type one first.
	info, ok := m.loadScriptInfo(room.id, target)
	if !ok {
		return
	}
	if !info.CanEdit {
		m.fail(service.ErrPermissionDenied)
		return
	}
	source := info.Source
	target.roomID = room.id
	m.draftScript = target
	m.compose = composeScript
	m.draftLines = nil
	if edit && source != "" {
		m.draftLines = strings.Split(source, "\n")
	}
	if edit {
		m.addOutput(fmt.Sprintf("Editing the script for %s (%d lines loaded). Use /list to see it, /edit N <text> to replace a line, /undo to drop the last line, or type more lines to append. Finish with a single '.' to save, or /cancel to abort.",
			target.label(), len(m.draftLines)))
	} else {
		m.addOutput("Programming " + target.label() + ". Enter Lua; finish with a single '.' on its own line (use '..' for a literal '.'), or /cancel to abort. While composing: /list, /edit N <text>, /undo.")
	}
	m.input.Prompt = m.currentPrompt()
}

// saveScript stores the composed script and reports whether the draft should be
// kept for another attempt. A compile error keeps it so a typo can be fixed in
// place; other failures (permission, size, caps) end the draft.
func (m *sessionModel) saveScript(source string) (keepDraft bool) {
	target := m.draftScript
	var err error
	if target.room {
		err = m.world.SetRoomScript(m.ctx, target.roomID, source, true)
	} else {
		err = m.world.SetItemScript(m.ctx, target.roomID, target.slug, source, true)
	}
	if err != nil {
		m.fail(err)
		var scriptErr *service.ScriptError
		if errors.As(err, &scriptErr) {
			// The draft is joined with "\n", so "script:N:" in the error is the
			// 1-based draft line number /list shows.
			m.addOutput("Your draft is kept. Fix it with /list, /edit N <text>, /undo, then enter '.' to retry, or /cancel to abort.")
			return true
		}
		return false
	}
	m.addOutput("Script saved and enabled for " + target.label() + ".")
	return false
}

// handleScriptDraftCommand handles the draft-editing commands available only
// while composing a script. It reports whether line was one of them.
func (m *sessionModel) handleScriptDraftCommand(line string) bool {
	trimmed := strings.TrimSpace(line)
	switch {
	case trimmed == "/list":
		if len(m.draftLines) == 0 {
			m.addOutput("The draft is empty.")
			return true
		}
		width := len(strconv.Itoa(len(m.draftLines)))
		for i, l := range m.draftLines {
			m.addOutput(fmt.Sprintf("%*d| %s", width, i+1, l))
		}
		return true
	case trimmed == "/undo":
		if len(m.draftLines) == 0 {
			m.addOutput("The draft is empty.")
			return true
		}
		m.draftLines = m.draftLines[:len(m.draftLines)-1]
		m.addOutput(fmt.Sprintf("Removed the last line (%d left).", len(m.draftLines)))
		return true
	case trimmed == "/edit" || strings.HasPrefix(line, "/edit ") || strings.HasPrefix(line, "/edit\t"):
		rest := strings.TrimLeft(strings.TrimPrefix(line, "/edit"), " \t")
		numText, text, _ := strings.Cut(rest, " ") // one space separates N from the new text
		n, err := strconv.Atoi(numText)
		if err != nil {
			m.addOutput("Usage: /edit N <new text> (N is a line number from /list).")
			return true
		}
		if n < 1 || n > len(m.draftLines) {
			m.addOutput(fmt.Sprintf("There is no line %d; the draft has %d.", n, len(m.draftLines)))
			return true
		}
		m.draftLines[n-1] = text
		m.addOutput(fmt.Sprintf("Line %d replaced.", n))
		return true
	}
	return false
}

// enableScript turns a saved script back on. SetItemScript/SetRoomScript run
// the compile check and the scripted-item caps again.
func (m *sessionModel) enableScript(target scriptTarget) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	info, ok := m.loadScriptInfo(room.id, target)
	if !ok {
		return
	}
	if !info.CanEdit {
		m.fail(service.ErrPermissionDenied)
		return
	}
	source := info.Source
	if strings.TrimSpace(source) == "" {
		m.addOutput("There is no script to enable.")
		return
	}
	var err error
	if target.room {
		err = m.world.SetRoomScript(m.ctx, room.id, source, true)
	} else {
		err = m.world.SetItemScript(m.ctx, room.id, target.slug, source, true)
	}
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Script enabled for " + target.label() + ".")
}

func (m *sessionModel) disableScript(target scriptTarget) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	info, ok := m.loadScriptInfo(room.id, target)
	if !ok {
		return
	}
	if !info.CanEdit {
		m.fail(service.ErrPermissionDenied)
		return
	}
	var err error
	if target.room {
		err = m.world.SetRoomScript(m.ctx, room.id, info.Source, false)
	} else {
		err = m.world.SetItemScript(m.ctx, room.id, target.slug, info.Source, false)
	}
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Script disabled for " + target.label() + ".")
}

func (m *sessionModel) showScript(target scriptTarget) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	info, ok := m.loadScriptInfo(room.id, target)
	if !ok {
		return
	}
	if info.Source == "" {
		m.addOutput("There is no script for " + target.label() + ".")
		return
	}
	m.addOutput(scriptHeader(target.label(), info))
	if info.RoomPolicy != "" && info.RoomPolicy != service.ScriptPolicyOpen {
		line := "Room script policy: " + service.ScriptPolicyLabel(info.RoomPolicy) + "."
		if info.NotRunning != "" {
			line += " Not running: " + info.NotRunning + "."
		}
		m.addOutput(line)
	} else if info.NotRunning != "" {
		m.addOutput("Not running: " + info.NotRunning + ".")
	}
	m.addOutput(info.Source)
}

// loadScriptInfo fetches target's script, reporting any error to the member.
func (m *sessionModel) loadScriptInfo(roomID int, target scriptTarget) (service.ScriptInfo, bool) {
	var info service.ScriptInfo
	var err error
	if target.room {
		info, err = m.world.RoomScript(m.ctx, roomID)
	} else {
		info, err = m.world.ItemScript(m.ctx, roomID, target.slug)
	}
	if err != nil {
		m.fail(err)
		return service.ScriptInfo{}, false
	}
	return info, true
}

// scriptHeader is the line shown above a script's source: its state, and who
// last edited it and when.
func scriptHeader(label string, info service.ScriptInfo) string {
	state := "enabled"
	if !info.Enabled {
		state = "disabled"
		if info.DisabledReason != "" {
			state += ": " + info.DisabledReason
		}
	}
	edited := "last edited by " + info.Author + " on " + info.UpdatedAt.UTC().Format("2006-01-02 15:04")
	return "Script for " + label + " (" + state + ") — " + edited
}

var policyExplanations = map[string]string{
	service.ScriptPolicyOpen:  "any member's scripts run",
	service.ScriptPolicyOwner: "only scripts written by the room's owner run",
	service.ScriptPolicyOff:   "no script runs",
}

// completePolicies completes the three script policies.
func completePolicies(*sessionModel, string) ([]completionCandidate, error) {
	return []completionCandidate{{Value: service.ScriptPolicyOpen}, {Value: service.ScriptPolicyOwner}, {Value: service.ScriptPolicyOff}}, nil
}

// scriptPolicy shows the room's script policy, or sets it.
func (m *sessionModel) scriptPolicy(args []string) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	if len(args) == 0 {
		current, err := m.world.GetRoomBySlug(m.ctx, room.slug)
		if err != nil {
			m.fail(err)
			return
		}
		policy := current.ScriptPolicy
		if policy == "" {
			policy = service.ScriptPolicyOpen
		}
		m.addOutput("Scripts in this room: " + policy + " (" + policyExplanations[policy] + ").")
		return
	}
	policy := strings.ToLower(args[0])
	if !service.ValidScriptPolicy(policy) {
		m.fail(service.ErrScriptPolicyInvalid)
		return
	}
	if err := m.world.SetScriptPolicy(m.ctx, room.id, policy); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Scripts in this room: " + policy + " (" + policyExplanations[policy] + ").")
}

func (m *sessionModel) showScriptLog(target scriptTarget) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	var lines []string
	var err error
	if target.room {
		lines, err = m.world.RoomScriptLog(m.ctx, room.id)
	} else {
		lines, err = m.world.ItemScriptLog(m.ctx, room.id, target.slug)
	}
	if err != nil {
		m.fail(err)
		return
	}
	if len(lines) == 0 {
		m.addOutput("The script log is empty.")
		return
	}
	for _, line := range lines {
		m.addOutput(line)
	}
}

func (m *sessionModel) createWorldRoom(args []string) {
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return
	}
	description := ""
	if len(args) == 2 {
		description = args[1]
	}
	room, err := m.world.CreateRoom(m.ctx, args[0], description)
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput(fmt.Sprintf("Created room: /world/rooms/%s", room.Slug))
}

func (m *sessionModel) currentWorldRoom() (roomObject, bool) {
	for node := m.currentLocation(); node != nil; node = node.Parent() {
		if room, ok := node.object.(roomObject); ok {
			return room, true
		}
	}
	return roomObject{}, false
}

// requireWorldRoom returns the current room, or reports why none is usable and
// returns false.
func (m *sessionModel) requireWorldRoom() (roomObject, bool) {
	room, ok := m.currentWorldRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return roomObject{}, false
	}
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return roomObject{}, false
	}
	return room, true
}

func (m *sessionModel) lookWorldRoom() {
	room, ok := m.currentWorldRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return
	}
	content, err := room.Display(m.filesystem())
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput(content)
}

func (m *sessionModel) sayInWorldRoom(args []string) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	if err := m.world.Say(m.ctx, room.id, strings.Join(args, " ")); err != nil {
		m.fail(err)
	}
}

func (m *sessionModel) goThroughDoor(args []string) tea.Cmd {
	room, ok := m.requireWorldRoom()
	if !ok {
		return nil
	}
	door, err := m.world.GetDoorBySlug(m.ctx, room.id, args[0])
	if err != nil {
		m.fail(err)
		return nil
	}
	target, err := m.filesystem().Resolve(m.filesystem().Root(), "/world/rooms/"+door.TargetRoomSlug)
	if err != nil {
		m.fail(err)
		return nil
	}
	m.location = target
	m.addOutput("You go through " + door.Name + " and enter " + door.TargetRoomName + ".")
	return m.syncWorldPresence()
}

func (m *sessionModel) createWorldDoor(args []string) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	returnName := ""
	if len(args) == 3 {
		returnName = args[2]
	}
	if err := m.world.CreateDoor(m.ctx, room.id, args[0], args[1], returnName); err != nil {
		m.fail(err)
		return
	}
	m.addOutput(fmt.Sprintf("Created a bidirectional door: %s -> %s", args[0], args[1]))
}

func (m *sessionModel) placeWorldItem(args []string) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	if err := m.world.CreateItem(m.ctx, room.id, args[0], strings.Join(args[1:], " ")); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Placed " + args[0] + ".")
}

func (m *sessionModel) describeWorldRoom(args []string) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	if err := m.world.SetRoomDescription(m.ctx, room.id, strings.Join(args, " ")); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Room description updated.")
}

func (m *sessionModel) examineWorldItem(args []string) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	item, err := m.world.ExamineItem(m.ctx, room.id, args[0])
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput(item.Name)
	m.addOutput(strings.Repeat("-", len([]rune(item.Name))))
	m.addOutput(item.Description)
	m.addOutput("Placed by " + item.Creator + ".")
	if item.ScriptEnabled && !item.ScriptActive {
		m.addOutput("(script not running here)")
		m.addOutput("Script by " + item.ScriptAuthor + ", last edited " + item.ScriptUpdatedAt.UTC().Format("2006-01-02") +
			". Read it with 'script show " + item.Slug + "' to see why it is not running.")
	} else if item.ScriptEnabled {
		if len(item.Verbs) == 0 {
			m.addOutput("Verbs: none")
		} else {
			m.addOutput("Verbs: " + strings.Join(item.Verbs, ", "))
		}
		by := "Script by " + item.ScriptAuthor + ", last edited " + item.ScriptUpdatedAt.UTC().Format("2006-01-02")
		m.addOutput(by + ". Read it with 'script show " + item.Slug + "'.")
		if len(item.Verbs) > 0 {
			m.addOutput("It seems to respond to commands; try 'verbs " + item.Slug + "'.")
		}
		m.addOutput("If it gets noisy, 'ignore " + item.Slug + "' silences it for you.")
	}
}

func (m *sessionModel) removeWorldItem(args []string) {
	room, ok := m.requireWorldRoom()
	if !ok {
		return
	}
	if err := m.world.DeleteItem(m.ctx, room.id, args[0]); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Item removed.")
}

func (m *sessionModel) syncWorldPresence() tea.Cmd {
	room, ok := m.currentWorldRoom()
	roomID := 0
	if ok {
		roomID = room.id
	}
	if roomID == m.worldRoomID {
		return nil
	}
	if m.worldCancel != nil {
		m.worldCancel()
		m.worldCancel = nil
	}
	m.worldGeneration++
	m.worldEvents = nil
	m.worldRoomID = roomID
	if roomID == 0 || m.world == nil {
		return nil
	}
	subscription, err := m.world.JoinRoom(m.ctx, roomID)
	if err != nil {
		m.worldRoomID = 0
		m.fail(err)
		return nil
	}
	m.worldEvents = subscription.Events
	m.worldCancel = subscription.Cancel
	return waitForWorldMessage(m.worldGeneration, m.worldEvents)
}

// tryVerbFirst handles a command that is not a command: "<verb> <item> [args...]"
// where the room has an item whose stored verbs include the verb means
// "use <item> <verb> [args...]". It costs one lookup, only on the unknown-command
// path, only in a room and only with at least two words; real commands always win
// because they are resolved first. It reports whether it ran the verb.
func (m *sessionModel) tryVerbFirst(args []string) bool {
	if len(args) < 2 || m.world == nil {
		return false
	}
	room, ok := m.currentWorldRoom()
	if !ok {
		return false
	}
	item, err := m.world.GetItemBySlug(m.ctx, room.id, args[1])
	if err != nil || !item.ScriptActive {
		return false
	}
	for _, verb := range item.Verbs {
		if verb == args[0] {
			m.useItem(append([]string{args[1], args[0]}, args[2:]...))
			return true
		}
	}
	return false
}
