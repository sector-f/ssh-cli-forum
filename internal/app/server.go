package app

import (
	"errors"
	"fmt"
	"time"

	"github.com/charmbracelet/ssh"
	"github.com/charmbracelet/wish"
	"github.com/charmbracelet/wish/activeterm"
	"github.com/ergochat/readline"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/shell"
	"github.com/sector-f/ssh-cli-forum/internal/storage/sqlite"
	"go.uber.org/zap"
)

type Config struct {
	ListenAddress string
	DatabasePath  string
	HostKeyPath   string
}

// Run initializes the application and serves SSH sessions until the server
// stops. Runtime construction stays here so the command entry point remains
// small and storage implementations can be replaced without changing the TUI.
func Run(cfg Config) error {
	if cfg.ListenAddress == "" {
		return fmt.Errorf("listen address cannot be empty")
	}
	if cfg.DatabasePath == "" {
		return fmt.Errorf("database path cannot be empty")
	}
	if cfg.HostKeyPath == "" {
		return fmt.Errorf("host key path cannot be empty")
	}

	logger, err := zap.NewProduction()
	if err != nil {
		return fmt.Errorf("create logger: %w", err)
	}
	defer logger.Sync()

	store, err := sqlite.Open(cfg.DatabasePath)
	if err != nil {
		return fmt.Errorf("open SQLite storage: %w", err)
	}
	if err := store.Migrate(); err != nil {
		store.Close()
		return fmt.Errorf("migrate SQLite storage: %w", err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			logger.Warn("Failed to close storage", zap.Error(err))
		}
	}()

	forum := service.NewForum(store)

	server, err := wish.NewServer(
		wish.WithAddress(cfg.ListenAddress),
		wish.WithHostKeyPath(cfg.HostKeyPath),
		wish.WithPublicKeyAuth(authHandler(logger, forum)),
		// wish runs middleware in reverse order, so this list reads innermost
		// first: activeterm runs first, then logging, then signup, and the shell
		// last. Signup must sit after the shell in the list so it runs before
		// it: the "signup" user is handled there and never reaches the shell,
		// which would otherwise look for an account with that name.
		wish.WithMiddleware(
			shellMiddleware(logger, forum),
			signupMiddleware(logger, forum),
			loggingMiddleware(logger),
			activeterm.Middleware(),
		),
	)
	if err != nil {
		return fmt.Errorf("create SSH server: %w", err)
	}

	logger.Info("Starting server", zap.String("address", cfg.ListenAddress))
	if err := server.ListenAndServe(); err != nil {
		logger.Error("Failed to run server", zap.Error(err))
		return fmt.Errorf("run SSH server: %w", err)
	}
	return nil
}

func authHandler(logger *zap.Logger, forum *service.Forum) ssh.PublicKeyHandler {
	return func(ctx ssh.Context, key ssh.PublicKey) bool {
		username := ctx.User()
		logger.With(
			zap.String("username", username),
			zap.String("session_id", ctx.SessionID()),
			zap.String("remote_addr", ctx.RemoteAddr().String()),
			zap.String("client_version", ctx.ClientVersion()),
		).Info("Authenticating user")
		if username == service.SignupUsername {
			return true
		}
		user, err := forum.Authenticate(ctx, username, key.Marshal())
		if err != nil {
			if !errors.Is(err, service.ErrPermissionDenied) && !errors.Is(err, service.ErrUserSuspended) {
				logger.Error("Failed to authenticate user", zap.Error(err))
			}
			return false
		}
		if err := forum.RecordLogin(ctx, user.ID); err != nil {
			// Recording the login is best effort; it must never lock a member out.
			logger.Error("Failed to update last-seen timestamp", zap.Error(err))
		}
		return true
	}
}

func loggingMiddleware(logger *zap.Logger) wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			started := time.Now()
			pty, _, _ := sess.Pty()
			logger.Info("Connected",
				zap.String("user", sess.User()),
				zap.String("remote-addr", sess.RemoteAddr().String()),
				zap.String("term", pty.Term),
				zap.Int("width", pty.Window.Width),
				zap.Int("height", pty.Window.Height),
				zap.String("client-version", sess.Context().ClientVersion()),
			)
			next(sess)
			logger.Info("Disconnected",
				zap.String("user", sess.User()),
				zap.String("remote-addr", sess.RemoteAddr().String()),
				zap.Duration("duration", time.Since(started)),
			)
		}
	}
}

// shellMiddleware runs the forum shell for a signed-in member. It is the end of
// the chain, so it never calls next.
func shellMiddleware(logger *zap.Logger, forum *service.Forum) wish.Middleware {
	return func(ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			if err := runShell(sess, forum); err != nil {
				logger.Warn("Shell ended with an error", zap.String("user", sess.User()), zap.Error(err))
				fmt.Fprintf(sess, "Unable to start forum session: %v\r\n", err)
			}
		}
	}
}

func runShell(sess ssh.Session, forum *service.Forum) error {
	session, err := forum.SessionFor(sess.Context(), sess.User())
	if err != nil {
		return err
	}
	user, err := session.Me(sess.Context())
	if err != nil {
		return err
	}
	rl, err := newReadline(sess, &readline.Config{
		// Only commands go in history, and only in memory: shell.Run saves them.
		HistoryLimit:           1000,
		DisableAutoSaveHistory: true,
	})
	if err != nil {
		return err
	}
	defer rl.Close()
	return shell.Run(sess.Context(), rl, session, user)
}

func signupMiddleware(logger *zap.Logger, forum *service.Forum) wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			if sess.User() != service.SignupUsername {
				next(sess)
				return
			}
			if err := handleSignup(logger, sess, forum); err != nil {
				fmt.Fprintf(sess, "Error: %s\r\n", err)
				_ = sess.Exit(1)
				return
			}
			fmt.Fprintln(sess, "User created successfully")
		}
	}
}
