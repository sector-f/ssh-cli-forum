package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/ssh"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/storage/sqlite"
	"github.com/sector-f/ssh-cli-forum/internal/token"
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

	code := execute(os.Args[1:], os.Stdout, os.Stderr)
	logger.Sync()
	os.Exit(code)
}

// execute runs forumctl with args and returns the process exit code. A failing
// command's error is printed exactly once, here: the root command is silenced so
// that cobra does not print it as well.
func execute(args []string, stdout, stderr io.Writer) int {
	root := newRootCommand()
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	return 0
}

func newRootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:           "forumctl",
		Short:         "Manage the SSH community forum database",
		SilenceUsage:  true,
		SilenceErrors: true, // execute prints the error, once
	}
	root.PersistentFlags().StringVar(&dbPath, "db", "./forum.db", "Path to the SQLite database")

	root.AddCommand(dbCommand(), adminCommand(), boardCommand(), inviteCommand(), userCommand(), worldCommand())
	return root
}

func open() (*sqlite.Store, error) { return sqlite.Open(dbPath) }

func withDB(fn func(*sqlite.Store) error) error {
	return withDBMode(true, fn)
}

func withDBNoMigrate(fn func(*sqlite.Store) error) error {
	return withDBMode(false, fn)
}

func withDBMode(migrate bool, fn func(*sqlite.Store) error) error {
	s, err := open()
	if err != nil {
		return err
	}
	defer s.Close()
	if migrate {
		if err := s.Migrate(); err != nil {
			return fmt.Errorf("migrate database: %w", err)
		}
	}
	return fn(s)
}

func dbCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "db", Short: "Database operations"}
	cmd.AddCommand(&cobra.Command{
		Use: "migrate", Short: "Apply pending database migrations",
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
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
			return withDBNoMigrate(func(s *sqlite.Store) error {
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
				if err := service.NewAccountService(s).BootstrapAdmin(cmd.Context(), username, key.Marshal()); err != nil {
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

func boardCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "board", Short: "Manage forum boards"}
	create := &cobra.Command{
		Use: "create <slug> <name> [description]", Short: "Create a board",
		Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			description := ""
			if len(args) == 3 {
				description = args[2]
			}
			sortOrder, _ := cmd.Flags().GetInt("sort-order")
			return withDB(func(s *sqlite.Store) error {
				if err := service.NewBoardManager(s).CreateBoardWithDetails(cmd.Context(), args[0], args[1], description, sortOrder, 0); err != nil {
					return err
				}
				fmt.Printf("Created board: %s (%s)\n", args[1], args[0])
				return nil
			})
		},
	}
	create.Flags().Int("sort-order", 0, "Board display order")
	list := &cobra.Command{
		Use: "list", Short: "List boards",
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				boards, err := s.ListBoards(cmd.Context())
				if err != nil {
					return err
				}
				fmt.Printf("%-20s %-30s %-12s %s\n", "SLUG", "NAME", "STATUS", "DESCRIPTION")
				for _, b := range boards {
					fmt.Printf("%-20s %-30s %-12s %s\n", b.Slug, b.Name, b.Status, b.Description)
				}
				return nil
			})
		},
	}
	cmd.AddCommand(create, list, boardStatusCommand("archive", service.BoardArchived))
	return cmd
}

func boardStatusCommand(name, status string) *cobra.Command {
	return &cobra.Command{
		Use: name + " <slug>", Short: strings.Title(name) + " a board",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				if err := service.NewBoardManager(s).SetBoardStatus(cmd.Context(), args[0], status); err != nil {
					return err
				}
				fmt.Printf("Board %s status set to %s.\n", args[0], status)
				return nil
			})
		},
	}
}

func inviteCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "invite", Short: "Manage invitation codes"}
	var duration time.Duration
	create := &cobra.Command{
		Use: "create", Short: "Generate a new invitation code",
		RunE: func(cmd *cobra.Command, args []string) error {
			if duration <= 0 {
				return fmt.Errorf("--expires-in must be positive")
			}
			code, err := token.New(12)
			if err != nil {
				return err
			}
			expires := time.Now().Add(duration)
			return withDB(func(s *sqlite.Store) error {
				if err := service.NewAccountService(s).CreateInvite(cmd.Context(), code, expires); err != nil {
					return err
				}
				fmt.Printf("Invitation created\nCode:    %s\nExpires: %s\n", code, expires.UTC().Format(time.RFC3339))
				return nil
			})
		},
	}
	create.Flags().DurationVar(&duration, "expires-in", 7*24*time.Hour, "Invitation lifetime (e.g. 168h)")
	list := &cobra.Command{
		Use: "list", Short: "List invitations",
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				invites, err := s.ListInvites(cmd.Context())
				if err != nil {
					return err
				}
				for _, i := range invites {
					fmt.Printf("%s | %s | expires %s\n", i.Code, i.StatusAt(time.Now()), i.ExpiresAt.UTC().Format(time.RFC3339))
				}
				return nil
			})
		},
	}
	revoke := &cobra.Command{
		Use: "revoke <code>", Short: "Revoke an invitation code",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				if err := s.RevokeInvite(cmd.Context(), args[0]); err != nil {
					return err
				}
				fmt.Println("Invitation revoked.")
				return nil
			})
		},
	}
	cmd.AddCommand(create, list, revoke)
	return cmd
}

func userCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "user", Short: "Manage users"}
	cmd.AddCommand(&cobra.Command{
		Use: "list", Short: "List registered users",
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				users, err := s.ListUsers(cmd.Context())
				if err != nil {
					return err
				}
				fmt.Printf("%-22s %-12s %-12s %s\n", "USERNAME", "ROLE", "STATUS", "JOINED")
				for _, u := range users {
					fmt.Printf("%-22s %-12s %-12s %s\n", u.Username, u.Role, u.Status, u.CreatedAt.Format("2006-01-02"))
				}
				return nil
			})
		},
	})
	cmd.AddCommand(userStatusCommand("suspend", service.StatusSuspended), userStatusCommand("activate", service.StatusActive))
	return cmd
}

func userStatusCommand(name, status string) *cobra.Command {
	return &cobra.Command{
		Use: name + " <username>", Short: strings.Title(name) + " a user account",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				if err := service.NewAccountService(s).SetUserStatus(cmd.Context(), args[0], status); err != nil {
					return err
				}
				fmt.Printf("Updated %s status to %s.\n", args[0], status)
				return nil
			})
		},
	}
}

func worldCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "world", Short: "Manage the shared world"}
	scripts := &cobra.Command{
		Use: "scripts", Short: "Control world scripting",
		Long: "Changes are made in the database; a running server picks them up within a second, so nothing needs restarting.",
	}
	scripts.AddCommand(
		&cobra.Command{
			Use: "status", Short: "Show whether scripting is switched on",
			Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				return withDB(func(s *sqlite.Store) error {
					status, err := service.NewScriptAdmin(s).Status(cmd.Context())
					if err != nil {
						return err
					}
					fmt.Fprintln(cmd.OutOrStdout(), status.String())
					return nil
				})
			},
		},
		scriptingSwitchCommand("on", true),
		scriptingSwitchCommand("off", false),
		scriptsListCommand(), scriptsDisableCommand(), scriptsBanCommand(), scriptsUnbanCommand(), scriptsBansCommand(),
	)
	cmd.AddCommand(scripts)
	return cmd
}

func scriptingSwitchCommand(name string, enabled bool) *cobra.Command {
	return &cobra.Command{
		Use: name, Short: "Switch scripting " + name + " for the whole server",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				admin := service.NewScriptAdmin(s)
				if err := admin.SetEnabled(cmd.Context(), enabled); err != nil {
					return err
				}
				status, err := admin.Status(cmd.Context())
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), status.String())
				return nil
			})
		},
	}
}

func scriptsListCommand() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List every scripted room and item",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				objects, err := service.NewScriptAdmin(s).List(cmd.Context())
				if err != nil {
					return err
				}
				if len(objects) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "No room or item has a script.")
					return nil
				}
				for _, line := range service.FormatScriptList(objects) {
					fmt.Fprintln(cmd.OutOrStdout(), line)
				}
				return nil
			})
		},
	}
}

