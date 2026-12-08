package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"hearth/internal/app"
	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/talk"
)

const talkUsage = "usage: hearth talk rooms [--name WORDS]\n" +
	"       hearth talk room create --owner NAME --name CHAT [--member NAME ...] [--encrypted]\n" +
	"       hearth talk room owner --room ID --to NAME"

// talkCommand is `hearth talk`: what Administration > Talk > Chats does,
// from the command line (internal/talk admin.go). `rooms` lists group
// chats with their ids and owners; `room create` makes a group chat owned
// by someone with the members named (a service's alerts room, say), and
// `room owner` gives a chat's ownership to one of its members. Both
// changes are written in the audit log as the command line's.
func talkCommand(args []string) error {
	switch {
	case len(args) >= 1 && args[0] == "rooms":
		return talkRooms(args[1:], os.Stdout)
	case len(args) >= 2 && args[0] == "room" && args[1] == "create":
		return talkRoomCreate(args[2:], os.Stdout)
	case len(args) >= 2 && args[0] == "room" && args[1] == "owner":
		return talkRoomOwner(args[2:], os.Stdout)
	}
	return errors.New(talkUsage)
}

// names is a flag given once per value (--member a --member b).
type names []string

func (n *names) String() string { return strings.Join(*n, ",") }
func (n *names) Set(v string) error {
	*n = append(*n, v)
	return nil
}

// commandLine is who the audit log names for these commands.
var commandLine = audit.Actor{Name: "command line"}

// openTalk opens Hearth for a talk command; Talk must be on.
func openTalk(ctx context.Context) (*app.App, error) {
	a, err := openApp(ctx)
	if err != nil {
		if a != nil {
			a.Close()
		}
		return nil, err
	}
	if a.Talk == nil {
		a.Close()
		return nil, errors.New("talk is off on this server (TALK)")
	}
	return a, nil
}

// accountID is the id of the account with exactly this username.
func accountID(ctx context.Context, a *app.App, username string) (int64, error) {
	u, err := a.Users.ByUsername(ctx, username)
	if errors.Is(err, fault.NotFound) {
		return 0, fmt.Errorf("no account %q", username)
	}
	return u.ID, err
}

// talkRooms prints group chats: id, kind, members, owner and name, one a
// line, the most recently used first without --name.
func talkRooms(args []string, out io.Writer) error {
	fl := flag.NewFlagSet("talk rooms", flag.ContinueOnError)
	name := fl.String("name", "", "words of the chat's name")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() > 0 {
		return errors.New(talkUsage)
	}
	ctx := context.Background()
	a, err := openTalk(ctx)
	if err != nil {
		return err
	}
	defer a.Close()
	rooms, err := a.Talk.AdminRooms(ctx, *name)
	if err != nil {
		return err
	}
	for _, r := range rooms {
		kind, owner := "encrypted", "(no owner)"
		if r.Standard {
			kind = "standard"
		}
		if r.Owner != nil {
			owner = r.Owner.Username
		}
		fmt.Fprintf(out, "%d\t%s\t%d members\towner %s\t%s\n", r.ID, kind, r.Members, owner, r.Name)
	}
	return nil
}

// talkRoomCreate makes a group chat owned by --owner with the --member
// accounts in it, Standard unless --encrypted, and prints its id.
func talkRoomCreate(args []string, out io.Writer) error {
	fl := flag.NewFlagSet("talk room create", flag.ContinueOnError)
	owner := fl.String("owner", "", "the account that owns the chat (required)")
	name := fl.String("name", "", "the chat's name (required)")
	var members names
	fl.Var(&members, "member", "an account in the chat besides the owner (again for each)")
	encrypted := fl.Bool("encrypted", false, "an Encrypted chat (default: Standard, which bots can post in)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *owner == "" || strings.TrimSpace(*name) == "" || fl.NArg() > 0 {
		return errors.New(talkUsage)
	}
	ctx := context.Background()
	a, err := openTalk(ctx)
	if err != nil {
		return err
	}
	defer a.Close()
	ownerID, err := accountID(ctx, a, *owner)
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(members))
	for _, m := range members {
		id, err := accountID(ctx, a, m)
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	standard := !*encrypted
	id, err := a.Talk.MakeRoomFor(ctx, commandLine, talk.RoomMade{Owner: ownerID, Name: *name, Members: ids, Standard: &standard})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "chat %d %q made, owned by %s\n", id, strings.TrimSpace(*name), *owner)
	return nil
}

// talkRoomOwner gives the chat --room to the member --to.
func talkRoomOwner(args []string, out io.Writer) error {
	fl := flag.NewFlagSet("talk room owner", flag.ContinueOnError)
	room := fl.String("room", "", "the chat's id, as `hearth talk rooms` lists it (required)")
	to := fl.String("to", "", "the member who owns it from now on (required)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	id, err := strconv.ParseInt(*room, 10, 64)
	if err != nil || *to == "" || fl.NArg() > 0 {
		return errors.New(talkUsage)
	}
	ctx := context.Background()
	a, err := openTalk(ctx)
	if err != nil {
		return err
	}
	defer a.Close()
	uid, err := accountID(ctx, a, *to)
	if err != nil {
		return err
	}
	if err := a.Talk.SetOwner(ctx, commandLine, id, uid); err != nil {
		return err
	}
	fmt.Fprintf(out, "chat %d is owned by %s\n", id, *to)
	return nil
}
