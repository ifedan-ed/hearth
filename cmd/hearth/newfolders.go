package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/starterfolders"
)

const newFoldersUsage = "usage: hearth new-account-folders set NAME...\n       hearth new-account-folders set --none\n       hearth new-account-folders show"

// newFoldersCommand sets the folders made for every new account
// (internal/starterfolders) from the command line: a new deploy, or a
// test server whose accounts must start with empty files
// (scripts/e2e-server.sh). Admins change the list later in
// Administration, Files. The names are checked as the admin screen
// checks them.
func newFoldersCommand(args []string) error {
	set := len(args) >= 2 && args[0] == "set"
	if !set && !(len(args) == 1 && args[0] == "show") {
		return errors.New(newFoldersUsage)
	}
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	var v starterfolders.NewAccountFolders
	if set {
		names := args[1:]
		if len(names) == 1 && names[0] == "--none" {
			names = nil
		}
		v, err = a.StarterFolders.SetSettings(ctx, audit.Actor{Name: "command line"}, starterfolders.NewAccountFolders{Names: names})
	} else {
		v, err = a.StarterFolders.Settings(ctx)
	}
	if err != nil {
		return err
	}
	list := strings.Join(v.Names, ", ")
	if list == "" {
		list = "(none)"
	}
	fmt.Println("folders for new accounts:", list)
	return nil
}
