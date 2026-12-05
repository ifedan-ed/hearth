package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// importCommand is `hearth import immich` (immich.go, internal/photoimport).
func importCommand(args []string) error {
	if len(args) > 0 && args[0] == "immich" {
		return importImmich(args[1:])
	}
	return errors.New(immichUsage)
}

// readSecret reads a password or key: the file's first line (the file
// may be /dev/stdin). It is never taken from the command line or the
// environment, where process listings and logs would show it. flag names
// the option in errors.
func readSecret(flag, file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("%s: %w", flag, err)
	}
	line, _, _ := strings.Cut(string(b), "\n")
	line = strings.TrimRight(line, "\r")
	if line == "" {
		return "", fmt.Errorf("%s is empty", flag)
	}
	return line, nil
}

// writeJSON writes v as indented JSON to file, readable by its owner only.
func writeJSON(file string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append(b, '\n'), 0o600)
}
