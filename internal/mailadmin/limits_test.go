package mailadmin

import (
	"reflect"
	"strings"
	"testing"
)

// TestCheckLimits: each limit's range, with the attachment's lower end at
// Hearth's link threshold (10 MiB is 10.49 MB: 10 MB is refused, 10.5
// taken); values not given are not checked.
func TestCheckLimits(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	f := func(v float64) *float64 { return &v }
	const link = 10 << 20
	for _, ok := range []MailLimitsChange{
		{},
		{DailyRecipients: n(500), RecipientsPerMessage: n(100), AttachmentMB: f(20), MessagesPerConnection: n(100)},
		{DailyRecipients: n(1), RecipientsPerMessage: n(1), MessagesPerConnection: n(1), AttachmentMB: f(10.5)},
		{DailyRecipients: n(1_000_000), RecipientsPerMessage: n(10000), MessagesPerConnection: n(10000), AttachmentMB: f(1000)},
	} {
		if err := checkLimits(ok, link); err != nil {
			t.Errorf("%+v refused: %v", ok, err)
		}
	}
	for _, c := range []struct {
		in   MailLimitsChange
		says string
	}{
		{MailLimitsChange{DailyRecipients: n(0)}, "Recipients a day"},
		{MailLimitsChange{DailyRecipients: n(1_000_001)}, "Recipients a day"},
		{MailLimitsChange{RecipientsPerMessage: n(-1)}, "Recipients per message"},
		{MailLimitsChange{MessagesPerConnection: n(10001)}, "Messages per SMTP connection"},
		{MailLimitsChange{AttachmentMB: f(10)}, "at least 10.5 MB"},
		{MailLimitsChange{AttachmentMB: f(0)}, "at least 10.5 MB"},
		{MailLimitsChange{AttachmentMB: f(1000.1)}, "at most 1000 MB"},
	} {
		err := checkLimits(c.in, link)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%+v: %v", c.in, err)
		}
	}
}

// TestLimitValue: a number is written as the server keeps the field: an
// expression's value with no rules left, or the plain number.
func TestLimitValue(t *testing.T) {
	if got := recipientsField.value(150); !reflect.DeepEqual(got, map[string]any{"match": map[string]any{}, "else": "150"}) {
		t.Fatalf("expression: %v", got)
	}
	if got := attachmentField.value(20_000_000); got != int64(20_000_000) {
		t.Fatalf("plain: %v", got)
	}
	if mb(10<<20) != 10.5 || mb(20_000_000) != 20 {
		t.Fatalf("mb: %v %v", mb(10<<20), mb(20_000_000))
	}
}
