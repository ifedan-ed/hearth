package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"hearth/internal/office"
)

const officeUsage = "usage: hearth office set --hearth-office-url URL --hearth-office-internal-url URL --wopi-url URL [--wopi-allow CIDR,CIDR]\n" +
	"       hearth office show"

// officeCommand sets Hearth Office's addresses from the command line and
// switches Office on (a new deploy; the admins change them later in
// Administration, Office, where the rest of the Office settings are, and
// the switch to turn Office off), or shows them.
func officeCommand(args []string) error {
	if len(args) == 0 {
		return errors.New(officeUsage)
	}
	ctx := context.Background()
	switch args[0] {
	case "show":
		a, err := openApp(ctx)
		if a != nil {
			defer a.Close()
		}
		if err != nil {
			return err
		}
		v, err := a.Office.Admin(ctx)
		if err != nil {
			return err
		}
		s := v.Settings
		fmt.Printf("enabled %v\nhearth office %s (internal %s)\nwopi url %s\nwopi allow %s\nstatus %s (signed %v)\n",
			s.Enabled, s.HearthOffice.URL, s.HearthOffice.InternalURL, s.WOPIURL,
			strings.Join(s.WOPIAllow, ","), v.Status.Message, v.Status.Signed)
		return nil
	case "set":
	default:
		return errors.New(officeUsage)
	}
	fl := flag.NewFlagSet("office set", flag.ContinueOnError)
	hoURL := fl.String("hearth-office-url", "", "Hearth Office's address for browsers (required)")
	hoIn := fl.String("hearth-office-internal-url", "", "Hearth Office's address for Hearth's server (required)")
	wopi := fl.String("wopi-url", "", "Hearth's address for the engine's server (required)")
	allow := fl.String("wopi-allow", "", "networks the engine's requests come from, comma-separated")
	if err := fl.Parse(args[1:]); err != nil {
		return err
	}
	if *hoURL == "" || *hoIn == "" || *wopi == "" || fl.NArg() > 0 {
		return errors.New(officeUsage)
	}
	var nets []string
	for _, n := range strings.Split(*allow, ",") {
		if n = strings.TrimSpace(n); n != "" {
			nets = append(nets, n)
		}
	}
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	v, err := a.Office.Configure(ctx, true, office.EngineAddrs{URL: *hoURL, InternalURL: *hoIn}, *wopi, nets)
	if err != nil {
		return err
	}
	fmt.Printf("office: %s\n", v.Status.Message)
	return nil
}
