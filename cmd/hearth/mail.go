package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/mailapp"
	"hearth/internal/users"
)

const mailUsage = "usage: hearth mail native set --username NAME --address SERVER [--login LOGIN] < password\n" +
	"       hearth mail native remove --username NAME\n" +
	"       hearth mail move --to NAME [--apply] ADDRESS...\n" +
	"       hearth mail sent-in-trash [--restore [--others]]"

// mailCommand is `hearth mail native`: an admin connects a person's own
// Hearth Mail address as their native mailbox (internal/mailapp
// native.go), or removes it, which the person cannot do in Mail; and
// `hearth mail move`: mailboxes of the mail server given to a person; and
// `hearth mail sent-in-trash`: sent messages found in Trash.
func mailCommand(args []string) error {
	if len(args) >= 1 && args[0] == "move" {
		return mailMove(args[1:], os.Stdout)
	}
	if len(args) >= 1 && args[0] == "sent-in-trash" {
		return mailSentInTrash(args[1:], os.Stdout)
	}
	if len(args) < 2 || args[0] != "native" {
		return errors.New(mailUsage)
	}
	switch args[1] {
	case "set":
		return mailNativeSet(args[2:])
	case "remove":
		return mailNativeRemove(args[2:])
	}
	return errors.New(mailUsage)
}

// mailPerson opens Hearth and finds the account with exactly this
// username, as the person the mail service acts for.
func mailPerson(ctx context.Context, username string) (*mailapp.Service, mailapp.User, func(), error) {
	a, err := openApp(ctx)
	if err != nil {
		if a != nil {
			a.Close()
		}
		return nil, mailapp.User{}, nil, err
	}
	u, err := a.Users.ByUsername(ctx, username)
	if errors.Is(err, fault.NotFound) {
		a.Close()
		return nil, mailapp.User{}, nil, fmt.Errorf("no account %q", username)
	}
	if err != nil {
		a.Close()
		return nil, mailapp.User{}, nil, err
	}
	return a.Mail, mailUser(u), a.Close, nil
}

// mailUser is the mail service's view of an account.
func mailUser(u users.User) mailapp.User {
	name := u.DisplayName
	if name == "" {
		name = u.Username
	}
	return mailapp.User{ID: u.ID, Username: u.Username, Email: u.Email, Name: name, Guest: u.Kind == users.KindGuest}
}

