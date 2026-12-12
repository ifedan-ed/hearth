package mailapp

import (
	"context"
	"fmt"
	"math"
	"strings"

	"hearth/internal/jmap"
)

// Attach or link: the one rule for files going out with a message, on
// the server (the Copilot's send_mail) as in the web composer
// (core/attachments.ts chooseMode, which reads the same session).
//
// A file goes as a share link when it is larger than MAIL_LINK_THRESHOLD_MB,
// or when attaching it would break a limit the sending server states in
// its JMAP session: a single blob over maxSizeUpload, or all attachments
// together over maxSizeAttachmentsPerEmail (Hearth Mail states its
// maxAttachmentSize setting there) or over the SMTP SIZE less base64's
// growth. So a link is offered above the lower of the server's limit and
// the threshold, and a message is never refused at Send for its files.
//
// A server that states none of these limits (some IMAP servers behind
// Hearth's connector, some JMAP servers): MAIL_LINK_THRESHOLD_MB alone
// decides. There is no guessed limit in its place; if such a server then
// refuses the message, the refusal is shown as it is.

// LinkPlan says, for files of these sizes in this order, which go as
// links (true) and which attached, after carried: the bytes the message
// carries already (a forward's own attachments), which stay attached.
func LinkPlan(carried int64, sizes []int64, threshold int64, l jmap.AttachLimits) []bool {
	limit := l.Cap()
	out := make([]bool, len(sizes))
	attached := carried
	for i, n := range sizes {
		switch {
		case threshold > 0 && n > threshold,
			l.Upload > 0 && n > l.Upload,
			limit > 0 && attached+n > limit:
			out[i] = true
		default:
			attached += n
		}
	}
	return out
}

// AttachLimitsOf is the sending account's stated limits (zero where it
// states none).
func (s *Service) AttachLimitsOf(ctx context.Context, u User, account int64) (jmap.AttachLimits, error) {
	a, err := s.Account(ctx, u, account)
	if err != nil {
		return jmap.AttachLimits{}, err
	}
	var out jmap.AttachLimits
	err = s.checked(ctx, a, func(c jmap.Conn) error {
		sess, err := c.Session(ctx)
		if err != nil {
			return err
		}
		out = sess.Limits()
		return nil
	})
	return out, err
}

// PlanLinks is LinkPlan for one of the person's accounts with this
// deployment's threshold.
func (s *Service) PlanLinks(ctx context.Context, u User, account, carried int64, sizes []int64) ([]bool, error) {
	l, err := s.AttachLimitsOf(ctx, u, account)
	if err != nil {
		return nil, err
	}
	return LinkPlan(carried, sizes, s.cfg.LinkThreshold, l), nil
}

// LinksText is the plain-text block of files sent as links, one line
// each, as the web composer writes it (core/compose.ts linksBlock).
func LinksText(links []FileLink) string {
	if len(links) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n")
	for _, l := range links {
		fmt.Fprintf(&b, "\n%s (%s): %s", l.Name, SizeText(l.Size), l.URL)
	}
	return b.String()
}

// SizeText is a file size as the web shows it (core/format.ts fileSize).
func SizeText(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	v := float64(n) / 1024
	u := 0
	for v >= 1024 && u < len(units)-1 {
		v /= 1024
		u++
	}
	if v < 10 {
		return fmt.Sprintf("%.1f %s", v, units[u])
	}
	return fmt.Sprintf("%d %s", int64(math.Round(v)), units[u])
}
