package shell

import (
	"context"
	"strings"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func (sh *shell) createAdminBoard(ctx context.Context, args []string) {
	description := ""
	if len(args) > 2 {
		description = strings.Join(args[2:], " ")
	}
	if err := sh.session.CreateBoard(ctx, args[0], args[1], description); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Board created: " + args[0])
}

func (sh *shell) archiveAdminBoard(ctx context.Context, args []string) {
	if err := sh.session.ArchiveBoard(ctx, args[0]); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Board archived.")
}

func (sh *shell) listAdminInvites(ctx context.Context) {
	invites, err := sh.session.ListInvites(ctx)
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

func (sh *shell) createAdminInvite(ctx context.Context, args []string) {
	duration := 7 * 24 * time.Hour
	for _, arg := range args {
		d, err := time.ParseDuration(arg)
		if err != nil {
			sh.addOutput("Invalid duration: " + arg)
			return
		}
		duration = d
	}
	invite, err := sh.session.CreateInvite(ctx, duration)
	if err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Invitation created: " + invite.Code)
	sh.addOutput("Expires: " + invite.ExpiresAt.Format(time.RFC3339))
}

func (sh *shell) revokeAdminInvite(ctx context.Context, args []string) {
	if err := sh.session.RevokeInvite(ctx, args[0]); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Invitation revoked.")
}

func (sh *shell) setAdminUserStatus(ctx context.Context, args []string, status string) {
	if err := sh.session.SetUserStatus(ctx, args[0], status); err != nil {
		sh.fail(err)
		return
	}
	if status == service.StatusSuspended {
		sh.addOutput(args[0] + " is suspended.")
	} else {
		sh.addOutput(args[0] + " is active again.")
	}
}

func (sh *shell) listUsers(ctx context.Context) {
	users, err := sh.session.ListUsers(ctx)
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
