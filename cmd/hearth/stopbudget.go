package main

import (
	"errors"
	"os"

	"hearth/internal/stopping"
)

// stopBudget prints internal/stopping's table (the steps of a stop after
// SHUTDOWN_SECONDS and each role's total) as JSON, for deployment checks
// that are not Go. It needs no settings, database or network.
func stopBudget(args []string) error {
	if len(args) != 1 || args[0] != "--json" {
		return errors.New("usage: hearth stop-budget --json")
	}
	_, err := os.Stdout.Write(stopping.JSON())
	return err
}
