package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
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

// shutdownGrace is how long Run waits for sessions to finish after ctx is done.
const shutdownGrace = 10 * time.Second

// Run initializes the application and serves SSH sessions until ctx is done.
func Run(ctx context.Context, cfg Config) error {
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

	var running sessions
	server, err := newServer(cfg, logger, forum, &running)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", cfg.ListenAddress)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	logger.Info("Starting server", zap.String("address", cfg.ListenAddress))
	if err := serve(ctx, logger, server, ln, &running, shutdownGrace); err != nil {
		logger.Error("Failed to run server", zap.Error(err))
		return fmt.Errorf("run SSH server: %w", err)
	}
	return nil
}

// newServer returns the SSH server that Run serves, configured with public-key
// authentication and every middleware in order.
func newServer(cfg Config, logger *zap.Logger, forum *service.Forum, running *sessions) (*ssh.Server, error) {
	server, err := wish.NewServer(
		wish.WithAddress(cfg.ListenAddress),
		wish.WithHostKeyPath(cfg.HostKeyPath),
		wish.WithPublicKeyAuth(authHandler(logger, forum)),
		// wish runs middleware from last to first, so the order is trackSessions,
		// recoverPanics, activeterm, logging, signup, and then the shell. Signup
		// must run before the shell, because otherwise the shell would look up an
		// account named "signup".
		wish.WithMiddleware(
			shellMiddleware(logger, forum),
			signupMiddleware(logger, forum),
			loggingMiddleware(logger),
			activeterm.Middleware(),
			recoverPanics(logger),
			trackSessions(running),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("create SSH server: %w", err)
	}
	return server, nil
}

// sessions counts running session handlers. After close is called, sessions
// turns away new handlers, so shutdown waits for a set of handlers that cannot
// grow.
type sessions struct {
	mu      sync.Mutex
	closed  bool
	running sync.WaitGroup
}

// start reports whether a new session may run. If it returns true, call done
// when the session ends.
func (s *sessions) start() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.running.Add(1)
	return true
}

func (s *sessions) done() {
	s.running.Done()
}

// close turns away new sessions. The returned channel is closed once the
// sessions already running have finished.
func (s *sessions) close() <-chan struct{} {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()

	finished := make(chan struct{})
	go func() {
		s.running.Wait()
		close(finished)
	}()
	return finished
}

// trackSessions counts running session handlers, and ends a session that starts
// after shutdown has begun.
func trackSessions(running *sessions) wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			if !running.start() {
				return
			}
			defer running.done()
			next(sess)
		}
	}
}

// recoverPanics recovers a panic in a session handler and logs it, so that the
// panic ends only that session instead of stopping the server.
func recoverPanics(logger *zap.Logger) wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			defer func() {
				if r := recover(); r != nil {
					logger.Error("Session panicked",
						zap.String("user", sess.User()),
						zap.String("remote_addr", sess.RemoteAddr().String()),
						zap.Any("panic", r),
						zap.Stack("stack"),
					)
				}
			}()
			next(sess)
		}
	}
}

// serve runs server on ln until ctx is done. Then it turns away new sessions,
// closes every connection, and waits up to grace for the running session
// handlers to return.
func serve(
	ctx context.Context,
	logger *zap.Logger,
	server *ssh.Server,
	ln net.Listener,
	running *sessions,
	grace time.Duration,
) error {
	served := make(chan error, 1)
	go func() { served <- server.Serve(ln) }()

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}

	logger.Info("Shutting down")
	finished := running.close()
	_ = server.Close()
	if err := <-served; err != nil && !errors.Is(err, ssh.ErrServerClosed) {
		return err
	}

	select {
	case <-finished:
	case <-time.After(grace):
		logger.Warn("Sessions did not finish before the grace period ended", zap.Duration("grace", grace))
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
		if _, err := forum.Authenticate(ctx, username, key.Marshal()); err != nil {
			if !errors.Is(err, service.ErrPermissionDenied) && !errors.Is(err, service.ErrUserSuspended) {
				logger.Error("Failed to authenticate user", zap.Error(err))
			}
			return false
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
				zap.String("remote_addr", sess.RemoteAddr().String()),
				zap.String("term", pty.Term),
				zap.Int("width", pty.Window.Width),
				zap.Int("height", pty.Window.Height),
				zap.String("client_version", sess.Context().ClientVersion()),
			)
			next(sess)
			logger.Info("Disconnected",
				zap.String("user", sess.User()),
				zap.String("remote_addr", sess.RemoteAddr().String()),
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
			if err := runShell(sess, logger, forum); err != nil {
				logger.Warn("Shell ended with an error", zap.String("user", sess.User()), zap.Error(err))
				fmt.Fprintf(sess, "Unable to start forum session: %v\r\n", err)
			}
		}
	}
}

func runShell(sess ssh.Session, logger *zap.Logger, forum *service.Forum) error {
	session, err := forum.SessionFor(sess.Context(), sess.User())
	if err != nil {
		return err
	}
	user, err := session.Me(sess.Context())
	if err != nil {
		return err
	}
	connection := forum.Connect(user.ID)
	defer connection.Close()
	lastSeen, leave := recordVisit(sess.Context(), logger, forum, user.ID)
	defer leave()
	rl, err := newReadline(sess, &readline.Config{
		// shell.Run saves only commands to the history, and the history stays in
		// memory.
		HistoryLimit:           1000,
		DisableAutoSaveHistory: true,
	})
	if err != nil {
		return err
	}
	defer rl.Close()
	return shell.Run(sess.Context(), rl, session, user, lastSeen, connection.Notices)
}

// recordVisit records that a member has connected. It returns the time the
// member was last seen before this connection, and a function that records that
// they have left. recordVisit logs failures instead of returning them, because a
// failure to record a visit must never stop a member from connecting.
func recordVisit(
	ctx context.Context,
	logger *zap.Logger,
	forum *service.Forum,
	userID int,
) (lastSeen time.Time, leave func()) {
	lastSeen, err := forum.RecordSeen(ctx, userID)
	if err != nil {
		logger.Error("Failed to record a connection", zap.Error(err))
	}
	return lastSeen, func() {
		// When a member closes their terminal, their network drops, or the server
		// shuts down, the connection's context is already cancelled by the time
		// the shell returns. Under that context this write would fail at once and
		// last seen would never be recorded.
		if _, err := forum.RecordSeen(context.WithoutCancel(ctx), userID); err != nil {
			logger.Error("Failed to record a disconnection", zap.Error(err))
		}
	}
}

func signupMiddleware(logger *zap.Logger, forum *service.Forum) wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			if sess.User() != service.SignupUsername {
				next(sess)
				return
			}
			if err := handleSignup(logger, sess, forum); err != nil {
				if !errors.Is(err, errSignupAborted) {
					fmt.Fprintf(sess, "Error: %s\r\n", err)
					_ = sess.Exit(1)
				}
				return
			}
		}
	}
}
