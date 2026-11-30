package immich

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"hearth/internal/importkit"
	"io"
	"net/http"
	"net/url"
	"time"
)

// The shapes of Immich 3.4's answers, only the fields read.

// Asset is one asset as Immich's search answers it.
type Asset struct {
	ID               string    `json:"id"`
	OwnerID          string    `json:"ownerId"`
	Type             string    `json:"type"` // IMAGE, VIDEO, AUDIO, OTHER
	OriginalFileName string    `json:"originalFileName"`
	OriginalMimeType string    `json:"originalMimeType"`
	Checksum         string    `json:"checksum"` // base64 SHA-1
	FileCreatedAt    time.Time `json:"fileCreatedAt"`
	FileModifiedAt   time.Time `json:"fileModifiedAt"`
	// LocalDateTime is the wall clock where it was taken, written with a
	// "Z" that means nothing.
	LocalDateTime    time.Time `json:"localDateTime"`
	UpdatedAt        time.Time `json:"updatedAt"`
	IsFavorite       bool      `json:"isFavorite"`
	IsTrashed        bool      `json:"isTrashed"`
	IsOffline        bool      `json:"isOffline"`
	Visibility       string    `json:"visibility"` // timeline, archive, hidden, locked
	LivePhotoVideoID *string   `json:"livePhotoVideoId"`
	LibraryID        *string   `json:"libraryId"`
	Exif             *Exif     `json:"exifInfo"`
	People           []Person  `json:"people"`
}

// Exif is the asset's details as Immich keeps them (a date, place or
// description corrected in Immich is here, not in the file).
type Exif struct {
	DateTimeOriginal *time.Time `json:"dateTimeOriginal"`
	TimeZone         *string    `json:"timeZone"`
	Latitude         *float64   `json:"latitude"`
	Longitude        *float64   `json:"longitude"`
	Description      *string    `json:"description"`
	Rating           *int       `json:"rating"`
	FileSizeInByte   *int64     `json:"fileSizeInByte"`
}

// SHA1 is the checksum's bytes (nil when it does not read).
func (a Asset) SHA1() []byte {
	b, err := base64.StdEncoding.DecodeString(a.Checksum)
	if err != nil || len(b) != 20 {
		return nil
	}
	return b
}

// Person is a person as Immich names them on an asset.
type Person struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	BirthDate *string    `json:"birthDate"` // "1990-05-01"
	IsHidden  bool       `json:"isHidden"`
	IsFavor   bool       `json:"isFavorite"`
	UpdatedAt *time.Time `json:"updatedAt"`
}

// Face is one face box on an asset with its person.
type Face struct {
	ID          string  `json:"id"`
	X1          int     `json:"boundingBoxX1"`
	Y1          int     `json:"boundingBoxY1"`
	X2          int     `json:"boundingBoxX2"`
	Y2          int     `json:"boundingBoxY2"`
	ImageWidth  int     `json:"imageWidth"`
	ImageHeight int     `json:"imageHeight"`
	Person      *Person `json:"person"`
}

// Album is an album as Immich lists it.
type Album struct {
	ID                    string      `json:"id"`
	Name                  string      `json:"albumName"`
	Description           string      `json:"description"`
	ThumbnailAssetID      *string     `json:"albumThumbnailAssetId"`
	Order                 string      `json:"order"`
	CreatedAt             time.Time   `json:"createdAt"`
	UpdatedAt             time.Time   `json:"updatedAt"`
	LastModifiedAssetTime *time.Time  `json:"lastModifiedAssetTimestamp"`
	AssetCount            int         `json:"assetCount"`
	Users                 []AlbumUser `json:"albumUsers"`
}

