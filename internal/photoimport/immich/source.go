package immich

import (
	"context"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"time"

	"hearth/internal/importkit"
	"hearth/internal/photoimport"
)

// Source is one Immich account as photoimport reads it.
type Source struct {
	c     *Client
	owner string
}

// Open checks the server and the key (Check) and makes the Source of the
// key's account.
func Open(ctx context.Context, c *Client, n Needs) (*Source, Version, error) {
	v, err := c.Check(ctx, n)
	if err != nil {
		return nil, v, err
	}
	me, err := c.Me(ctx)
	if err != nil {
		return nil, v, fmt.Errorf("reading the key's account: %w", err)
	}
	return &Source{c: c, owner: me}, v, nil
}

// ID names the server and the account: two Immich accounts copied into
// one Hearth account keep apart.
func (s *Source) ID() string { return s.c.Base() + " " + s.owner }

// Why things are not copied.
const (
	whyTrash    = "in Immich's trash"
	whyOthers   = "another Immich account's (a partner's or shared): theirs to copy"
	whyExternal = "in an Immich external library (a folder already on the server): show that folder in Photos instead"
	whyOffline  = "offline in Immich (its file is missing there)"
	whyKind     = "neither a photo nor a video"
	whyUnread   = "Immich has not read it yet (no size); the next run takes it"
)

// List lists the account's assets (all, or changed since).
func (s *Source) List(ctx context.Context, since time.Time) (photoimport.Listing, error) {
	ls := photoimport.Listing{Counted: -1}
	stacks, err := s.stacks(ctx)
	if err != nil {
		return ls, err
	}
	err = s.c.Search(ctx, Filter{UpdatedAfter: since}, func(page []Asset) error {
		for _, a := range page {
			if a.IsTrashed {
				continue // the trash is listed on its own below (a full listing)
			}
			pa, why := s.convert(a, stacks)
			if why != "" {
				ls.Left = append(ls.Left, importkit.Item{Kind: kindOf(a), Name: a.OriginalFileName, Reason: why})
				continue
			}
			ls.Assets = append(ls.Assets, pa)
			if a.Visibility != "hidden" {
				ls.Listed++
			}
		}
		return nil
	})
	if err != nil {
		return ls, err
	}
	if !since.IsZero() {
		return ls, nil
	}
	// A full listing also says what it leaves and how it compares with
	// Immich's own count.
	if err := s.c.Search(ctx, Filter{Trashed: true}, func(page []Asset) error {
		for _, a := range page {
			if a.OwnerID == s.owner {
				ls.Left = append(ls.Left, importkit.Item{Kind: kindOf(a), Name: a.OriginalFileName, Reason: whyTrash})
			}
		}
		return nil
	}); err != nil {
		return ls, err
	}
	images, videos, err := s.c.Statistics(ctx)
	if err != nil {
		return ls, fmt.Errorf("reading Immich's count: %w", err)
	}
	ls.Counted = images + videos
	ls.Notes = append(ls.Notes, "Immich's locked folder cannot be read with an API key (it needs the PIN): its photos are left in Immich and not counted here")
	if n, err := s.c.Partners(ctx); err != nil {
		return ls, fmt.Errorf("reading the partner shares: %w", err)
	} else if n > 0 {
		ls.Notes = append(ls.Notes, strconv.Itoa(n)+" Immich accounts share their photos with this one: theirs, not copied")
	}
	return ls, nil
}

func kindOf(a Asset) string {
	if a.Type == "VIDEO" {
		return "video"
	}
	return "photo"
}

// stack is an asset's stack and whether it is the cover.
type stack struct {
	id      string
	primary bool
}

func (s *Source) stacks(ctx context.Context) (map[string]stack, error) {
	ss, err := s.c.Stacks(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading Immich's stacks: %w", err)
	}
	out := map[string]stack{}
	for _, st := range ss {
		for _, a := range st.Assets {
			out[a.ID] = stack{id: st.ID, primary: a.ID == st.PrimaryAssetID}
		}
	}
	return out, nil
}

// convert turns Immich's asset into photoimport's, or says why it is not
// copied.
func (s *Source) convert(a Asset, stacks map[string]stack) (photoimport.Asset, string) {
	switch {
	case a.OwnerID != s.owner:
		return photoimport.Asset{}, whyOthers
	case a.IsTrashed:
		return photoimport.Asset{}, whyTrash
	case a.Type != "IMAGE" && a.Type != "VIDEO":
		return photoimport.Asset{}, whyKind
	case a.LibraryID != nil && *a.LibraryID != "":
		return photoimport.Asset{}, whyExternal
	case a.IsOffline:
		return photoimport.Asset{}, whyOffline
	case a.Exif == nil || a.Exif.FileSizeInByte == nil:
		return photoimport.Asset{}, whyUnread
	}
	// Immich's local time is the wall clock written as if it were UTC.
	l := a.LocalDateTime.UTC()
	local := time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), 0, time.UTC)
	pa := photoimport.Asset{ID: a.ID, Name: a.OriginalFileName, Video: a.Type == "VIDEO", Size: *a.Exif.FileSizeInByte, SHA1: a.SHA1(),
		Placed: local, FileTime: a.FileCreatedAt, Favourite: a.IsFavorite, Archived: a.Visibility == "archive",
		Lat: a.Exif.Latitude, Lon: a.Exif.Longitude}
	if t := a.Exif.DateTimeOriginal; t != nil {
		pa.HasDate, pa.Taken, pa.Local, pa.FileTime = true, t.UTC(), local, t.UTC()
		if a.Exif.TimeZone != nil {
			if off := math.Round(local.Sub(pa.Taken).Minutes()); math.Abs(off) <= 1080 {
				o := int16(off)
				pa.Offset = &o
			}
		}
	}
	if a.Exif.Description != nil {
		pa.Description = *a.Exif.Description
	}
	if a.Exif.Rating != nil {
		pa.Rating = *a.Exif.Rating
	}
	if a.LivePhotoVideoID != nil {
		pa.LiveVideo = *a.LivePhotoVideoID
	}
	if st, ok := stacks[a.ID]; ok {
		pa.Stack, pa.StackPrimary = st.id, st.primary
	}
	if a.People != nil {
		pa.People = []string{}
		for _, p := range a.People {
			pa.People = append(pa.People, p.ID)
		}
		slices.Sort(pa.People)
	}
	return pa, ""
}

