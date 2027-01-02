package main

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"hearth/internal/copilot"
)

const copilotUsage = "usage: hearth copilot set --model NAME [--off[=false]] [--office[=false]]\n       hearth copilot show"

// copilotCommand sets the Copilot's switch, the Office assistant's and
// the shared model from the command line (a new deploy, a test server),
// or shows them. A switch left out stays as it is. Admins change them
// later in Administration, Copilot.
func copilotCommand(args []string) error {
	if len(args) == 0 || (args[0] != "set" && args[0] != "show") {
		return errors.New(copilotUsage)
	}
	ctx := context.Background()
	var change func(*copilot.CopilotAdmin)
	if args[0] == "set" {
		var err error
		if change, err = copilotChange(args[1:]); err != nil {
			return err
		}
	}
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	v, err := a.Copilot.AdminSettings(ctx)
	if err == nil && change != nil {
		in := v.CopilotAdmin
		change(&in)
		v, err = a.Copilot.SetAdmin(ctx, in)
	}
	if err != nil {
		return err
	}
	fmt.Printf("copilot %v, office assistant %v, model %s (proxy set up: %v)\n", v.Enabled, v.Office, v.Model, v.Possible)
	return nil
}

// copilotChange reads the flags of `copilot set` as a change to the
// settings: the model, and only the switches given.
func copilotChange(args []string) (func(*copilot.CopilotAdmin), error) {
	fl := flag.NewFlagSet("copilot set", flag.ContinueOnError)
	model := fl.String("model", "", "the default chat model, as LiteLLM names it (required)")
	off := fl.Bool("off", false, "switch the Copilot off (--off=false: on)")
	office := fl.Bool("office", false, "switch the Office editor's assistant on (--office=false: off)")
	if err := fl.Parse(args); err != nil {
		return nil, err
	}
	if *model == "" || fl.NArg() > 0 {
		return nil, errors.New(copilotUsage)
	}
	return func(s *copilot.CopilotAdmin) {
		s.Model = *model
		fl.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "off":
				s.Enabled = !*off
			case "office":
				s.Office = *office
			}
		})
	}, nil
}
