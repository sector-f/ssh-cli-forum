package main

import (
	"log"

	"github.com/sector-f/ssh-cli-forum/internal/app"
	"github.com/spf13/pflag"
)

func main() {
	listenAddress := pflag.String("listen", "127.0.0.1:2222", "SSH listen address")
	databasePath := pflag.String("db", "./forum.db", "Path to the SQLite database")
	hostKeyPath := pflag.String("host-key-path", "id_ed25519", "Path to the SSH host private key")
	pflag.Parse()

	if err := app.Run(app.Config{
		ListenAddress: *listenAddress,
		DatabasePath:  *databasePath,
		HostKeyPath:   *hostKeyPath,
	}); err != nil {
		log.Fatal(err)
	}
}
