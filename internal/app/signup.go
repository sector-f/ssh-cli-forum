package app

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/ssh"
	"github.com/ergochat/readline"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"go.uber.org/zap"
)

func handleSignup(logger *zap.Logger, s ssh.Session, forum *service.Forum) error {
	rl, err := newReadline(s, &readline.Config{HistoryLimit: -1})
	if err != nil {
		return fmt.Errorf("failed to create readline: %w", err)
	}
	defer rl.Close()

	var (
		inviteCode  string
		newUsername string
	)

	rl.SetPrompt("Enter invite code: ")
	for {
		line, err := rl.Readline()
		if err != nil {
			return fmt.Errorf("failed to get line: %w", err)
		}

		line = strings.TrimSpace(line)
		if line != "" {
			inviteCode = line
			break
		}
	}

	rl.SetPrompt("Enter desired username: ")
	for {
		line, err := rl.Readline()
		if err != nil {
			return fmt.Errorf("failed to get line: %w", err)
		}

		line = strings.TrimSpace(line)
		if line != "" {
			newUsername = line
			break
		}
	}

	logger = logger.With(zap.String("username", newUsername))

	err = forum.Register(s.Context(), newUsername, s.PublicKey().Marshal(), inviteCode)
	if err != nil {
		logger.Warn("Failed to create user", zap.Error(err))
	}

	return err
}
