package tui

import (
	"fmt"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// access shows or changes the permissions of the current location. It knows
// nothing about any particular type: the object says which permissions it has.
func (m *sessionModel) access(args []string) {
	object, ok := m.currentLocation().object.(permissioned)
	if !ok {
		m.addOutput("This location has no configurable permissions.")
		return
	}
	switch len(args) {
	case 0:
		m.showPermissions(object, "")
		return
	case 1:
		m.addOutput("Usage: access <permission> everyone|nobody")
		return
	}

	key, word, users := args[0], strings.ToLower(args[1]), args[2:]
	var base service.DefaultAudience
	switch word {
	case "everyone":
		base = service.AudienceEveryone
	case "nobody":
		base = service.AudienceNobody
	case "only", "everyone-except":
		m.addOutput("Lists of users are not supported yet; use everyone or nobody.")
		return
	default:
		m.addOutput("Unknown audience " + word + "; use everyone or nobody.")
		return
	}
	if len(users) > 0 {
		m.addOutput("'" + word + "' does not take user names.")
		return
	}
	if err := object.SetPermission(m.filesystem(), key, base, nil); err != nil {
		m.fail(err)
		return
	}
	m.showPermissions(object, key)
}

// showPermissions prints the object's permission with the given key, or all of
// them when key is empty.
func (m *sessionModel) showPermissions(object permissioned, key string) {
	settings, err := object.Permissions(m.filesystem())
	if err != nil {
		m.fail(err)
		return
	}
	for _, setting := range settings {
		if key == "" || setting.Key == key {
			m.addOutput(permissionSentence(setting))
		}
	}
}

// permissionSentence describes one rule in prose.
func permissionSentence(setting service.PermissionSetting) string {
	audience := "anyone"
	if setting.Base == service.AudienceNobody {
		audience = "closed"
	}
	return fmt.Sprintf("%s: %s.", setting.Label, audience)
}

// writePermissions adds one line per rule to a Display.
func writePermissions(content *strings.Builder, settings []service.PermissionSetting) {
	for _, setting := range settings {
		content.WriteString(permissionSentence(setting) + "\n")
	}
}
