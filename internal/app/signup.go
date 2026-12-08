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

// errSignupAborted means that the member gave up by pressing Ctrl-C or Ctrl-D,
// or that the connection ended. signupMiddleware prints nothing for it.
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
// with register. If the username is not valid or is already taken, signup asks
// for another one. If register returns any other error, signup stops and
// returns that error.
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
	fmt.Fprintln(out, "A username must be 3 to 20 characters long and can contain letters, digits, '_', and '-'.")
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
		fmt.Fprintf(out, "Welcome, %s. To start, connect again as %s with the same SSH key.\n", username, username)
		return nil
	}
}
