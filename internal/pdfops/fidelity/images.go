package fidelity

import (
	_ "embed"
	"encoding/json"
	"strconv"
)

// imagesScript lists a page's image XObjects (images.py).
//
//go:embed images.py
var imagesScript string

// StoredImage is one image XObject as the file stores it: the SHA-256
// of its encoded bytes says whether an edit kept the picture as it was
// (no decoding, no storing again at another quality).
type StoredImage struct {
	Ref    string `json:"ref"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Filter string `json:"filter"`
	SHA    string `json:"sha"`
}

// Images lists the image XObjects page (1-based) of path draws, its
// forms' included.
func (t *Tools) Images(path, password string, page int) ([]StoredImage, error) {
	in, err := t.inside(path)
	if err != nil {
		return nil, err
	}
	out, err := t.exec("python3", "-c", imagesScript, in, password, strconv.Itoa(page))
	if err != nil {
		return nil, err
	}
	var list []StoredImage
	return list, json.Unmarshal(out, &list)
}
