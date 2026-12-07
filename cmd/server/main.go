// Command server runs the forum's SSH server. It applies any pending database
// migrations before it starts listening.
//
// Usage:
//
//	server [--listen 127.0.0.1:2222] [--db ./forum.db] [--host-key-path id_ed25519]
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/sector-f/ssh-cli-forum/internal/app"
	"github.com/spf13/pflag"
)

func main() {
	cfg, err := parseFlags(os.Args[1:])
	if errors.Is(err, pflag.ErrHelp) {
		return
	}
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		// After the context is done, call stop to restore the default signal
		// handling, so that a second Ctrl-C ends the process immediately.
		stop()
	}()

	if err := app.Run(ctx, cfg); err != nil {
		log.Fatal(err)
	}
}

func parseFlags(args []string) (app.Config, error) {
	cfg := app.Config{
		ListenAddress: "127.0.0.1:2222",
		DatabasePath:  "./forum.db",
		HostKeyPath:   "id_ed25519",
	}

	flags := pflag.NewFlagSet("server", pflag.ContinueOnError)
	flags.StringVar(&cfg.ListenAddress, "listen", cfg.ListenAddress, "SSH listen address")
	flags.StringVar(&cfg.DatabasePath, "db", cfg.DatabasePath, "Path to the SQLite database")
	flags.StringVar(&cfg.HostKeyPath, "host-key-path", cfg.HostKeyPath, "Path to the SSH host private key")

	if err := flags.Parse(args); err != nil {
		return app.Config{}, err
	}
	if flags.NArg() > 0 {
		return app.Config{}, fmt.Errorf("unexpected positional arguments: %s", strings.Join(flags.Args(), " "))
	}
	return cfg, nil
}
