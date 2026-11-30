package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"hearth/internal/files"
	"hearth/internal/users"
)

const syncUsage = "usage: hearth sync new-epoch\n" +
	"       hearth sync status\n" +
	"       hearth sync changes --user NAME --mount ID [--cursor C] [--limit N]"

// syncCommand is the sync feed's upkeep and checks (internal/changes):
//
//	new-epoch  every storage gets a new epoch, so every sync client lists
//	           its folders again and concludes nothing from what it misses:
//	           the restore playbook runs it after a database restore, and
//	           an operator after restoring by hand (docs/sync-api.md 6.8)
//	status     the feed's heads, its markers, and how many files still
//	           have no content hash (to be 0 before real files sync)
//	changes    one mount's feed as a person sees it, from a cursor or from
//	           a fresh listing's cursor when none is given: the check a
//	           deploy runs with a temporary account, printing JSON
func syncCommand(args []string) error {
	if len(args) == 0 {
		return errors.New(syncUsage)
	}
	ctx := context.Background()
	switch args[0] {
	case "new-epoch":
		a, err := openApp(ctx)
		if a != nil {
			defer a.Close()
		}
		if err != nil {
			return err
		}
		if err := a.Feed.NewEpoch(ctx); err != nil {
			return err
		}
		fmt.Println("every storage has a new sync epoch; sync clients will list their folders again")
		return nil
	case "status":
		a, err := openApp(ctx)
		if a != nil {
			defer a.Close()
		}
		if err != nil {
			return err
		}
		st, err := a.Feed.Status(ctx)
		if err != nil {
			return err
		}
		return printJSON(st)
	case "changes":
		return syncChanges(ctx, args[1:])
	}
	return errors.New(syncUsage)
}

func syncChanges(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("sync changes", flag.ContinueOnError)
	username := fl.String("user", "", "whose view (required)")
	mount := fl.String("mount", "", "the mount's id, as `hearth sync changes` lists them (required)")
	cursor := fl.String("cursor", "", "where to read on from (empty: the start of a fresh listing)")
	limit := fl.Int("limit", 0, "most changes in the page (0: the most allowed)")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *username == "" || *mount == "" {
		return errors.New(syncUsage)
	}
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	who, err := a.Users.ByUsername(ctx, *username)
	if err != nil {
		return err
	}
	u := files.User{ID: who.ID, Username: who.Username, Guest: who.Kind == users.KindGuest}
	out := map[string]any{}
	if *cursor == "" {
		ms, err := a.Feed.Mounts(ctx, u)
		if err != nil {
			return err
		}
		tree, err := a.Feed.Tree(ctx, u, *mount, "", "", *limit)
		if err != nil {
			return err
		}
		out["mounts"], out["tree"] = ms, tree
		*cursor = tree.Cursor
	}
	page, err := a.Feed.Changes(ctx, u, *mount, *cursor, *limit)
	if err != nil {
		return err
	}
	out["changes"] = page
	return printJSON(out)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