// AlbumUser is someone an album belongs to or is shared with.
type AlbumUser struct {
	Role string `json:"role"` // owner, editor, viewer
	User struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"user"`
}

// Stack is a stack with its members.
type Stack struct {
	ID             string `json:"id"`
	PrimaryAssetID string `json:"primaryAssetId"`
	Assets         []struct {
		ID string `json:"id"`
	} `json:"assets"`
}

// Me is the key's account.
func (c *Client) Me(ctx context.Context) (id string, err error) {
	var u struct {
		ID string `json:"id"`
	}
	if err := c.getJSON(ctx, "/api/users/me", &u); err != nil {
		return "", err
	}
	return u.ID, nil
}

// Partners counts the accounts that share their library with this one
// (their photos are theirs, and never copied).
func (c *Client) Partners(ctx context.Context) (int, error) {
	var ps []struct {
		ID string `json:"id"`
	}
	if err := c.getJSON(ctx, "/api/partners?direction=shared-with", &ps); err != nil {
		return 0, err
	}
	return len(ps), nil
}

// Statistics is Immich's own count of the account's photos and videos
// (timeline and archive; not the trash, not the locked folder).
func (c *Client) Statistics(ctx context.Context) (images, videos int, err error) {
	var s struct {
		Images int `json:"images"`
		Videos int `json:"videos"`
	}
	err = c.getJSON(ctx, "/api/assets/statistics", &s)
	return s.Images, s.Videos, err
}

// Filter is the part of a search the importer uses.
type Filter struct {
	// UpdatedAfter lists only what changed after this time (zero: all).
	UpdatedAfter time.Time
	// Trashed lists the trash instead.
	Trashed bool
	// HasPeople lists only assets with people on them.
	HasPeople bool
	// Album lists one album's members.
	Album string
	// People asks for each asset's people.
	People bool
}

// PageSize is how many assets one search answer holds.
const PageSize = 1000

// Search lists every asset the filter matches, a page at a time, each
// page handed to fn. The order is by the file's date, oldest first, so
// paging by offset (what Immich's cursor is) moves past what was there
// when the listing began; an asset uploaded meanwhile is listed by the
// next run (it is newer than that run's start).
func (c *Client) Search(ctx context.Context, f Filter, fn func([]Asset) error) error {
	filter := map[string]any{}
	if !f.UpdatedAfter.IsZero() {
		filter["updatedAt"] = map[string]string{"gt": f.UpdatedAfter.UTC().Format(time.RFC3339Nano)}
	}
	if f.Trashed {
		filter["trashedAt"] = map[string]string{"gt": "1970-01-01T00:00:00Z"}
	}
	if f.HasPeople {
		filter["hasPeople"] = map[string]bool{"eq": true}
	}
	if f.Album != "" {
		filter["albumIds"] = map[string][]string{"any": {f.Album}}
	}
	body := map[string]any{"size": PageSize, "withExif": true, "withPeople": f.People, "withStacked": true,
		"orderBy": map[string]string{"field": "fileCreatedAt", "direction": "asc"}, "filter": filter}
	for pages := 0; ; pages++ {
		var res struct {
			Assets struct {
				Items      []Asset `json:"items"`
				NextCursor *string `json:"nextCursor"`
			} `json:"assets"`
		}
		if err := c.postJSON(ctx, searchPath, body, &res); err != nil {
			return fmt.Errorf("listing Immich's assets: %w", err)
		}
		if err := fn(res.Assets.Items); err != nil {
			return err
		}
		if res.Assets.NextCursor == nil || len(res.Assets.Items) == 0 {
			return nil
		}
		if pages > 10000 {
			return errors.New("listing Immich's assets: more than ten million; stopped")
		}
		body["cursor"] = *res.Assets.NextCursor
	}
}

// Asset reads one asset by id (an interrupted copy's, picked up again).
func (c *Client) Asset(ctx context.Context, id string) (Asset, error) {
	var a Asset
	err := c.getJSON(ctx, "/api/assets/"+url.PathEscape(id), &a)
	return a, err
}

// IsGone says whether err is Immich's answer for an asset that is not
// there (deleted for good) or no longer this account's.
func IsGone(err error) bool {
	return importkit.IsStatus(err, http.StatusNotFound) || importkit.IsStatus(err, http.StatusBadRequest)
}

// Original streams an asset's original file, in pieces for a large one.
// The bytes are checked against Immich's checksum by the caller, so a
// file that changed half way is refused, not kept.
func (c *Client) Original(ctx context.Context, id string, size int64) io.ReadCloser {
	return c.kit.Ranged(ctx, "/api/assets/"+url.PathEscape(id)+"/original", "", size)
}

// Albums lists the albums the account owns or that are shared with it.
func (c *Client) Albums(ctx context.Context) ([]Album, error) {
	var as []Album
	err := c.getJSON(ctx, "/api/albums", &as)
	return as, err
}

// Stacks lists the account's stacks with their members.
func (c *Client) Stacks(ctx context.Context) ([]Stack, error) {
	var ss []Stack
	err := c.getJSON(ctx, "/api/stacks", &ss)
	return ss, err
}

// Faces reads one asset's face boxes with their people.
func (c *Client) Faces(ctx context.Context, asset string) ([]Face, error) {
	var fs []Face
	err := c.getJSON(ctx, "/api/faces?id="+url.QueryEscape(asset), &fs)
	return fs, err
}
