package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"hearth/internal/app"
	"hearth/internal/config"
	"hearth/internal/reseal"
)

// cryptCommand is `hearth crypt ...`, the at-rest keys' upkeep
// (decisions.md, "file encryption"):
//
//	hearth crypt rotate --owner home:5          a new key for one owner; its files re-encrypted
//	hearth crypt reseal --old-master-key-file F every sealed secret moved from an old master key to MASTER_KEY_FILE
func cryptCommand(args []string) error {
	usage := errors.New("usage: hearth crypt rotate --owner home:ID|tf:ID, or hearth crypt reseal --old-master-key-file FILE")
	if len(args) == 0 {
		return usage
	}
	fl := flag.NewFlagSet("crypt "+args[0], flag.ContinueOnError)
	owner := fl.String("owner", "", "whose key: home:<user id> or tf:<team folder id>")
	oldFile := fl.String("old-master-key-file", "", "the file holding the previous master key")
	if err := fl.Parse(args[1:]); err != nil {
		return err
	}
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	a, err := app.Open(ctx, cfg)
	if a != nil {
		defer a.Close()
	}
	if err != nil {
		return err
	}
	switch args[0] {
	case "rotate":
		if !strings.HasPrefix(*owner, "home:") && !strings.HasPrefix(*owner, "tf:") {
			return usage
		}
		if err := a.Files.RotateKey(ctx, *owner); err != nil {
			return err
		}
		fmt.Printf("%s has a new key; its files, versions and trash are re-encrypted\n", *owner)
	case "reseal":
		if *oldFile == "" {
			return usage
		}
		old, err := readKeyFile(*oldFile)
		if err != nil {
			return err
		}
		counts, err := reseal.Run(ctx, a.Pool, reseal.Columns(), old, cfg.MasterKey)
		if err != nil {
			return err
		}
		return printResealed(os.Stdout, counts)
	default:
		return usage
	}
	return nil
}

// readKeyFile reads 32 bytes written as hex or base64, as MASTER_KEY_FILE.
func readKeyFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	v := strings.TrimSpace(string(raw))
	if b, err := hex.DecodeString(v); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(v); err == nil && len(b) == 32 {
		return b, nil
	}
	return nil, fmt.Errorf("%s must hold 32 bytes as hex or base64", path)
}

// printResealed lists each column's moved values and fails when any value
// opened with neither key, naming where, so the admin knows what people
// must enter again.
func printResealed(w io.Writer, counts []reseal.Count) error {
	moved, lost := 0, 0
	for _, c := range counts {
		if c.Moved+c.Lost == 0 {
			continue
		}
		fmt.Fprintf(w, "%s.%s: %d moved, %d already current, %d open with neither key\n", c.Table, c.Column, c.Moved, c.Current, c.Lost)
		moved += c.Moved
		lost += c.Lost
	}
	fmt.Fprintf(w, "%d sealed values moved to the current master key\n", moved)
	if lost > 0 {
		return fmt.Errorf("%d sealed values open with neither master key and were left as they are", lost)
	}
	return nil
}
