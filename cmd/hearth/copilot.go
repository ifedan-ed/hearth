package main

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"hearth/internal/copilot"
)

const copilotUsage = "usage: hearth copilot set --model NAME [--off] [--office]\n       hearth copilot show"

// copilotCommand sets the Copilot's switch, the Office assistant's and
// the shared model from the command line (a new deploy, a test server),
// or shows them. Admins change them later in Administration, Copilot.
func copilotCommand(args []string) error {
	if len(args) == 0 || (args[0] != "set" && args[0] != "show") {
		return errors.New(copilotUsage)
	}
	ctx := context.Background()
	var in copilot.CopilotAdmin
	if args[0] == "set" {
		fl := flag.NewFlagSet("copilot set", flag.ContinueOnError)
		model := fl.String("model", "", "the default chat model, as LiteLLM names it (required)")
		off := fl.Bool("off", false, "switch the Copilot off")
		office := fl.Bool("office", false, "switch the Office editor's assistant on")
		if err := fl.Parse(args[1:]); err != nil {
			return err
		}
		if *model == "" || fl.NArg() > 0 {
			return errors.New(copilotUsage)
		}
		in = copilot.CopilotAdmin{Enabled: !*off, Office: *office, Model: *model}
	}
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	v, err := a.Copilot.AdminSettings(ctx)
	if args[0] == "set" {
		v, err = a.Copilot.SetAdmin(ctx, in)
	}
	if err != nil {
		return err
	}
	fmt.Printf("copilot %v, office assistant %v, model %s (proxy set up: %v)\n", v.Enabled, v.Office, v.Model, v.Possible)
	return nil
}
