package app

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/ssh"
	"github.com/ergochat/readline"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"go.uber.org/zap"
)

// errSignupAborted means the member gave up (Ctrl-C or Ctrl-D) or the
// connection ended. Nothing is printed for it.
var errSignupAborted = errors.New("signup aborted")

func handleSignup(logger *zap.Logger, s ssh.Session, forum *service.Forum) error {
	rl, err := newReadline(s, &readline.Config{HistoryLimit: -1})
	if err != nil {
		return fmt.Errorf("failed to create readline: %w", err)
	}
	defer rl.Close()

	readLine := func(prompt string) (string, error) {
		rl.SetPrompt(prompt)
		return rl.Readline()
	}
	register := func(username, inviteCode string) error {
		err := forum.Register(s.Context(), username, s.PublicKey().Marshal(), inviteCode)
		if err != nil {
			logger.Warn("Failed to create user", zap.String("username", username), zap.Error(err))
		}
		return err
	}
	return signup(readLine, rl, register)
}

// signup asks for an invitation code and a username, and creates the account
// with register. A username that is not valid or is already taken is asked for
// again. Any other error from register ends the signup and is returned.
func signup(
	readLine func(prompt string) (string, error),
	out io.Writer,
	register func(username, inviteCode string) error,
) error {
	ask := func(prompt string) (string, error) {
		for {
			line, err := readLine(prompt)
			if err != nil {
				return "", errSignupAborted
			}
			if line = strings.TrimSpace(line); line != "" {
				return line, nil
			}
		}
	}

	inviteCode, err := ask("Enter invite code: ")
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Usernames are 3 to 20 characters: letters, digits, '_' and '-'.")
	for {
		username, err := ask("Enter desired username: ")
		if err != nil {
			return err
		}
		if err := service.ValidateUsername(username); err != nil {
			fmt.Fprintln(out, err)
			continue
		}
		err = register(username, inviteCode)
		if errors.Is(err, service.ErrUserExists) {
			fmt.Fprintln(out, "That name is taken.")
			continue
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Welcome, %s. Connect again as %s, with the same SSH key, to start.\n", username, username)
		return nil
	}
}
