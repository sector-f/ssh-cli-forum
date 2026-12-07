package shell

import (
	"strings"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func (sh *shell) createAdminBoard(args []string) {
	description := ""
	if len(args) > 2 {
		description = strings.Join(args[2:], " ")
	}
	if err := sh.session.CreateBoard(sh.ctx, args[0], args[1], description); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Board created: " + args[0])
}

func (sh *shell) archiveAdminBoard(args []string) {
	if err := sh.session.ArchiveBoard(sh.ctx, args[0]); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Board archived.")
}

func (sh *shell) listAdminInvites() {
	invites, err := sh.session.ListInvites(sh.ctx)
	if err != nil {
		sh.fail(err)
		return
	}
	if len(invites) == 0 {
		sh.addOutput("No invitations.")
		return
	}
	now := time.Now()
	rows := [][]string{{"CODE", "STATUS", "EXPIRES"}}
	for _, invite := range invites {
		// An expiry means something only while the invitation can still be used.
		expires := ""
		if invite.RedeemableAt(now) == nil {
			expires = invite.ExpiresAt.Format("2006-01-02 15:04")
		}
		rows = append(rows, []string{invite.Code, invite.StatusAt(now), expires})
	}
	sh.writeColumns(rows)
}

func (sh *shell) createAdminInvite(args []string) {
	duration := 7 * 24 * time.Hour
	for _, arg := range args {
		d, err := time.ParseDuration(arg)
		if err != nil {
			sh.addOutput("Invalid duration: " + arg)
			return
		}
		duration = d
	}
	invite, err := sh.session.CreateInvite(sh.ctx, duration)
	if err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Invitation created: " + invite.Code)
	sh.addOutput("Expires: " + invite.ExpiresAt.Format(time.RFC3339))
}

func (sh *shell) revokeAdminInvite(args []string) {
	if err := sh.session.RevokeInvite(sh.ctx, args[0]); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Invitation revoked.")
}

func (sh *shell) setAdminUserStatus(args []string, status string) {
	if err := sh.session.SetUserStatus(sh.ctx, args[0], status); err != nil {
		sh.fail(err)
		return
	}
	if status == service.StatusSuspended {
		sh.addOutput(args[0] + " is suspended.")
	} else {
		sh.addOutput(args[0] + " is active again.")
	}
}

func (sh *shell) listUsers() {
	users, err := sh.session.ListUsers(sh.ctx)
	if err != nil {
		sh.fail(err)
		return
	}
	rows := [][]string{{"USERNAME", "ROLE", "STATUS"}}
	for _, u := range users {
		rows = append(rows, []string{u.Username, u.Role, u.Status})
	}
	sh.writeColumns(rows)
}
