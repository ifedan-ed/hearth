//go:build !linux

package preview

import (
	"errors"
	"os"
)

// memFile needs Linux's memfd; elsewhere (where the jail does not run
// either) a video that is not a plain local file gets no poster frame.
func memFile(string) (*os.File, error) {
	return nil, errors.New("preview: a video not on local disk needs Linux (memfd)")
}
