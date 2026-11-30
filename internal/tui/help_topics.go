package tui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// A help topic is a page that is not a command: `help <topic>` prints it. A command
// named like a topic wins, so a topic must not reuse a command's name.
type helpTopic struct {
	Name        string
	Description string
	Lines       func() []string
}

// helpTopicList is the registry; tests add to it temporarily.
var helpTopicList = []helpTopic{
	{Name: "scripting", Description: "How to give items and rooms behaviour with Lua scripts.",
		Lines: func() []string { return scriptingHelp(service.DefaultScriptLimits()) }},
}

func helpTopics() []helpTopic { return helpTopicList }

func lookupHelpTopic(name string) (helpTopic, bool) {
	for _, topic := range helpTopics() {
		if strings.EqualFold(topic.Name, name) {
			return topic, true
		}
	}
	return helpTopic{}, false
}

func helpTopicNames() []string {
	topics := helpTopics()
	names := make([]string, len(topics))
	for i, topic := range topics {
		names[i] = topic.Name
	}
	sort.Strings(names)
	return names
}

// completeHelpSubjects completes help's first argument: a command or a topic.
func completeHelpSubjects(m *sessionModel, _ string) ([]completionCandidate, error) {
	var options []completionCandidate
	if m != nil {
		for _, name := range commandNamesForContext(m) {
			options = append(options, completionCandidate{Value: name})
		}
	}
	for _, name := range helpTopicNames() {
		options = append(options, completionCandidate{Value: name})
	}
	return options, nil
}

