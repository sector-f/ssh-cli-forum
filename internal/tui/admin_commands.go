package tui

import (
	"fmt"
	"strings"
	"time"
)

func (m *sessionModel) listAdminBoards() {
	m.listLocation([]string{"/boards"})
}

func (m *sessionModel) createAdminBoard(args []string) {
	description := ""
	if len(args) > 2 {
		description = strings.Join(args[2:], " ")
	}
	if err := m.session.CreateBoard(m.ctx, args[0], args[1], description); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Board created: " + args[0])
}

func (m *sessionModel) archiveAdminBoard(args []string) {
	if err := m.session.ArchiveBoard(m.ctx, args[0]); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Board status updated.")
}

func (m *sessionModel) listAdminInvites() {
	invites, err := m.session.ListInvites(m.ctx)
	if err != nil {
		m.fail(err)
		return
	}
	for _, invite := range invites {
		m.addOutput(fmt.Sprintf("%s  %-20s expires %s", invite.Code, invite.StatusAt(time.Now()), invite.ExpiresAt.Format("2006-01-02 15:04")))
	}
}

func (m *sessionModel) createAdminInvite(args []string) {
	duration := 7 * 24 * time.Hour
	for _, arg := range args {
		d, err := time.ParseDuration(arg)
		if err != nil {
			m.addOutput("Invalid duration: " + arg)
			return
		}
		duration = d
	}
	invite, err := m.session.CreateInvite(m.ctx, duration)
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Invitation created: " + invite.Code)
	m.addOutput("Expires: " + invite.ExpiresAt.Format(time.RFC3339))
}

func (m *sessionModel) revokeAdminInvite(args []string) {
	if err := m.session.RevokeInvite(m.ctx, args[0]); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Invitation revoked.")
}

func (m *sessionModel) setAdminUserStatus(args []string, status string) {
	if err := m.session.SetUserStatus(m.ctx, args[0], status); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("User updated.")
}

func (m *sessionModel) listUsers() {
	users, err := m.session.ListUsers(m.ctx)
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput("USERNAME              ROLE       STATUS")
	for _, u := range users {
		m.addOutput(fmt.Sprintf("%-21s %-10s %s", u.Username, u.Role, u.Status))
	}
}