// mailNativeSet signs in to the mailbox and marks it native. The password
// comes from stdin only, never the command line or a log; running it again
// is harmless (the same login is renewed, not added twice).
func mailNativeSet(args []string) error {
	fl := flag.NewFlagSet("mail native set", flag.ContinueOnError)
	username := fl.String("username", "", "the Hearth account (required)")
	address := fl.String("address", "", "the mail server's address or the mailbox's address (required)")
	login := fl.String("login", "", "the mailbox's login (default: what the server suggests)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *username == "" || *address == "" || fl.NArg() > 0 {
		return errors.New(mailUsage)
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	password := strings.TrimRight(line, "\r\n")
	if password == "" {
		if err != nil {
			return errors.New("give the mailbox's password on stdin")
		}
		return errors.New("the password on stdin is empty")
	}
	ctx := context.Background()
	mail, u, done, err := mailPerson(ctx, *username)
	if err != nil {
		return err
	}
	defer done()
	m, err := mail.SetNative(ctx, u, *address, *login, password)
	if err != nil {
		return err
	}
	fmt.Printf("%s: native mailbox %s (mailbox id %d)\n", u.Username, m.Username, m.ID)
	return nil
}

// mailNativeRemove disconnects the person's native mailbox; its mail
// stays on the mail server.
func mailNativeRemove(args []string) error {
	fl := flag.NewFlagSet("mail native remove", flag.ContinueOnError)
	username := fl.String("username", "", "the Hearth account (required)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *username == "" || fl.NArg() > 0 {
		return errors.New(mailUsage)
	}
	ctx := context.Background()
	mail, u, done, err := mailPerson(ctx, *username)
	if err != nil {
		return err
	}
	defer done()
	m, err := mail.RemoveNative(ctx, u)
	if errors.Is(err, mailapp.ErrNoAccount) {
		return fmt.Errorf("%s has no native mailbox", u.Username)
	}
	if err != nil {
		return err
	}
	fmt.Printf("%s: native mailbox %s removed from Hearth (its mail stays on the server)\n", u.Username, m.Username)
	return nil
}

// mailMove is `hearth mail move --to NAME ADDRESS...`: each mailbox
// named becomes NAME's (internal/mailprov assign.go), whoever had it,
// with its mail, its imported password and no password asked. It is how
// mailboxes that were given a person of their own, when a person could
// hold one mailbox, are brought together under the human who uses them.
//
// Without --apply nothing changes: every mailbox is looked up and one
// line says what would happen to it (the dry run). With --apply each
// line is followed by what was done. A mailbox that cannot be moved is
// said so and the others still go; the command then ends with an error.
// Running it again is harmless: a mailbox already NAME's is only
// connected again if it is not.
//
// The person a mailbox was moved from keeps their other mailboxes and
// may be deleted afterwards (`hearth user delete`): the moved mailbox is
// no longer theirs, so nothing locks or deletes it.
func mailMove(args []string, out io.Writer) error {
	fl := flag.NewFlagSet("mail move", flag.ContinueOnError)
	to := fl.String("to", "", "the Hearth account the mailboxes go to (required)")
	apply := fl.Bool("apply", false, "move them (without it: say what would be done)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *to == "" || fl.NArg() == 0 {
		return errors.New(mailUsage)
	}
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	u, err := a.Users.ByUsername(ctx, *to)
	if errors.Is(err, fault.NotFound) {
		return fmt.Errorf("no account %q", *to)
	}
	if err != nil {
		return err
	}
	return a.MailProv.Move(ctx, audit.Actor{Name: "command line"}, u.ID, fl.Args(), *apply, out)
}

// mailSentInTrash is `hearth mail sent-in-trash`: for every connected
// mailbox, how many sent messages went to Trash or Junk with a
// conversation (internal/mailapp senttrash.go), as numbers and dates only.
// It changes nothing without --restore.
func mailSentInTrash(args []string, out io.Writer) error {
	fl := flag.NewFlagSet("mail sent-in-trash", flag.ContinueOnError)
	restore := fl.Bool("restore", false, "take sent messages that are in Sent too out of Trash and Junk")
	others := fl.Bool("others", false, "with --restore: also received messages and drafts that are in a folder of their own too")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() > 0 || (*others && !*restore) {
		return errors.New(mailUsage)
	}
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	unread := 0
	err = a.Mail.SentInTrashAll(ctx, *restore, *others, func(r mailapp.SentInTrash) {
		printSentInTrash(out, r)
		if r.Err != nil {
			unread++
		}
	})
	if err == nil && unread > 0 {
		err = fmt.Errorf("mailboxes not read to the end: %d", unread)
	}
	return err
}

// printSentInTrash writes one mailbox's numbers; kinds with none are left
// out.
func printSentInTrash(out io.Writer, r mailapp.SentInTrash) {
	fmt.Fprintln(out, r.Address)
	none := true
	line := func(what string, c mailapp.BinCount, more string) {
		if c.Count == 0 {
			return
		}
		none = false
		fmt.Fprintf(out, "  %s: %d, the oldest from %s%s", what, c.Count, c.Oldest.Format("2006-01-02"), more)
		if c.Restored > 0 {
			fmt.Fprintf(out, "; taken out: %d", c.Restored)
		}
		fmt.Fprintln(out)
	}
	for _, b := range []struct {
		name string
		bin  mailapp.Bin
	}{{"Trash", r.Trash}, {"Junk", r.Junk}} {
		line("Sent messages in Sent and "+b.name, b.bin.Sent, "")
		line("Sent messages in "+b.name+" with another copy in Sent", b.bin.SentCopies, "")
		line("Own messages in "+b.name+" only (deleted on purpose, or not: cannot be told)", b.bin.Alone,
			fmt.Sprintf(", with others of their conversation there: %d", b.bin.AloneInTalk))
		line("Received messages in "+b.name+" and another folder", b.bin.Others, "")
		line("Drafts in "+b.name+" and another folder", b.bin.Drafts, "")
	}
	if r.Elsewhere > 0 {
		none = false
		fmt.Fprintf(out, "  Sent messages in Sent and a folder that is not emptied: %d\n", r.Elsewhere)
	}
	if r.Groups > 0 {
		fmt.Fprintf(out, "  Group mailboxes of this sign-in, not looked into: %d\n", r.Groups)
	}
	switch {
	case r.Err != nil:
		fmt.Fprintf(out, "  Not read to the end: %v\n", r.Err)
	case none:
		fmt.Fprintln(out, "  Nothing found")
	}
}
