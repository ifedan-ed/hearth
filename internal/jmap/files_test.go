package jmap

import "testing"

// A photo between two paragraphs is a file though the server lists it in
// the bodies only; the text parts are not.
func TestFiles(t *testing.T) {
	text, photo := BodyPart{PartID: "1", BlobID: "a", Type: "text/plain"}, BodyPart{PartID: "2", BlobID: "b", Type: "image/jpeg"}
	pdf := BodyPart{PartID: "3", BlobID: "c", Type: "application/pdf", Name: "a.pdf", Disposition: "attachment"}
	e := Email{TextBody: []BodyPart{text, photo}, HTMLBody: []BodyPart{text, photo}, Attachments: []BodyPart{pdf}}
	got := e.Files()
	if len(got) != 2 || got[0].PartID != "2" || got[1].PartID != "3" {
		t.Fatalf("files: %+v", got)
	}
}
