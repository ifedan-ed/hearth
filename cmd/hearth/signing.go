package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strconv"
)

const signingUsage = "usage: hearth signing unfinished\n" +
	"       hearth signing finish (--request ID | --all)"

// signingCommand is `hearth signing unfinished` (list the requests whose
// closing work is not all done: a record not sealed, copies not saved, a
// completion stopped part-way; it only reads) and `hearth signing finish`
// (do that work now for one request or all of them; internal/signing
// finish.go). The job signing.finish does the same by itself; the command
// is for what it gave up on and for requests from before it existed.
func signingCommand(args []string) error {
	if len(args) == 0 {
		return errors.New(signingUsage)
	}
	switch args[0] {
	case "unfinished":
		if len(args) > 1 {
			return errors.New(signingUsage)
		}
		return signingUnfinished()
	case "finish":
		return signingFinish(args[1:])
	}
	return errors.New(signingUsage)
}

func signingUnfinished() error {
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	list, err := a.Signing.Unfinished(ctx)
	if err != nil {
		return err
	}
	for _, u := range list {
		fmt.Printf("%d\t%s\tmissing %s\n", u.ID, u.Status, u.Missing)
	}
	fmt.Printf("%d unfinished\n", len(list))
	return nil
}

func signingFinish(args []string) error {
	fl := flag.NewFlagSet("signing finish", flag.ContinueOnError)
	request := fl.Int64("request", 0, "the request's number")
	all := fl.Bool("all", false, "every unfinished request")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if (*request == 0) == !*all {
		return errors.New(signingUsage)
	}
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	ids := []int64{*request}
	if *all {
		list, err := a.Signing.Unfinished(ctx)
		if err != nil {
			return err
		}
		ids = ids[:0]
		for _, u := range list {
			ids = append(ids, u.ID)
		}
	}
	failed := 0
	for _, id := range ids {
		// Each on its own: one failure does not stop the rest.
		if err := a.Signing.Finish(ctx, id); err != nil {
			failed++
			fmt.Printf("%d\tfailed: %v\n", id, err)
			continue
		}
		fmt.Printf("%d\tfinished\n", id)
	}
	if failed > 0 {
		return errors.New(strconv.Itoa(failed) + " not finished")
	}
	return nil
}
