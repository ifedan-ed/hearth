package main

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"hearth/internal/index"
)

const indexUsage = "usage: hearth index set [--on|--off] [--embed-model NAME [--min-score X]|--no-embed] [--rate-day N] [--rate-night N]\n       hearth index show\n       hearth index queue --type MIME\n       hearth index ocr-retry"

// indexCommand sets the content index's settings from the command line
// (a new deploy, a test server, the evaluation) or shows them with the
// index's state. Admins change them later in Administration, Search
// index. A flag left out keeps the setting as it is. `queue --type`
// queues every file of a type for reading (a kind the index has just
// learned to read, such as EPUB books, application/epub+zip).
// `ocr-retry` reads again the texts whose recognition failed for good,
// once the cause is fixed (index.Service.RetryFailedOCR).
func indexCommand(args []string) error {
	if len(args) > 0 && args[0] == "queue" {
		return indexQueue(args[1:])
	}
	if len(args) == 1 && args[0] == "ocr-retry" {
		return indexOCRRetry()
	}
	if len(args) == 0 || (args[0] != "set" && args[0] != "show") {
		return errors.New(indexUsage)
	}
	fl := flag.NewFlagSet("index set", flag.ContinueOnError)
	on := fl.Bool("on", false, "switch the index on")
	off := fl.Bool("off", false, "switch the index off")
	model := fl.String("embed-model", "", "the LiteLLM embedding model for search by meaning")
	minScore := fl.Float64("min-score", -1, "the model's meaning cutoff, 0 to 0.99 (with --embed-model: the calibrated one when Hearth knows the model)")
	noEmbed := fl.Bool("no-embed", false, "switch search by meaning off (words only)")
	day := fl.Int("rate-day", 0, "backlog documents a minute by day")
	night := fl.Int("rate-night", 0, "backlog documents a minute in the night window")
	if args[0] == "set" {
		if err := fl.Parse(args[1:]); err != nil {
			return err
		}
		if fl.NArg() > 0 || (*on && *off) || (*model != "" && *noEmbed) || (*noEmbed && *minScore >= 0) || *minScore >= 1 {
			return errors.New(indexUsage)
		}
	}
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	if args[0] == "set" {
		set, err := a.Content.Settings(ctx)
		if err != nil {
			return err
		}
		switch {
		case *on:
			set.Enabled = true
		case *off:
			set.Enabled = false
		}
		switch {
		case *model != "":
			// A model brings its calibrated cutoff, as on the admin
			// screen; one not calibrated has none until it is given.
			if *model != set.EmbedModel {
				set.MinScore = index.Calibrated[*model]
			}
			set.EmbedModel = *model
		case *noEmbed:
			set.EmbedModel = ""
		}
		if *minScore >= 0 {
			set.MinScore = *minScore
		}
		if *day > 0 {
			set.RateDay = *day
		}
		if *night > 0 {
			set.RateNight = *night
		}
		if _, err := a.Content.SetSettings(ctx, set); err != nil {
			return err
		}
	}
	st, err := a.Content.Status(ctx)
	if err != nil {
		return err
	}
	model2 := st.Settings.EmbedModel
	if model2 == "" {
		model2 = "off"
	}
	fmt.Printf("index %v, meaning %s (cutoff %.2f), rates %d/%d a minute; ready %d, waiting %d, skipped %d, failed %d, queued %d, parts %d, to embed %d\n",
		st.Settings.Enabled, model2, st.Settings.MinScore, st.Settings.RateDay, st.Settings.RateNight, st.Ready, st.Waiting, st.Skipped, st.Failed,
		st.Queued, st.Parts, st.PartsToEmbed)
	if st.MeaningError != "" {
		fmt.Println("meaning:", st.MeaningError)
	}
	return nil
}

// indexQueue queues every file of one type in the index's backlog.
func indexQueue(args []string) error {
	fl := flag.NewFlagSet("index queue", flag.ContinueOnError)
	mime := fl.String("type", "", "the files' type, such as application/epub+zip")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 || *mime == "" {
		return errors.New(indexUsage)
	}
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	n, err := a.ContentFiles.QueueType(ctx, *mime)
	if err != nil {
		return err
	}
	fmt.Printf("queued %d files of type %s\n", n, *mime)
	return nil
}

// indexOCRRetry reads again the texts whose recognition failed for good.
func indexOCRRetry() error {
	ctx := context.Background()
	a, err := openApp(ctx)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	n, err := a.Content.RetryFailedOCR(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("%d texts wait for text recognition again\n", n)
	return nil
}
