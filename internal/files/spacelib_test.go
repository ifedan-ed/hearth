package files_test

import (
	"context"
	"slices"
	"strconv"
	"testing"

	"hearth/internal/files"
)

// spaceLibrary gives these people a space's library named name on the
// storage "tf:<id>", the way Spaces does since sharing step S5 turned team
// folders into libraries: a mount source registered on the files
// service, with every right. The files tests need no Spaces for it; Spaces'
// own rules (levels, approval) are tested in internal/spaces and httpapi.
func spaceLibrary(t *testing.T, svc *files.Service, name string, id int64, people ...int64) string {
	t.Helper()
	key := "tf:" + strconv.FormatInt(id, 10)
	svc.SetHooks("tf", nil, nil, func(_ context.Context, u files.User) ([]files.LibraryMount, error) {
		if !slices.Contains(people, u.ID) {
			return nil, nil
		}
		return []files.LibraryMount{{Name: name, Key: key, Perm: files.PermAll, Limit: -1}}, nil
	})
	svc.Invalidate()
	return key
}
