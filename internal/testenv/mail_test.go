package testenv

import (
	"fmt"
	"reflect"
	"testing"
)

// recorder stands in for a test: it notes whether Mail skipped or failed
// it, and stops there as the real one does.
type recorder struct {
	testing.TB
	skipped, failed string
}

type stop struct{}

func (r *recorder) Helper() {}
func (r *recorder) Skipf(format string, args ...any) {
	r.skipped = fmt.Sprintf(format, args...)
	panic(stop{})
}
func (r *recorder) Fatalf(format string, args ...any) {
	r.failed = fmt.Sprintf(format, args...)
	panic(stop{})
}

func mailOf(keys ...string) (r *recorder, got []string) {
	r = &recorder{}
	defer func() {
		if p := recover(); p != nil && p != (stop{}) {
			panic(p)
		}
	}()
	return r, Mail(r, keys...)
}

// TestMail: the settings come back in order; one missing skips the test
// with no mail server or another server, and fails it when the server is
// a Hearth Mail build, which a run must never pass by skipping.
func TestMail(t *testing.T) {
	t.Setenv("MAIL_TEST_JMAP_URL", "http://127.0.0.1:1")
	t.Setenv("MAIL_TEST_ADMIN_TOKEN", "")
	t.Setenv("MAIL_TEST_HEARTH_MAIL", "")
	if r, got := mailOf("MAIL_TEST_JMAP_URL"); !reflect.DeepEqual(got, []string{"http://127.0.0.1:1"}) || r.skipped+r.failed != "" {
		t.Fatalf("set: %v %+v", got, r)
	}
	if r, _ := mailOf("MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN"); r.skipped == "" || r.failed != "" {
		t.Fatalf("another server: %+v", r)
	}
	t.Setenv("MAIL_TEST_HEARTH_MAIL", "hearth-mail:0123456789ab")
	if r, _ := mailOf("MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN"); r.skipped != "" || r.failed == "" {
		t.Fatalf("Hearth Mail: %+v", r)
	}
	if r, got := mailOf("MAIL_TEST_JMAP_URL"); len(got) != 1 || r.failed != "" {
		t.Fatalf("Hearth Mail, set: %v %+v", got, r)
	}
}