// Get reads one asset again.
func (s *Source) Get(ctx context.Context, id string) (photoimport.Asset, bool, error) {
	a, err := s.c.Asset(ctx, id)
	if IsGone(err) {
		return photoimport.Asset{}, false, nil
	}
	if err != nil {
		return photoimport.Asset{}, false, err
	}
	stacks, err := s.stacks(ctx)
	if err != nil {
		return photoimport.Asset{}, false, err
	}
	pa, why := s.convert(a, stacks)
	return pa, why == "", nil
}

// Open streams an asset's original.
func (s *Source) Open(ctx context.Context, a photoimport.Asset) io.ReadCloser {
	return s.c.Original(ctx, a.ID, a.Size)
}

// Albums lists the account's own albums; the ones shared with it are
// another account's, and left.
func (s *Source) Albums(ctx context.Context) ([]photoimport.Album, []importkit.Item, error) {
	as, err := s.c.Albums(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("reading Immich's albums: %w", err)
	}
	var out []photoimport.Album
	var left []importkit.Item
	for _, a := range as {
		owner := ""
		var with []string
		for _, u := range a.Users {
			if u.Role == "owner" {
				owner = u.User.ID
			} else {
				with = append(with, u.User.Name)
			}
		}
		if owner != s.owner {
			left = append(left, importkit.Item{Kind: "album", Name: a.Name, Reason: "another Immich account's album, shared with this one"})
			continue
		}
		pa := photoimport.Album{ID: a.ID, Name: a.Name, Description: a.Description, Order: a.Order, Created: a.CreatedAt,
			Updated: a.UpdatedAt, SharedWith: with}
		if a.ThumbnailAssetID != nil {
			pa.Cover = *a.ThumbnailAssetID
		}
		last := ""
		if a.LastModifiedAssetTime != nil {
			last = a.LastModifiedAssetTime.UTC().Format(time.RFC3339Nano)
		}
		pa.Tag = a.UpdatedAt.UTC().Format(time.RFC3339Nano) + "|" + last + "|" + strconv.Itoa(a.AssetCount)
		out = append(out, pa)
	}
	return out, left, nil
}

// Members lists an album's own assets.
func (s *Source) Members(ctx context.Context, al photoimport.Album) ([]string, error) {
	var ids []string
	err := s.c.Search(ctx, Filter{Album: al.ID}, func(page []Asset) error {
		for _, a := range page {
			if a.OwnerID == s.owner {
				ids = append(ids, a.ID)
			}
		}
		return nil
	})
	return ids, err
}

// WithPeople lists the account's assets with people on them.
func (s *Source) WithPeople(ctx context.Context) ([]photoimport.Asset, map[string]photoimport.Person, error) {
	var out []photoimport.Asset
	people := map[string]photoimport.Person{}
	err := s.c.Search(ctx, Filter{HasPeople: true, People: true}, func(page []Asset) error {
		for _, a := range page {
			if a.OwnerID != s.owner {
				continue
			}
			pa := photoimport.Asset{ID: a.ID, Name: a.OriginalFileName, People: []string{}}
			for _, p := range a.People {
				pa.People = append(pa.People, p.ID)
				people[p.ID] = person(p)
			}
			slices.Sort(pa.People)
			out = append(out, pa)
		}
		return nil
	})
	return out, people, err
}

func person(p Person) photoimport.Person {
	out := photoimport.Person{ID: p.ID, Name: p.Name, Hidden: p.IsHidden, Favourite: p.IsFavor}
	if p.BirthDate != nil {
		if t, err := time.Parse("2006-01-02", *p.BirthDate); err == nil {
			out.Birth = &t
		}
	}
	if p.UpdatedAt != nil {
		out.Updated = p.UpdatedAt.UTC()
	}
	return out
}

// Faces reads an asset's face boxes.
func (s *Source) Faces(ctx context.Context, asset string) ([]photoimport.Face, error) {
	fs, err := s.c.Faces(ctx, asset)
	if err != nil {
		return nil, err
	}
	out := make([]photoimport.Face, 0, len(fs))
	for _, f := range fs {
		pf := photoimport.Face{ID: f.ID, X1: f.X1, Y1: f.Y1, X2: f.X2, Y2: f.Y2, W: f.ImageWidth, H: f.ImageHeight}
		if f.Person != nil {
			pf.Person, pf.P = f.Person.ID, person(*f.Person)
		}
		out = append(out, pf)
	}
	return out, nil
}
