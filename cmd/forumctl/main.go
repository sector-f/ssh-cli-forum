// Command forumctl works on the forum's database directly, without the server.
// It applies migrations, shows which migrations have run, takes backups, creates
// the first administrator, and replaces a member's lost SSH key. Administrators
// do everything else over SSH.
package main

import (
	"fmt"
	"os"

	"github.com/charmbracelet/ssh"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/storage/sqlite"
	"github.com/spf13/cobra"
)

var dbPath string

func main() {
	root := &cobra.Command{
		Use:          "forumctl",
		Short:        "Manage the SSH community forum database",
		SilenceUsage: true,
	}
	root.PersistentFlags().StringVar(&dbPath, "db", "./forum.db", "Path to the SQLite database")

	root.AddCommand(dbCommand(), adminCommand(), userCommand())
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

// withDB opens the database without migrating it. Only the commands that change
// data ("db migrate", "admin bootstrap" and "user set-key") call Migrate, so that
// "db status" and "db backup" never change the database they were asked to
// inspect or copy.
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
			key, err := readPublicKey(keyFile)
			if err != nil {
				return err
			}
			return withDB(func(s *sqlite.Store) error {
				if err := migrate(s); err != nil {
					return err
				}
				if err := service.NewForum(s).BootstrapAdmin(cmd.Context(), username, key); err != nil {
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

// readPublicKey reads an OpenSSH public key from a file.
func readPublicKey(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey(data)
	if err != nil {
		return nil, fmt.Errorf("parse public key: %w", err)
	}
	return key.Marshal(), nil
}

func userCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "user", Short: "Member account operations"}
	var username, keyFile string
	setKey := &cobra.Command{
		Use: "set-key", Short: "Replace a member's SSH public key",
		RunE: func(cmd *cobra.Command, args []string) error {
			if username == "" || keyFile == "" {
				return fmt.Errorf("--username and --public-key-file are required")
			}
			key, err := readPublicKey(keyFile)
			if err != nil {
				return err
			}
			return withDB(func(s *sqlite.Store) error {
				if err := migrate(s); err != nil {
					return err
				}
				if err := service.NewForum(s).SetUserKey(cmd.Context(), username, key); err != nil {
					return err
				}
				fmt.Printf("Replaced the key for %s.\n", username)
				return nil
			})
		},
	}
	setKey.Flags().StringVar(&username, "username", "", "Member's username")
	setKey.Flags().StringVar(&keyFile, "public-key-file", "", "Path to an authorized_keys-format public key")
	cmd.AddCommand(setKey)
	return cmd
}
