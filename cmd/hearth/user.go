package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"hearth/internal/app"
	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/fault"
	"hearth/internal/scratch"
	"hearth/internal/users"
)

const userUsage = "usage: hearth user create --username NAME [--email E] [--display-name N] [--admin] [--guest] < password\n" +
	"       hearth user delete --username NAME [--now]"

// userCommand is `hearth user create` (the way to make the first admin)
// and `hearth user delete` (an account and everything it holds, as the
// admins' Delete does).
func userCommand(args []string) error {
	if len(args) == 0 {
		return errors.New(userUsage)
	}
	switch args[0] {
	case "create":
		return userCreate(args[1:])
	case "delete":
		return userDelete(args[1:])
	}
	return errors.New(userUsage)
}

// openApp loads the settings and opens Hearth's services, as serve does.
func openApp(ctx context.Context) (*app.App, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	// A command run beside the server (docker compose exec) spools to
	// SCRATCH_DIR too, but never sweeps it: the server's files are there.
	if err := scratch.Use(cfg.ScratchDir); err != nil {
		return nil, err
	}
	return app.Open(ctx, cfg)
}

// userCreate makes an account. The password comes from stdin, never from
// the command line, where every process listing would show it.
func userCreate(args []string) error {
	fl := flag.NewFlagSet("user create", flag.ContinueOnError)
	username := fl.String("username", "", "username (required)")
	email := fl.String("email", "", "email")
	display := fl.String("display-name", "", "display name")
	admin := fl.Bool("admin", false, "make an admin")
	guest := fl.Bool("guest", false, "make a guest account")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *username == "" {
		return errors.New("--username is required")
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return errors.New("give the password on stdin")
	}
	kind := users.KindUser
	if *guest {
		kind = users.KindGuest
	}
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	u, err := a.Users.Create(ctx, audit.Actor{Name: "command line"}, users.NewUser{
		Username: *username, Email: *email, DisplayName: *display, Password: strings.TrimRight(line, "\r\n"),
		Kind: kind, IsAdmin: *admin,
	})
	if err != nil {
		return err
	}
	fmt.Printf("created %s (id %d, admin %v)\n", u.Username, u.ID, u.IsAdmin)
	return nil
}

// userDelete deletes the account with exactly this username (an email is
// not taken, so a typo cannot hit someone else) with its files, previews,
// shares and sessions, through the same users.Delete as the admin API.
// The last active admin is refused there.
func userDelete(args []string) error {
	fl := flag.NewFlagSet("user delete", flag.ContinueOnError)
	username := fl.String("username", "", "username (required)")
	now := fl.Bool("now", false, "delete at once, even within a retention policy's kept days (a temporary account)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *username == "" || fl.NArg() > 0 {
		return errors.New(userUsage)
	}
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	u, err := a.Users.ByUsername(ctx, *username)
	if errors.Is(err, fault.NotFound) {
		return fmt.Errorf("no account %q", *username)
	}
	if err != nil {
		return err
	}
	who := audit.Actor{Name: "command line"}
	if *now {
		if err := a.Users.DeleteNow(ctx, who, u.ID); err != nil {
			return err
		}
	} else {
		d, err := a.Users.Delete(ctx, who, u.ID)
		if err != nil {
			return err
		}
		if d.KeptUntil != nil {
			fmt.Printf("%s (id %d) is disabled and kept until %s for the retention policy, then deleted; --now deletes it at once\n",
				u.Username, u.ID, d.KeptUntil.Format(time.DateOnly))
			return nil
		}
	}
	fmt.Printf("deleted %s (id %d) and everything it held\n", u.Username, u.ID)
	return nil
}