func helpBytes(n int) string {
	switch {
	case n >= 1<<20 && n%(1<<20) == 0:
		return fmt.Sprintf("%d MB", n>>20)
	case n >= 1<<10 && n%(1<<10) == 0:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// The example scripts in the scripting help. Each is compiled and run by a test,
// so what the help promises is what the engine does.
const (
	helpExampleParrot = `tick = 30
function on_say(ev)
  self:set("heard", ev.text)
end
function on_tick(ev)
  local heard = self:get("heard")
  if heard then
    self:set("heard", nil)
    room.say(heard)
  end
end`

	helpExampleGuestbook = `verbs = {
  sign = function(ev)
    local entries = self:get("entries") or {}
    entries[#entries + 1] = ev.actor .. ": " .. table.concat(ev.args, " ")
    self:set("entries", entries)
    room.say("Thanks for signing, " .. ev.actor .. "!")
  end,
  read = function(ev)
    room.tell(ev.actor, table.concat(self:get("entries") or {"(empty)"}, " | "))
  end,
}`

	helpExampleGreeter = `function on_enter(ev)
  local visits = (self:get("visits") or 0) + 1
  self:set("visits", visits)
  room.say("Welcome, " .. ev.actor .. "! You are visitor number " .. visits .. ".")
end`
)

// scriptingHelp is the member-facing reference printed by `help scripting`. Every
// number in it comes from limits. Commands you can type are in single quotes, other
// quoted text in double quotes; a test checks that each quoted command exists.
func scriptingHelp(l service.ScriptLimits) []string {
	r, e := l.Runtime, l.Engine
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	example := func(title, source string) {
		out = append(out, "", "Example: "+title)
		for _, line := range strings.Split(source, "\n") {
			out = append(out, "    "+line)
		}
	}

	add("Scripting")
	add("---------")
	add("A script is a small Lua program on an item or a room. It runs on the server, only while someone is")
	add("in the room, and reacts to people arriving, leaving and speaking, to a timer and to verbs.")
	add("Anyone can read any script ('script show'); only its creator, the room's owner and administrators")
	add("can change it.")
	add("")
	add("Commands (leave the item out to act on the room's own script)")
	add("  'script write [item]'   write a script; finish with a single '.' on its own line ('..' types a '.')")
	add("  'script edit [item]'    start from the current source; while writing: /list, /edit N text, /undo, /cancel")
	add("  'script show [item]'    read it and see who last edited it     'script log [item]'  its errors and log()")
	add("  'script enable [item]'  turn it on again   'script disable [item]'  turn it off, keeping it")
	add("  'script policy [value]' what the room runs: open (anyone's), owner (only the owner's) or off; owner only")
	add("  'use <item> <verb> [args...]'  run a verb; \"<verb> <item> [args...]\" works too unless it is a command")
	add("  'verbs <item>'  list an item's verbs    'ignore <item>', 'unignore <item>', 'ignored'  mute an item")
	add("  'notices'  why a script of yours was switched off     'program [item]'  is 'script write'")
	add("")
	add("Handlers are global functions that each receive one event table")
	add("  on_enter  on_leave  on_say  on_examine  on_tick")
	add("  ev.kind (\"enter\", \"leave\", \"say\", \"examine\", \"tick\" or \"verb\")  ev.actor (who; empty for a tick)")
	add("  ev.text (what was said)  ev.verb, ev.args (a verb and its arguments, a table)  ev.now (unix seconds)")
	add("  tick = 30   seconds between on_tick events (at least %d)", int(r.MinTick/r.TickUnit))
	add("  verbs = { sign = function(ev) ... end }   declare verbs at the top level of the script: the list")
	add("  saved with it is what 'verbs' shows and 'use' accepts")
	add("")
	add("What a script can use")
	add("  self.name  self.room    the names of the item and the room")
	add("  self:get(key)  self:set(key, value)   memory that survives restarts (strings, numbers, booleans,")
	add("    tables): at most %d keys, keys up to %d bytes, a value up to %s", r.MaxStateKeys, e.MaxKeyLength, helpBytes(e.MaxValueBytes))
	add("  room.say(text)  room.emote(text)  room.tell(member, text)  room.occupants()")
	add("  log(text)    a line for 'script log', which only the script's editors can read")
	add("")
	add("Lua here is stock Lua, with these differences")
	add("  string.find(s, text) is a literal search; string.replace(s, old, new) replaces every occurrence;")
	add("  there are no patterns (no match, gmatch or gsub) and no os, io, require, load or print")
	add("  string.rep, string.replace and table.concat refuse results over %s; string.format takes at most", helpBytes(e.MaxStringBytes))
	add("  %d conversions, widths up to %d, and only strings, numbers, booleans and nil (use tostring)", e.MaxFormatConversions, e.MaxFormatWidth)
	add("")
	add("Rules worth knowing")
	add("  Variables vanish when the room empties, on a reload and on a restart; keep what matters with self:set.")
	add("  Scripts hear everything said in their room, so such a room is not private. Scripts never hear scripts.")
	add("  Each item may speak once per %v (burst of %d); replies to 'use' and 'examine' are allowed one per", r.OutputInterval, r.OutputBurst)
	add("  %v (burst of %d). Extra lines are dropped, never queued. At most %d lines per event.", r.ReplyInterval, r.ReplyBurst, e.MaxEmits)
	add("")
	add("Limits")
	add("  %v per handler, %s allocated per handler, %s kept in variables, source up to %s.",
		e.Timeout, helpBytes(int(e.MaxAllocBytes)), helpBytes(e.MaxStateBytes), helpBytes(l.MaxSourceBytes))
	add("  A member's scripts share %v of run time per second (saved up to %v); beyond that their events", r.OwnerCPUPerSecond, r.OwnerCPUBurst)
	add("  are skipped until it recovers. A room holds %d scripted items at most, a member %d in the whole world.", r.MaxScriptedItemsPerRoom, r.MaxScriptedItemsPerMember)
	add("  A script that times out %d times in a row, or breaks a memory limit, is switched off, and you get a notice.", r.MaxConsecutiveTimeouts)

	example("a parrot, which repeats the last thing it heard", helpExampleParrot)
	example("a guestbook, used with \"sign guestbook hello\" and \"read guestbook\"", helpExampleGuestbook)
	example("a greeter, which welcomes everyone who comes in", helpExampleGreeter)
	return out
}
