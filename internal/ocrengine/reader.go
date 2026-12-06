package ocrengine

import "context"

// Reader reads the words of pictures: Hearth's own helper (Engine), or
// a provider (internal/ocrcloud). OCR_PROVIDER names one for every use,
// the content index's reading of scans and pictures, Recognise text and
// so Fill & Sign's places on scans (decisions.md, "One text recognition
// provider"); none is tried in place of another.
type Reader interface {
	// Choose is the model to read with now and why (the helper: small,
	// or tiny under load; a provider: its own name, always).
	Choose() (Model, string)
	// Read reads the pictures with the model, a page for each, in order.
	// A page's words are in its picture's pixels (Width, Height).
	Read(ctx context.Context, model Model, pics []Picture) ([]Page, error)
	// Placed says whether each word comes with its own box. A reader
	// without (text only) gives a page's text as one word covering the
	// whole picture: searchable, but no place can be found from it.
	Placed() bool
}

// Placed: the helper boxes every word.
func (e *Engine) Placed() bool { return true }

// Compile-time check that the helper is a Reader.
var _ Reader = (*Engine)(nil)
