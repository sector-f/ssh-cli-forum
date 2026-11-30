package tui

import (
	"fmt"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// The script-admin command group. Every action goes through the world session,
// which checks the administrator capability itself.

func (m *sessionModel) requireWorld() bool {
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return false
	}
	return true
}

func (m *sessionModel) listScriptedObjects() {
	if !m.requireWorld() {
		return
	}
	objects, err := m.world.ListScriptedObjects(m.ctx)
	if err != nil {
		m.fail(err)
		return
	}
	if len(objects) == 0 {
		m.addOutput("No room or item has a script.")
		return
	}
	for _, line := range service.FormatScriptList(objects) {
		m.addOutput(line)
	}
}

func (m *sessionModel) scriptingStatus() {
	if !m.requireWorld() {
		return
	}
	status, err := m.world.ScriptingStatus(m.ctx)
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput(status.String())
}

func (m *sessionModel) setScriptingEnabled(enabled bool) {
	if !m.requireWorld() {
		return
	}
	if err := m.world.SetScriptingEnabled(m.ctx, enabled); err != nil {
		m.fail(err)
		return
	}
	if enabled {
		m.addOutput("Scripting is switched on.")
		return
	}
	m.addOutput("Scripting is switched off. No script runs until it is switched on again.")
}

func (m *sessionModel) disableScriptAsAdmin(args []string) {
	if !m.requireWorld() {
		return
	}
	changed, err := m.world.DisableScript(m.ctx, args[0], strings.Join(args[1:], " "))
	if err != nil {
		if changed {
			m.addOutput("The script on " + args[0] + " was switched off, but something else failed:")
		}
		m.fail(err)
		return
	}
	if !changed {
		m.addOutput("That script was already switched off.")
		return
	}
	m.addOutput("Switched off the script on " + args[0] + ". Its author has been told.")
}

func (m *sessionModel) banScripter(args []string) {
	if !m.requireWorld() {
		return
	}
	disabled, err := m.world.BanScripter(m.ctx, args[0], strings.Join(args[1:], " "))
	if err != nil {
		// Part of the job may have been done: say what, then what failed. Running
		// the same command again finishes the rest.
		if len(disabled) > 0 {
			m.addOutput(fmt.Sprintf("%d script(s) were switched off before the failure:", len(disabled)))
			for _, path := range disabled {
				m.addOutput("  " + path)
			}
		}
		m.fail(err)
		return
	}
	m.addOutput(fmt.Sprintf("%s can no longer enable scripts. %d script(s) switched off.", args[0], len(disabled)))
	for _, path := range disabled {
		m.addOutput("  " + path)
	}
}

func (m *sessionModel) unbanScripter(args []string) {
	if !m.requireWorld() {
		return
	}
	was, err := m.world.UnbanScripter(m.ctx, args[0])
	if err != nil {
		m.fail(err)
		return
	}
	if !was {
		m.addOutput(args[0] + "'s scripting was not suspended.")
		return
	}
	m.addOutput(args[0] + " may script again. Scripts that were switched off stay off until they enable them.")
}

func (m *sessionModel) listScriptBans() {
	if !m.requireWorld() {
		return
	}
	bans, err := m.world.ScriptBans(m.ctx)
	if err != nil {
		m.fail(err)
		return
	}
	if len(bans) == 0 {
		m.addOutput("Nobody's scripting is suspended.")
		return
	}
	for _, line := range service.FormatScriptBans(bans) {
		m.addOutput(line)
	}
}
