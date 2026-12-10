package mailclientcheck

import (
	"bytes"
	"testing"
)

// The FolderSync a phone sends first, as bytes: the example every
// ActiveSync implementation starts from ([MS-ASWBXML] code page 7:
// FolderSync 0x16, SyncKey 0x12, each with the content bit 0x40).
var folderSyncZero = []byte{0x03, 0x01, 0x6A, 0x00, 0x00, 0x07, 0x56, 0x52, 0x03, '0', 0x00, 0x01, 0x01}

func TestEncodeFolderSync(t *testing.T) {
	got := encode(el(pageFolderHierarchy, fhFolderSync, leaf(pageFolderHierarchy, fhSyncKey, "0")))
	if !bytes.Equal(got, folderSyncZero) {
		t.Fatalf("encoded % x\nwant    % x", got, folderSyncZero)
	}
}

// A Sync answer with pages switched inside, an empty tag and opaque data
// decodes to the tree that was meant.
func TestDecodeSyncAnswer(t *testing.T) {
	raw := []byte{0x03, 0x01, 0x6A, 0x00,
		0x45,                        // Sync
		0x5C,                        // Collections
		0x4F,                        // Collection
		0x4B, 0x03, '7', 0x00, 0x01, // SyncKey "7"
		0x4E, 0x03, '1', 0x00, 0x01, // Status "1"
		0x56,                                  // Commands
		0x47,                                  // Add
		0x4D, 0x03, '1', ':', '2', 0x00, 0x01, // ServerId "1:2"
		0x5D,             // ApplicationData
		0x00, 0x02, 0x54, // Email page, Subject
		0xC3, 0x02, 'h', 'i', 0x01, // opaque "hi", end Subject
		0x01,             // end ApplicationData
		0x01,             // end Add
		0x01,             // end Commands
		0x00, 0x00, 0x14, // AirSync page, MoreAvailable (empty)
		0x01, 0x01, 0x01, // end Collection, Collections, Sync
	}
	root, err := decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	col := root.path([2]byte{pageAirSync, asCollections}, [2]byte{pageAirSync, asCollection})
	if col.textOf(pageAirSync, asSyncKey) != "7" || col.textOf(pageAirSync, asStatus) != "1" {
		t.Fatalf("collection %+v", col)
	}
	add := col.child(pageAirSync, asCommands).all(pageAirSync, asAdd)
	if len(add) != 1 || add[0].textOf(pageAirSync, asServerID) != "1:2" ||
		add[0].child(pageAirSync, asApplicationData).textOf(pageEmail, emSubject) != "hi" {
		t.Fatalf("add %+v", add)
	}
	if col.child(pageAirSync, asMoreAvailable) == nil {
		t.Fatal("MoreAvailable (an empty tag) was lost")
	}
	// What encode writes, decode reads back the same.
	again, err := decode(encode(root))
	if err != nil || !bytes.Equal(encode(again), encode(root)) {
		t.Fatalf("round trip: %v", err)
	}
}

func TestDecodeRefusesBrokenInput(t *testing.T) {
	for name, raw := range map[string][]byte{
		"left open":    {0x03, 0x01, 0x6A, 0x00, 0x45},
		"string table": {0x03, 0x01, 0x6A, 0x02, 'a', 0x00, 0x05},
		"attributes":   {0x03, 0x01, 0x6A, 0x00, 0x85},
		"empty":        {0x03, 0x01, 0x6A, 0x00},
		"extra end":    {0x03, 0x01, 0x6A, 0x00, 0x05, 0x01},
	} {
		if _, err := decode(raw); err == nil {
			t.Errorf("%s: decoded without an error", name)
		}
	}
}

// The DAV answers' parts the check reads, with the prefixes servers use.
func TestMultistatusParts(t *testing.T) {
	doc := `<d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
<d:response><d:href>/dav/calendars/ada/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop></d:propstat></d:response>
<d:response><d:href>/dav/calendars/ada/personal/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/><c:calendar/></d:resourcetype></d:prop></d:propstat></d:response>
<d:response><d:href>/dav/calendars/ada/work/</d:href><d:propstat><d:prop><d:resourcetype><collection xmlns="DAV:"/><calendar xmlns="urn:ietf:params:xml:ns:caldav"/></d:resourcetype><d:displayname>calendar</d:displayname></d:prop></d:propstat></d:response>
</d:multistatus>`
	if n := countCollections(doc, "calendar"); n != 2 {
		t.Fatalf("calendars: %d, want 2 (a display name of the same word is not one)", n)
	}
	p := `<multistatus xmlns="DAV:"><response><propstat><prop><current-user-principal><href> /dav/principals/ada/ </href></current-user-principal></prop></propstat></response></multistatus>`
	if h := firstHref(p, "current-user-principal"); h != "/dav/principals/ada/" {
		t.Fatalf("principal %q", h)
	}
}
