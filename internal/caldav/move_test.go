package caldav_test

import "testing"

// DAV clients default to Overwrite: T. Failure at any step must leave
// both the previous file and the proposed replacement available.
func TestMoveReplacementIsAtomic(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	const work = "/remote.php/dav/calendars/ada/work/"
	must(t, e.do(ada, "MKCALENDAR", work, ""), 201)
	src, dst := cal+"source.ics", work+"target.ics"
	put := func(path, id string) string {
		must(t, e.do(ada, "PUT", path, ics(id, "DTSTART:20261201T090000Z")), 201)
		return must(t, e.do(ada, "GET", path, ""), 200).header.Get("ETag")
	}
	sourceTag := put(src, "source")
	targetTag := put(dst, "keep-me")
	unchanged := func() {
		t.Helper()
		for path, tag := range map[string]string{src: sourceTag, dst: targetTag} {
			r := must(t, e.do(ada, "GET", path, ""), 200)
			if tag == "" || r.header.Get("ETag") != tag {
				t.Fatalf("MOVE changed %s after failure", path)
			}
		}
	}
	must(t, e.do(ada, "MOVE", cal+"missing.ics", "", "Destination", e.base+dst), 404)
	unchanged()
	must(t, e.do(ada, "MOVE", src, "", "Destination", e.base+src), 403)
	unchanged()
	must(t, e.do(ada, "MOVE", src, "", "Destination", e.base+dst, "Overwrite", "F"), 412)
	must(t, e.do(ada, "MOVE", src, "", "Destination", e.base+dst, "If-Match", targetTag), 412)
	must(t, e.do(ada, "MOVE", src, "", "Destination", e.base+dst, "Overwrite", "wrong"), 400)
	unchanged()

	// The conflicting UID is at a third path, so a failed UPDATE after
	// deleting the destination has to roll the deletion back.
	put(work+"clash.ics", "source")
	must(t, e.do(ada, "MOVE", src, "", "Destination", e.base+dst, "If-Match", sourceTag), 403, "no-uid-conflict")
	unchanged()
	must(t, e.do(ada, "DELETE", work+"clash.ics", ""), 204)
	must(t, e.do(ada, "MOVE", src, "", "Destination", e.base+dst, "If-Match", sourceTag), 204)
	must(t, e.do(ada, "GET", src, ""), 404)
	must(t, e.do(ada, "GET", dst, ""), 200, "UID:source")
	must(t, e.do(ada, "MOVE", src, "", "Destination", e.base+dst, "If-Match", sourceTag), 412)
	must(t, e.do(ada, "GET", dst, ""), 200, "UID:source")
}

func TestCardDAVRenameWithExistingTarget(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	src, dst := book+"a.vcf", book+"b.vcf"
	must(t, e.do(ada, "PUT", src, vcf("one", "Alice", "a@example.org")), 201)
	must(t, e.do(ada, "PUT", dst, vcf("two", "Bob", "b@example.org")), 201)
	must(t, e.do(ada, "MOVE", src, "", "Destination", e.base+dst, "Overwrite", "F"), 412)
	must(t, e.do(ada, "GET", dst, ""), 200, "UID:two")
	must(t, e.do(ada, "MOVE", src, "", "Destination", e.base+dst, "Overwrite", "T"), 204)
	must(t, e.do(ada, "GET", src, ""), 404)
	must(t, e.do(ada, "GET", dst, ""), 200, "UID:one", "FN:Alice")
}
