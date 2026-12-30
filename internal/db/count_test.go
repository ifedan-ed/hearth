package db

import "testing"

func TestQueryName(t *testing.T) {
	for sql, want := range map[string]string{
		"-- name: ClaimJobs :many\nUPDATE jobs": "ClaimJobs",
		"\n\tselect 'a name' FROM users":        "SELECT",
		"commit":                                "COMMIT",
		"/* salary */ SELECT 1":                 "statement",
		"":                                      "statement",
	} {
		if got := queryName(sql); got != want {
			t.Errorf("%q: %q, want %q", sql, got, want)
		}
	}
}
