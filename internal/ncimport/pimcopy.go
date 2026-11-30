package ncimport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"hearth/internal/importkit"
	"hearth/internal/pim"
)

// Calendars, task lists, subscriptions and address books: each becomes a
// collection of its own in Hearth (never mixed into one the account
// already has), at the address "nextcloud-<its address>", with its name,
// colour, order and time zone; every resource in it is copied as the
// exact text Nextcloud keeps, so recurrences, exceptions, alarms,
// attendees, attachments, categories, photos and groups all come along.

// collPrefix starts the address of every collection the importer makes.
const collPrefix = "nextcloud-"

func (r *run) calendars(ctx context.Context) error {
	return r.collections(ctx, r.src.Calendars(), kindCalendar, kindEvent, pim.KindCalendar)
}

func (r *run) contacts(ctx context.Context) error {
	return r.collections(ctx, r.src.AddressBooks(), kindAddressBook, kindContact, pim.KindAddressBook)
}

// collections copies one kind of collection and what each holds.
func (r *run) collections(ctx context.Context, rd CollectionReader, collKind, objKind, pimKind string) error {
	colls, left, err := rd.Collections(ctx)
	if err != nil {
		return fmt.Errorf("listing %ss: %w", collKind, err)
	}
	ck, ok := r.rep.Kind(collKind+"s"), r.rep.Kind(objKind+"s")
	defer ck.Done()
	defer ok.Done()
	for _, l := range left {
		ck.Skip(collKind, l.Name, l.Reason)
	}
	recs := map[string]map[string]importkit.Record{}
	for _, k := range []string{collKind, kindSubscription, objKind} {
		if recs[k], err = r.led.All(ctx, k); err != nil {
			return err
		}
	}
	u := r.acct.pim()
	for _, c := range colls {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		kind, pk := collKind, pimKind
		if c.Subscription() {
			kind, pk = kindSubscription, pim.KindSubscription
		}
		coll, ok2, err := r.collection(ctx, u, c, kind, pk, recs[kind], ck)
		if err != nil {
			ck.Fail(kind, c.Name, err)
			continue
		}
		if !ok2 || c.Subscription() {
			continue
		}
		if err := r.objects(ctx, rd, u, c, coll, objKind, recs[objKind], ok); err != nil {
			ok.Fail(collKind, c.Name, err)
		}
	}
	return nil
}

// newCollection is what Hearth is asked to make or set for c.
func newCollection(c Collection, pk string) pim.NewCollection {
	return pim.NewCollection{Kind: pk, URI: collPrefix + c.URI, Name: c.Name, Color: c.Color, Order: c.Order,
		TimeZone: c.TimeZone, Components: c.Components, SourceURL: c.SourceURL, Refresh: c.Refresh}
}

// fingerprint is a collection's settings the importer writes, as one
// tag: changed in Nextcloud, or in Hearth, it changes.
func fingerprint(name, color string, order int32, tz string, comps []string, source string, refresh int32) string {
	h := sha256.Sum256([]byte(strings.Join([]string{name, color, strconv.Itoa(int(order)), tz, strings.Join(comps, ","),
		source, strconv.Itoa(int(refresh))}, "\x00")))
	return hex.EncodeToString(h[:12])
}

func sourcePrint(c Collection) string {
	return fingerprint(c.Name, c.Color, c.Order, c.TimeZone, c.Components, c.SourceURL, c.Refresh)
}

func hearthPrint(c pim.Collection) string {
	return fingerprint(c.OwnName, c.OwnColor, c.Order, c.TimeZone, c.Components, c.SourceURL, c.Refresh)
}

// collection makes or updates the Hearth collection for c. ok is false
// when it was skipped (and its contents with it).
func (r *run) collection(ctx context.Context, u pim.User, c Collection, kind, pk string, recs map[string]importkit.Record, k *importkit.KindReport) (pim.Collection, bool, error) {
	n := newCollection(c, pk)
	look := pk
	if pk == pim.KindSubscription {
		look = pim.KindCalendar // subscriptions share the calendars' addresses
	}
	existing, err := r.d.PIM.CollectionAt(ctx, u, u.ID, look, n.URI)
	exists := err == nil
	if err != nil && !errors.Is(err, pim.ErrNotFound) {
		return pim.Collection{}, false, err
	}
	var rec *importkit.Record
	if x, ok := recs[c.URI]; ok {
		rec = &x
	}
	dest := importkit.Dest{Exists: exists}
	if exists {
		dest.Tag = hearthPrint(existing)
	}
	d := importkit.Decide(sourcePrint(c), rec, dest)
	if d.Action == importkit.Skip {
		k.Skip(kind, c.Name, d.Reason)
		return pim.Collection{}, false, nil
	}
	if r.opt.DryRun || d.Action == importkit.Unchanged {
		// A dry run goes on to count what the collection holds.
		k.Count(d.Action, 0)
		return existing, true, nil
	}
	if err := r.led.Put(ctx, kind, importkit.Record{SourceID: c.URI, SourceTag: sourcePrint(c), Target: n.URI}); err != nil {
		return pim.Collection{}, false, err
	}
	var made pim.Collection
	if exists {
		made, err = r.d.PIM.UpdateCollection(ctx, u, existing.ID, n, existing.Hidden)
	} else {
		made, err = r.d.PIM.CreateCollection(ctx, u, n)
	}
	if err != nil {
		return pim.Collection{}, false, err
	}
	if err := r.led.Put(ctx, kind, importkit.Record{SourceID: c.URI, SourceTag: sourcePrint(c), Target: n.URI, TargetTag: hearthPrint(made)}); err != nil {
		return pim.Collection{}, false, err
	}
	k.Count(d.Action, 0)
	return made, true, nil
}

