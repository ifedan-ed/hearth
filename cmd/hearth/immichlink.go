package main

import (
	"context"
	"errors"
	"fmt"
)

const immichLinkUsage = "usage: hearth immich default URL\n       hearth immich default --clear\n       hearth immich show"

// immichLinkCommand sets the Immich address offered to everyone who
// connects their own Immich in Settings (internal/immichlive), from the
// command line (a new deploy, a test server); admins change it later in
// Administration, Immich. It is the one address that may be on a private
// network (the deployment's own Immich).
func immichLinkCommand(args []string) error {
	set := len(args) == 2 && args[0] == "default"
	if !set && !(len(args) == 1 && args[0] == "show") {
		return errors.New(immichLinkUsage)
	}
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	var u string
	if set {
		v := args[1]
		if v == "--clear" {
			v = ""
		}
		u, err = a.Immich.SetDefaultURL(ctx, v)
	} else {
		u, err = a.Immich.DefaultURL(ctx)
	}
	if err != nil {
		return err
	}
	if u == "" {
		u = "(none)"
	}
	fmt.Println("immich default address:", u)
	return nil
}