func scriptsDisableCommand() *cobra.Command {
	return &cobra.Command{
		Use: "disable <target> [reason...]", Short: "Switch off one script and tell its author",
		Long: "The target is a room (room-slug) or an item (room-slug/item-slug). The reason is stored with the script and shown to its author.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				changed, _, err := service.NewScriptAdmin(s).Disable(cmd.Context(), args[0], strings.Join(args[1:], " "))
				if err != nil {
					if changed {
						fmt.Fprintf(cmd.ErrOrStderr(), "The script on %s was switched off, but something else failed.\n", args[0])
					}
					return err
				}
				if !changed {
					fmt.Fprintln(cmd.OutOrStdout(), "That script was already switched off.")
					return nil
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Switched off the script on %s. Its author will see a notice.\n", args[0])
				return nil
			})
		},
	}
}

func scriptsBanCommand() *cobra.Command {
	var by string
	cmd := &cobra.Command{
		Use: "ban <username> [reason...]", Short: "Suspend a member's scripting and switch off their scripts",
		Long: "The member can no longer enable scripts, and every script they last edited is switched off. " +
			"The ban is recorded as made by --by (default: the oldest active administrator account).",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				admin, err := banningAdministrator(cmd.Context(), s, by)
				if err != nil {
					return err
				}
				disabled, _, err := service.NewScriptAdmin(s).Ban(cmd.Context(), admin, args[0], strings.Join(args[1:], " "))
				if err != nil {
					// Part of the job may be done: say what, then fail. Running the
					// same command again finishes the rest.
					if len(disabled) > 0 {
						fmt.Fprintf(cmd.ErrOrStderr(), "%d script(s) were switched off before the failure:\n", len(disabled))
						for _, path := range disabled {
							fmt.Fprintln(cmd.ErrOrStderr(), "  "+path)
						}
					}
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s can no longer enable scripts. %d script(s) switched off.\n", args[0], len(disabled))
				for _, path := range disabled {
					fmt.Fprintln(cmd.OutOrStdout(), "  "+path)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&by, "by", "", "Administrator to record the ban as made by")
	return cmd
}

// banningAdministrator finds the account a ban is recorded against: the named
// administrator, or the oldest active one.
func banningAdministrator(ctx context.Context, s *sqlite.Store, name string) (int, error) {
	if name != "" {
		user, err := s.GetUserByUsername(ctx, name)
		if err != nil {
			return 0, err
		}
		if !user.HasCapability(service.CapabilityAdmin) {
			return 0, fmt.Errorf("%s is not an administrator", name)
		}
		return user.ID, nil
	}
	users, err := s.ListUsers(ctx)
	if err != nil {
		return 0, err
	}
	var best *service.User
	for i := range users {
		u := &users[i]
		if u.HasCapability(service.CapabilityAdmin) && u.Status == service.StatusActive &&
			(best == nil || u.CreatedAt.Before(best.CreatedAt) || (u.CreatedAt.Equal(best.CreatedAt) && u.ID < best.ID)) {
			best = u
		}
	}
	if best == nil {
		return 0, service.ErrScriptNoAdmin
	}
	return best.ID, nil
}

func scriptsUnbanCommand() *cobra.Command {
	return &cobra.Command{
		Use: "unban <username>", Short: "Lift a scripting suspension (their scripts stay off until they enable them)",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				was, err := service.NewScriptAdmin(s).Unban(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				if !was {
					fmt.Fprintf(cmd.OutOrStdout(), "%s's scripting was not suspended.\n", args[0])
					return nil
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s may script again. Scripts that were switched off stay off until they enable them.\n", args[0])
				return nil
			})
		},
	}
}

func scriptsBansCommand() *cobra.Command {
	return &cobra.Command{
		Use: "bans", Short: "List the members whose scripting is suspended",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withDB(func(s *sqlite.Store) error {
				bans, err := service.NewScriptAdmin(s).Bans(cmd.Context())
				if err != nil {
					return err
				}
				if len(bans) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "Nobody's scripting is suspended.")
					return nil
				}
				for _, line := range service.FormatScriptBans(bans) {
					fmt.Fprintln(cmd.OutOrStdout(), line)
				}
				return nil
			})
		},
	}
}
