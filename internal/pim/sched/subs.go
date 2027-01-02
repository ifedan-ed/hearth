package sched

// Subscriptions: calendars on the web (webcal), fetched on a schedule
// into a read-only collection. The fetch refuses private, loopback and
// link-local addresses after resolving, so a subscription cannot make the
// server read its own network; it is bounded in size and time. What it
// brings is written through pim (Origin "subscription"), one resource per
// UID, so CalDAV clients and the web app see it like any calendar, sync
// tokens and all.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/netguard"
	"hearth/internal/pim"
)

// maxFeed bounds one subscription's download.
const maxFeed = 20 << 20

// feedClient is the client for subscriptions; unless allowPrivate (tests
// on one machine), it connects to addresses on the open internet only
// (netguard.Internet), each redirect's too.
func feedClient(allowPrivate bool) *http.Client {
	d := netguard.InternetDialer(10*time.Second, allowPrivate)
	tr := &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConnsPerHost: 2}
	return &http.Client{Transport: tr, Timeout: 60 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("subscription: too many redirects")
		}
		return nil
	}}
}

// feedURLs are the addresses to try: webcal:// is https first, then http
// (as Apple's calendar does); http(s) is itself.
func feedURLs(src string) []string {
	l := strings.ToLower(src)
	switch {
	case strings.HasPrefix(l, "webcals://"):
		return []string{"https://" + src[len("webcals://"):]}
	case strings.HasPrefix(l, "webcal://"):
		rest := src[len("webcal://"):]
		return []string{"https://" + rest, "http://" + rest}
	}
	return []string{src}
}

// RefreshDue refreshes every subscription whose time has come.
func (s *Service) RefreshDue(ctx context.Context) error {
	due, err := s.pim.DueSubscriptions(ctx, 20)
	if err != nil {
		return err
	}
	for _, c := range due {
		if err := s.Refresh(ctx, c.ID); err != nil {
			// The address is often the key to a private calendar: the log
			// has why it failed, not where.
			if e, ok := errors.AsType[*url.Error](err); ok {
				err = e.Err
			}
			s.log.InfoContext(ctx, "subscription not refreshed", "collection", c.ID, "err", err)
		}
	}
	return nil
}

// Refresh fetches one subscription now and records how it went.
func (s *Service) Refresh(ctx context.Context, id int64) error {
	owner, coll, err := s.pim.Owner(ctx, id)
	if err != nil {
		return err
	}
	if coll.Kind != pim.KindSubscription {
		return pim.ErrNotFound
	}
	err = s.refresh(ctx, owner, coll)
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if rerr := s.pim.SetRefreshResult(ctx, id, msg); rerr != nil {
		return rerr
	}
	return err
}

func (s *Service) fetch(ctx context.Context, src string) ([]byte, error) {
	var last error
	for _, u := range feedURLs(src) {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("not a usable address")
		}
		req.Header.Set("Accept", "text/calendar, */*;q=0.5")
		req.Header.Set("User-Agent", "Hearth calendar subscription")
		resp, err := s.feeds.Do(req)
		if err != nil {
			cancel()
			last = err
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxFeed+1))
		resp.Body.Close()
		cancel()
		switch {
		case err != nil:
			last = err
		case resp.StatusCode != http.StatusOK:
			last = fmt.Errorf("the calendar's server answered %d", resp.StatusCode)
		case len(body) > maxFeed:
			return nil, fmt.Errorf("the calendar is larger than %d MB", maxFeed>>20)
		default:
			return body, nil
		}
	}
	return nil, last
}

// refresh replaces a subscription's resources with the feed's.
func (s *Service) refresh(ctx context.Context, owner pim.User, coll pim.Collection) error {
	body, err := s.fetch(ctx, coll.SourceURL)
	if err != nil {
		return err
	}
	cals, err := pim.ParseICSAll(body)
	if err != nil {
		return err
	}
	byUID := map[string]*ical.Calendar{}
	var zones []*ical.Component
	var order []string
	for _, cal := range cals {
		for _, c := range cal.Children {
			switch c.Name {
			case ical.CompTimezone:
				zones = append(zones, c)
			case ical.CompEvent, ical.CompToDo, ical.CompJournal:
				uid := text(c, ical.PropUID)
				if uid == "" {
					continue
				}
				one, ok := byUID[uid]
				if !ok {
					one = newCalendar(nil, "")
					byUID[uid] = one
					order = append(order, uid)
				}
				one.Children = append(one.Children, c)
			}
		}
	}
	existing, err := s.pim.Objects(ctx, owner, coll)
	if err != nil {
		return err
	}
	have := map[string]string{}
	for _, o := range existing {
		have[o.URI] = unstamped(o.Data)
	}
	keep := map[string]bool{}
	bad := 0
	put := pim.Put{Origin: originSubscription}
	for _, uid := range order {
		one := byUID[uid]
		one.Children = append(usedZones(one, zones), one.Children...)
		data, err := pim.EncodeICS(one)
		if err != nil {
			bad++
			continue
		}
		uri := feedURI(uid)
		keep[uri] = true
		if have[uri] == unstamped(string(data)) {
			continue
		}
		if _, _, err := s.pim.PutObject(ctx, owner, coll, uri, data, put); err != nil {
			bad++
			delete(keep, uri)
		}
	}
	for _, o := range existing {
		if !keep[o.URI] {
			if err := s.pim.DeleteObject(ctx, owner, coll, o.URI, put); err != nil && !errors.Is(err, pim.ErrNotFound) {
				return err
			}
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d of %d items could not be read", bad, len(order))
	}
	return nil
}

var stamps = regexp.MustCompile(`(?m)^DTSTAMP[:;].*\n`)

// unstamped is an item without the time it was written: many feeds put the
// time of the fetch there, and the item is the same.
func unstamped(data string) string { return stamps.ReplaceAllString(data, "") }

// usedZones are the VTIMEZONEs a calendar's components refer to.
func usedZones(cal *ical.Calendar, zones []*ical.Component) []*ical.Component {
	want := map[string]bool{}
	for _, c := range cal.Children {
		for _, props := range c.Props {
			for _, p := range props {
				if id := p.Params.Get(ical.PropTimezoneID); id != "" {
					want[id] = true
				}
			}
		}
	}
	var out []*ical.Component
	for _, z := range zones {
		id := text(z, ical.PropTimezoneID)
		if want[id] {
			out = append(out, z)
			delete(want, id)
		}
	}
	return out
}

// feedURI is the address of a subscribed item: from its UID, so it stays
// the same from one refresh to the next.
func feedURI(uid string) string {
	h := sha256.Sum256([]byte(uid))
	return "s-" + hex.EncodeToString(h[:12]) + ".ics"
}
