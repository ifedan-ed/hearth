package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
)

const digestUsage = "usage: hearth digest preview --to ADDRESS\n       hearth digest show"

// digestCommand sends a preview of the weekly summary for admins to one
// address now, through Hearth's own mail settings, or shows its settings.
// Admins do the same in Administration, Weekly summary.
func digestCommand(args []string) error {
	if len(args) == 0 || (args[0] != "preview" && args[0] != "show") {
		return errors.New(digestUsage)
	}
	to := ""
	if args[0] == "preview" {
		fl := flag.NewFlagSet("digest preview", flag.ContinueOnError)
		addr := fl.String("to", "", "the address to send the preview to (required)")
		if err := fl.Parse(args[1:]); err != nil {
			return err
		}
		if *addr == "" || fl.NArg() > 0 {
			return errors.New(digestUsage)
		}
		to = *addr
	}
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	if to != "" {
		if err := a.Digest.Preview(ctx, to); err != nil {
			return err
		}
		fmt.Println("preview sent to", to)
		return nil
	}
	v, err := a.Digest.Admin(ctx)
	if err != nil {
		return err
	}
	s := v.Settings
	fmt.Printf("on %v, weekday %d (0 Sunday), %02d:00 %s, to %s %v, next %v, mail set up %v\n",
		s.Enabled, s.Weekday, s.Hour, s.TimeZone, s.SendTo, v.Recipients, v.NextRun, v.MailEnabled)
	return nil
}
