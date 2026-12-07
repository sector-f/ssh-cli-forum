// Command forumctl works on the forum's database directly, without the server:
// it applies migrations, shows which have run, takes backups, and creates the
// first administrator. Everything else is done over SSH.
package main

import (
	"fmt"
	"os"

	"github.com/charmbracelet/ssh"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/storage/sqlite"
	"github.com/spf13/cobra"
	"go.uber.org/zap"
)

var dbPath string
var logger *zap.Logger

func main() {
	var err error
	logger, err = zap.NewProduction()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer logger.Sync()

	root := &cobra.Command{
		Use:          "forumctl",
		Short:        "Manage the SSH community forum database",
		SilenceUsage: true,
	}
	root.PersistentFlags().StringVar(&dbPath, "db", "./forum.db", "Path to the SQLite database")

	root.AddCommand(dbCommand(), adminCommand())
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

// withDB opens the database without migrating it. Only "db migrate" and
// "admin bootstrap" call Migrate, so that "db status" and "db backup" never
// change the database they were asked to inspect or copy.
func withDB(fn func(*sqlite.Store) error) error {
	s, err := sqlite.Open(dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	return fn(s)
}

func migrate(s *sqlite.Store) error {
	if err := s.Migrate(); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	return nil
}

func dbCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "db", Short: "Database operations"}
	cmd.AddCommand(&cobra.Command{
		Use: "migrate", Short: "Apply pending database migrations",
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				if err := migrate(s); err != nil {
					return err
				}
				versions, err := s.MigrationVersions()
				if err != nil {
					return err
				}
				fmt.Printf("Database is up to date. Applied migrations: %v\n", versions)
				return nil
			})
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use: "status", Short: "Show database migration status",
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				versions, err := s.MigrationVersions()
				if err != nil {
					return err
				}
				fmt.Printf("Database: %s\nApplied migrations: %v\n", dbPath, versions)
				return nil
			})
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use: "backup <destination>", Short: "Create a consistent SQLite backup",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				if err := s.Backup(args[0]); err != nil {
					return err
				}
				fmt.Println("Backup written to", args[0])
				return nil
			})
		},
	})
	return cmd
}

func adminCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "admin", Short: "Administrator bootstrap operations"}
	var username, keyFile string
	bootstrap := &cobra.Command{
		Use: "bootstrap", Short: "Create the initial administrator account",
		RunE: func(cmd *cobra.Command, args []string) error {
			if username == "" || keyFile == "" {
				return fmt.Errorf("--username and --public-key-file are required")
			}
			data, err := os.ReadFile(keyFile)
			if err != nil {
				return err
			}
			key, _, _, _, err := ssh.ParseAuthorizedKey(data)
			if err != nil {
				return fmt.Errorf("parse public key: %w", err)
			}
			return withDB(func(s *sqlite.Store) error {
				if err := migrate(s); err != nil {
					return err
				}
				if err := service.NewForum(s).BootstrapAdmin(cmd.Context(), username, key.Marshal()); err != nil {
					return err
				}
				fmt.Printf("Created initial administrator account: %s\n", username)
				return nil
			})
		},
	}
	bootstrap.Flags().StringVar(&username, "username", "", "Administrator username")
	bootstrap.Flags().StringVar(&keyFile, "public-key-file", "", "Path to an authorized_keys-format public key")
	cmd.AddCommand(bootstrap)
	return cmd
}
