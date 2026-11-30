package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"hearth/internal/app"
	"hearth/internal/config"
)

// cryptCommand is `hearth crypt ...`, the at-rest keys' upkeep
// (decisions.md, "file encryption"):
//
//	hearth crypt rotate --owner home:5          a new key for one owner; its files re-encrypted
//	hearth crypt reseal --old-master-key-file F the keys moved from an old master key to MASTER_KEY_FILE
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
		n, err := a.Keyring.Reseal(ctx, old)
		if err != nil {
			return err
		}
		fmt.Printf("%d keys moved to the current master key\n", n)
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
