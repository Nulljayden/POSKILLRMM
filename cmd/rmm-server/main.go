// Command poskill-server is the PoskillRMM server (API, web UI and agent hub).
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/nulljayden/poskillrmm/internal/server"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Println(server.Version)
		return
	}
	// poskill-server reset-password [username] [new-password]
	if len(os.Args) > 1 && os.Args[1] == "reset-password" {
		user, pass := "admin", ""
		if len(os.Args) > 2 {
			user = os.Args[2]
		}
		if len(os.Args) > 3 {
			pass = os.Args[3]
		}
		p, err := server.ResetPassword(server.LoadConfig(), user, pass)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Password for %q reset (2FA cleared, sessions signed out).\nNew password: %s\n", user, p)
		return
	}
	log.SetFlags(log.LstdFlags)
	if err := server.Run(server.LoadConfig()); err != nil {
		log.Fatal(err)
	}
}
