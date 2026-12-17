package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"thetherian/internal/auth"
	"thetherian/internal/db"
)

func main() {
	databasePath := flag.String("db", "", "path to the existing server database")
	origin := flag.String("origin", "", "canonical HTTPS browser origin")
	recoverAdmin := flag.Bool("recover", false, "remove the administrator and revoke all sessions before issuing a setup token")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: auth-bootstrap -db PATH -origin https://HOST [-recover]")
		flag.PrintDefaults()
		fmt.Fprintln(flag.CommandLine.Output(), "Recovery requires trusted local database access; anyone with database access can bypass authentication.")
		fmt.Fprintln(flag.CommandLine.Output(), "Recovery revokes sessions but cannot cancel requests already authorized. Set up a new administrator immediately over HTTPS.")
		fmt.Fprintln(flag.CommandLine.Output(), "The 15-minute, single-use token is a secret printed to stdout; protect the console and do not log or share it.")
	}
	flag.Parse()
	if *databasePath == "" || *origin == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if info, err := os.Stat(*databasePath); err != nil || !info.Mode().IsRegular() {
		fmt.Fprintln(os.Stderr, "database must be an existing regular file")
		os.Exit(1)
	}
	database, err := db.Open(*databasePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot open database:", err)
		os.Exit(1)
	}
	defer database.Close()
	manager, err := auth.New(database, *origin)
	if err == nil {
		var token string
		if *recoverAdmin {
			token, err = manager.RecoverAdministrator(context.Background())
		} else {
			token, err = manager.IssueBootstrapToken(context.Background())
		}
		if err == nil {
			if *recoverAdmin {
				fmt.Fprintln(os.Stderr, "Administrator removed and sessions revoked. Set up a new administrator immediately over HTTPS.")
				fmt.Fprintln(os.Stderr, "The following 15-minute, single-use token is secret; protect the console and do not log or share it. Database access bypasses authentication; already authorized requests may still complete.")
			}
			fmt.Println(token)
			return
		}
	}
	fmt.Fprintln(os.Stderr, "cannot issue setup token:", err)
	os.Exit(1)
}
