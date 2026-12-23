package theming

// How the pages the server writes itself look (a booking page, a poll, a
// form, an invitation, a published calendar): the app's own neutral
// colours with the instance's accent and name, in one stylesheet they
// all start from, so none has a palette of its own.

import (
	"context"
	_ "embed"
	"fmt"
	"regexp"
)

//go:embed pages.css
var pagesCSS string

var cssComment = regexp.MustCompile(`(?s)/\*.*?\*/\s*`)

// PageLook is an instance's name and its public pages' colours, as CSS
// tokens to put before a page's own stylesheet.
type PageLook struct{ Name, CSS string }

// Looks finds the instance's look for a page. Nil is the default's.
type Looks func(context.Context) PageLook

// Of is the look now.
func (f Looks) Of(ctx context.Context) PageLook {
	if f == nil {
		return LookOf(Effective{})
	}
	return f(ctx)
}

// PageLook is the instance's look; the default's when it cannot be read,
// for a page must not fail for its colours.
func (s *Service) PageLook(ctx context.Context) PageLook {
	e, err := s.Effective(ctx, 0)
	if err != nil {
		e = Effective{}
	}
	return LookOf(e)
}

// LookOf derives the look from a theme.
func LookOf(e Effective) PageLook {
	if e.Name == "" {
		e.Name = "Hearth"
	}
	p := PaletteOf(e.Primary)
	return PageLook{Name: e.Name, CSS: cssComment.ReplaceAllString(pagesCSS, "") + fmt.Sprintf(
		":root{--accent:%s;--accent-hover:%s;--accent-text:%s;--accent-soft:%s;--accent-soft-text:%s}\n@media (prefers-color-scheme: dark){:root{--accent:%s;--accent-hover:%s;--accent-text:%s;--accent-soft:%s;--accent-soft-text:%s}}\n",
		p.Accent, p.AccentHover, p.AccentText, p.AccentSoft, p.AccentSoftText,
		p.DarkAccent, p.DarkAccentHover, p.DarkAccentText, p.DarkAccentSoft, p.DarkSoftText)}
}
