package shell

import (
	"context"
	"fmt"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// access shows or changes the permissions of the current location. It knows
// nothing about any particular type: the object says which permissions it has.
func (sh *shell) access(ctx context.Context, args []string) {
	object, ok := sh.currentLocation().object.(permissioned)
	if !ok {
		sh.addOutput("Nothing here has permissions to change.")
		return
	}
	switch len(args) {
	case 0:
		sh.showPermissions(ctx, object, "")
		return
	case 1:
		sh.addOutput("Usage: access <permission> everyone|nobody|only <user>...|everyone-except <user>...")
		return
	}

	key, word, users := args[0], strings.ToLower(args[1]), args[2:]
	var base service.Audience
	switch word {
	case "everyone", "everyone-except":
		base = service.AudienceEveryone
	case "nobody", "only":
		base = service.AudienceNobody
	default:
		sh.addOutput("Unknown audience " + word + "; use everyone, nobody, only, or everyone-except.")
		return
	}
	switch {
	case isListAudience(word) && len(users) == 0:
		sh.addOutput("'" + word + "' needs at least one user name.")
		return
	case !isListAudience(word) && len(users) > 0:
		sh.addOutput("'" + word + "' does not take user names.")
		return
	}
	if err := object.SetPermission(ctx, sh.filesystem(), key, base, users); err != nil {
		sh.fail(err)
		return
	}
	sh.showPermissions(ctx, object, key)
}

// isListAudience reports whether an audience word is followed by user names.
func isListAudience(word string) bool {
	return strings.EqualFold(word, "only") || strings.EqualFold(word, "everyone-except")
}

// followsListAudience reports whether the arguments before a user name, which
// are the permission, the audience word and any earlier names, call for names.
func followsListAudience(preceding []string) bool {
	return len(preceding) >= 2 && isListAudience(preceding[1])
}

// showPermissions prints the object's permission with the given key, or all of
// them when key is empty.
func (sh *shell) showPermissions(ctx context.Context, object permissioned, key string) {
	settings, err := object.Permissions(ctx, sh.filesystem())
	if err != nil {
		sh.fail(err)
		return
	}
	for _, setting := range settings {
		if key == "" || setting.Key == key {
			sh.addOutput(permissionSentence(setting))
		}
	}
}

// permissionSentence describes one rule in prose.
func permissionSentence(setting service.PermissionSetting) string {
	names := strings.Join(setting.Except, ", ")
	var audience string
	switch {
	case setting.Base == service.AudienceNobody && names == "":
		audience = "nobody"
	case setting.Base == service.AudienceNobody:
		audience = "only " + names
	case names == "":
		audience = "everyone"
	default:
		audience = "everyone except " + names
	}
	return fmt.Sprintf("%s: %s.", setting.Label, audience)
}

// writePermissions adds one line per rule to a Display.
func writePermissions(content *strings.Builder, settings []service.PermissionSetting) {
	for _, setting := range settings {
		content.WriteString(permissionSentence(setting) + "\n")
	}
}
