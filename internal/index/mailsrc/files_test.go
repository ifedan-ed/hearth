package mailsrc

import (
	"context"
	"strings"
	"testing"

	"hearth/internal/index"
	"hearth/internal/jmap"
)

// pictureReader is text recognition whose pictures are their words.
type pictureReader struct{}

func (pictureReader) Choose() (string, string) { return "small", "" }
func (pictureReader) Recognise(_ context.Context, _, _ string, data []byte, _ int, model string) (index.Reading, error) {
	return index.Reading{Text: strings.TrimSpace(string(data)), Pages: 1, Model: model}, nil
}

// picture is a picture of these words, large enough to be read.
func picture(words string) string { return words + strings.Repeat(" ", smallPicture) }

// TestFilesOfMail: a message is found by its files' names and by the
// words in them, as the message; pictures wait, unfetched, until mail's
// own switch is on, whatever the files' switch says; nobody else finds
// them, and they go with their message.
func TestFilesOfMail(t *testing.T) {
	a := newFakeMail("A")
	a.add("M1", "One Pager", "Please find attached the one pagers.")
	a.attach("M1", "2", "IMG_0667.png", "image/png", picture("Chest radiograph compliance"), true)
	a.attach("M1", "3", "protocol.doc", "application/msword", "Surfactant dosing protocol, weekly audit", false)
	a.attach("M1", "4", "logo.png", "image/png", "tiny", false)
	a.attach("M1", "5", "smime.p7s", "application/pkcs7-signature", "signature", false)
	a.add("M2", "Lunch", "Shall we have lunch?")
	r := newRig(t, map[int64]jmap.Conn{11: a})
	ctx, ada, ben := r.ctx, r.user("ada"), r.user("ben")
	if err := r.x.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	r.eventually("messages and the document", func() bool { return r.embedded(11) == 3 })
	r.eventually("the picture waiting", func() bool {
		return r.one(`SELECT count(*) FROM index_docs WHERE ref = '11:M1:2' AND state = 'waiting'`) == 1
	})
	if n := r.one(`SELECT count(*) FROM index_docs WHERE scope = 'mail:11'`); n != 4 {
		t.Fatalf("%d documents, want two messages and two files", n)
	}
	find := func(who int64, q string) []index.Hit {
		t.Helper()
		res, err := r.x.Search(ctx, index.Viewer{ID: who}, index.Query{Text: q, Kinds: []string{Kind}, Match: index.MatchWords})
		if err != nil {
			t.Fatal(err)
		}
		return res.Hits
	}
	h := find(ada, "surfactant")
	if len(h) != 1 || h[0].Title != "protocol.doc" || h[0].Link != "/mail?open=11:M1" || h[0].Cite != "11:M1" ||
		h[0].Path != "/box11@example.org/One Pager/protocol.doc" {
		t.Fatalf("by a document's words: %+v", h)
	}
	if h := find(ada, "IMG_0667.png"); len(h) == 0 || h[0].Cite != "11:M1" {
		t.Fatalf("by a picture's name: %+v", h)
	}
	if h := find(ben, "surfactant"); len(h) != 0 {
		t.Fatalf("another person found it: %+v", h)
	}
	if h, err := r.s.Words(ctx, ada, "surfactant protocol", []int64{11}, 10); err != nil || len(h) != 1 || h[0].EmailID != "M1" {
		t.Fatalf("Words: %v %+v", err, h)
	}
	if h, err := r.s.Search(ctx, ada, "surfactant dosing protocol weekly audit", []int64{11}, 10); err != nil || len(h) == 0 || h[0].EmailID != "M1" {
		t.Fatalf("by meaning: %v %+v", err, h)
	}
	if st, err := r.s.Status(ctx, ada); err != nil || st.Accounts[0].Indexed != 2 {
		t.Fatalf("the mailbox's progress counts files: %v %+v", err, st.Accounts)
	}

	// The files' switch reads nothing of mail; a client that does not
	// know mail's leaves it as it is.
	set, err := r.x.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fetched := a.downloads.Load()
	set.OCR, set.OCRMail, set.OCRRateDay, set.OCRRateNight = true, nil, 10000, 10000
	if set, err = r.x.SetSettings(ctx, set); err != nil || *set.OCRMail {
		t.Fatalf("settings: %v %+v", err, set)
	}
	if err := r.x.IndexNow(ctx, Kind, "11:M1:2"); err != nil {
		t.Fatal(err)
	}
	if a.downloads.Load() != fetched || len(find(ada, "radiograph")) != 0 {
		t.Fatal("a picture in mail was fetched with mail's recognition off")
	}
	if st, err := r.x.Status(ctx); err != nil || st.WaitingMail != 1 || st.WaitingFiles != 0 {
		t.Fatalf("waiting: %v %d %d", err, st.WaitingMail, st.WaitingFiles)
	}
	// What an administrator sees of mail not read: no subject, no file's name.
	r.one(`WITH u AS (UPDATE index_docs SET state = 'skipped', reason = 'x' WHERE ref = '11:M2' RETURNING 1) SELECT count(*) FROM u`)
	if st, err := r.x.Status(ctx); err != nil || len(st.Problems) != 1 || st.Problems[0].Path != "box11@example.org" {
		t.Fatalf("the admin's list: %v %+v", err, st.Problems)
	}
	on := true
	set.OCR, set.OCRMail = false, &on
	if _, err := r.x.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	r.eventually("the picture read", func() bool { h := find(ada, "radiograph"); return len(h) == 1 && h[0].Cite == "11:M1" })
	files, err := r.s.FilesText(ctx, ada, 11, "M1")
	if err != nil || len(files) != 2 {
		t.Fatalf("files: %v %+v", err, files)
	}
	for _, f := range files {
		if f.State != index.StateReady || f.Name == "IMG_0667.png" && f.Text != "Chest radiograph compliance" {
			t.Fatalf("file: %+v", f)
		}
	}
	// Switched off again, what was read stays.
	off := false
	set.OCRMail = &off
	if _, err := r.x.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if err := r.x.IndexNow(ctx, Kind, "11:M1:2"); err != nil || len(find(ada, "radiograph")) != 1 {
		t.Fatalf("lost when switched off: %v", err)
	}

	a.remove("M1")
	_ = r.s.Changed(ctx, 11)
	r.eventually("the files gone with the message", func() bool {
		return r.one(`SELECT count(*) FROM index_docs WHERE scope = 'mail:11'`) == 1
	})
}