// objects copies a collection's resources: only what is new or changed
// since the last run is read from Nextcloud, in multigets of fifty.
func (r *run) objects(ctx context.Context, rd CollectionReader, u pim.User, c Collection, coll pim.Collection, kind string, recs map[string]importkit.Record, k *importkit.KindReport) error {
	refs, err := rd.Objects(ctx, c)
	if err != nil {
		return err
	}
	// What Hearth has in the collection now, by address and by UID (an
	// item added in Hearth under another address is still "there").
	have := map[string]pim.Object{}
	uids := map[string]string{}
	if coll.ID != 0 {
		objs, err := r.d.PIM.Objects(ctx, u, coll)
		if err != nil {
			return err
		}
		for _, o := range objs {
			have[o.URI] = o
			uids[o.UID] = o.URI
		}
	}
	type todo struct {
		ref ObjectRef
		rec *importkit.Record
		d   importkit.Decision
	}
	var fetch []string
	plan := map[string]todo{}
	for _, ref := range refs {
		id := c.URI + "/" + ref.Name
		var rec *importkit.Record
		target := ref.Name
		if x, ok := recs[id]; ok {
			rec, target = &x, x.Target
		}
		o, exists := have[target]
		d := importkit.Decide(ref.ETag, rec, importkit.Dest{Exists: exists, Tag: o.ETag})
		switch d.Action {
		case importkit.Skip:
			k.Skip(kind, c.Name+"/"+ref.Name, d.Reason)
		case importkit.Unchanged:
			k.Count(importkit.Unchanged, 0)
		default:
			plan[ref.Name] = todo{ref, rec, d}
			fetch = append(fetch, ref.Name)
		}
	}
	if r.opt.DryRun {
		for _, t := range plan {
			k.Count(t.d.Action, t.ref.Size)
		}
		return nil
	}
	if len(fetch) == 0 {
		return nil
	}
	got, err := rd.Fetch(ctx, c, fetch)
	if err != nil {
		return err
	}
	for _, o := range got {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		t, ok := plan[o.Name]
		if !ok {
			continue
		}
		delete(plan, o.Name)
		name := c.Name + "/" + o.Name
		uri := o.Name
		if t.rec != nil {
			uri = t.rec.Target
		}
		if t.rec == nil {
			// Matched by UID: an item with this UID that the importer did
			// not make is left alone.
			if uid := uidOf(o.Data); uid != "" {
				if at, ok := uids[uid]; ok && at != uri {
					k.Skip(kind, name, importkit.ReasonExists)
					continue
				}
			}
		}
		put := pim.Put{Origin: pim.OriginMigration, IfNoneMatch: t.d.Action == importkit.Create && !t.d.Overwrite}
		if t.d.Action == importkit.Update {
			put.IfMatch = t.rec.TargetTag
		}
		id := c.URI + "/" + o.Name
		if err := r.led.Put(ctx, kind, importkit.Record{SourceID: id, SourceTag: o.ETag, Target: uri}); err != nil {
			return err
		}
		stored, _, err := r.d.PIM.PutObject(ctx, u, coll, uri, o.Data, put)
		if errors.Is(err, pim.ErrPrecondition) {
			// Changed in Hearth between the listing and now.
			k.Skip(kind, name, importkit.ReasonChangedHere)
			continue
		}
		if err != nil {
			k.Fail(kind, name, readable(err))
			continue
		}
		if err := r.led.Put(ctx, kind, importkit.Record{SourceID: id, SourceTag: o.ETag, Target: uri, TargetTag: stored.ETag}); err != nil {
			return err
		}
		k.Count(t.d.Action, int64(len(o.Data)))
	}
	for name := range plan {
		k.Fail(kind, c.Name+"/"+name, errors.New("gone from Nextcloud while being copied"))
	}
	return nil
}

// uidOf reads the UID of an iCalendar object's first item (VEVENT,
// VTODO, VJOURNAL: every item of one object shares it) or of a vCard;
// a UID inside anything else (an alarm's) is not it.
func uidOf(data []byte) string {
	text := strings.NewReplacer("\r\n ", "", "\r\n\t", "", "\n ", "", "\n\t", "").Replace(string(data))
	var stack []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		prop, _, _ := strings.Cut(name, ";")
		switch strings.ToUpper(prop) {
		case "BEGIN":
			stack = append(stack, strings.ToUpper(strings.TrimSpace(value)))
		case "END":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case "UID":
			if len(stack) > 0 {
				switch stack[len(stack)-1] {
				case "VEVENT", "VTODO", "VJOURNAL", "VCARD":
					return strings.TrimSpace(value)
				}
			}
		}
	}
	return ""
}

// readable turns a refusal into words for the report.
func readable(err error) error {
	if inv, ok := pim.AsInvalid(err); ok {
		return errors.New(inv.Reason)
	}
	return err
}
