package httpapi

// Contacts as the web app uses them (internal/pim does the work): lists,
// cards, photos, groups, import and export, duplicates and merging.
// Address books themselves are managed through the collections API.

import (
	"context"
	"errors"
	"fmt"
	"hearth/internal/readaudit"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/pim"
	"hearth/internal/preview"
)

// Limits on what a request may send.
const (
	maxImportBytes = 64 << 20 // a .vcf with thousands of cards and photos
	maxPhotoBytes  = 25 << 20
)

// idList reads "1,2,3".
func idList(s string) ([]int64, error) {
	var out []int64
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return nil, fault.Invalid("ids", "Give ids as 1,2,3")
		}
		out = append(out, n)
	}
	return out, nil
}

// allOfThem instead of ids: the lists hidden from views as well. The
// screens ask so, as a hidden list opened by itself shows what it holds.
const allOfThem = "all"

// collectionsOf is the collections named (each checked), or with none
// named every visible one of the kind that is not hidden; allOfThem
// names the hidden ones too.
func (s *Server) collectionsOf(ctx context.Context, u pim.User, ids, kind string) ([]pim.Collection, error) {
	var list []int64
	if ids != allOfThem {
		var err error
		if list, err = idList(ids); err != nil {
			return nil, err
		}
	}
	if len(list) == 0 {
		all, err := s.pim.Collections(ctx, u, kind)
		if err != nil {
			return nil, err
		}
		var out []pim.Collection
		for _, c := range all {
			if !c.Hidden || ids == allOfThem {
				out = append(out, c)
			}
		}
		return out, nil
	}
	out := make([]pim.Collection, 0, len(list))
	for _, id := range list {
		c, err := s.pim.Collection(ctx, u, id)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// collMap is the collections of the refs, looked up once each.
func (s *Server) collMap(ctx context.Context, u pim.User, refs []pim.ContactRef) (map[int64]pim.Collection, error) {
	m := map[int64]pim.Collection{}
	for _, r := range refs {
		if _, ok := m[r.Book]; ok {
			continue
		}
		c, err := s.pim.Collection(ctx, u, r.Book)
		if err != nil {
			return nil, err
		}
		m[r.Book] = c
	}
	return m, nil
}

// photoCache keeps resized contact photos (list rows ask for the same
// small ones again and again). Keyed by card version, so a change is a
// new entry; when full it starts over.
type photoCache struct {
	mu sync.Mutex
	m  map[string][]byte
}

const photoCacheEntries = 4000

func (c *photoCache) get(k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.m[k]
	return b, ok
}

func (c *photoCache) put(k string, b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= photoCacheEntries {
		c.m = map[string][]byte{}
	}
	c.m[k] = b
}

var contactPhotos photoCache

type booksQuery struct {
	Books string `query:"books" maxLength:"2000" doc:"Address book ids, comma-separated; empty for all you see"`
}

type contactsListInput struct {
	Books string `query:"books" maxLength:"2000" doc:"Address book ids, comma-separated; empty for all you see"`
	Q     string `query:"q" maxLength:"200" doc:"Words to find (name, email, phone digits, organisation, notes)"`
	Group string `query:"group" maxLength:"200"`
}

type contactsListOutput struct {
	Body struct {
		Contacts []pim.ContactSummary `json:"contacts"`
	}
}

type contactPath struct {
	Book int64  `path:"book"`
	URI  string `path:"uri" maxLength:"255"`
}

type contactOutput struct{ Body pim.Contact }

type contactCreateInput struct {
	Body struct {
		Book    int64       `json:"book"`
		Contact pim.Contact `json:"contact"`
	}
}

type contactUpdateInput struct {
	Book int64  `path:"book"`
	URI  string `path:"uri" maxLength:"255"`
	Body struct {
		ETag    string      `json:"etag" maxLength:"64" doc:"The version you edited; empty to overwrite"`
		Contact pim.Contact `json:"contact"`
	}
}

type contactDeleteInput struct {
	Book int64  `path:"book"`
	URI  string `path:"uri" maxLength:"255"`
	ETag string `query:"etag" maxLength:"64"`
}

type contactPhotoInput struct {
	Book        int64  `path:"book"`
	URI         string `path:"uri" maxLength:"255"`
	Size        int    `query:"size" enum:"64,128,256" default:"128"`
	V           string `query:"v" maxLength:"64" doc:"The card's etag: with it the answer is cached for good"`
	IfNoneMatch string `header:"If-None-Match"`
}

type contactPhotoPut struct {
	Book int64  `path:"book"`
	URI  string `path:"uri" maxLength:"255"`
	streamBody
}

type contactGroupsOutput struct {
	Body struct {
		Groups []pim.GroupCount `json:"groups"`
	}
}

type contactGroupRenameInput struct {
	Body struct {
		Books string `json:"books,omitempty" maxLength:"2000"`
		From  string `json:"from" maxLength:"200"`
		To    string `json:"to" maxLength:"200"`
	}
}

type countOutput struct {
	Body struct {
		Changed int `json:"changed"`
	}
}

type contactGroupMembersInput struct {
	Body struct {
		Group    string           `json:"group" maxLength:"200"`
		Add      bool             `json:"add"`
		Contacts []pim.ContactRef `json:"contacts" maxItems:"5000"`
	}
}

type duplicatesOutput struct {
	Body struct {
		Sets []pim.DuplicateSet `json:"sets"`
	}
}

type mergeInput struct {
	Body struct {
		Contacts []pim.ContactRef `json:"contacts" minItems:"2" maxItems:"50" doc:"The first is kept"`
	}
}

type importInput struct {
	Book int64 `query:"book"`
	streamBody
}

type importOutput struct{ Body pim.ImportResult }

type exportInput struct {
	Book int64    `query:"book"`
	URIs []string `query:"uri" maxItems:"5000" doc:"Only these cards"`
}

type copyInput struct {
	Book int64  `path:"book"`
	URI  string `path:"uri" maxLength:"255"`
	Body struct {
		To   int64 `json:"to"`
		Move bool  `json:"move"`
	}
}

func (s *Server) registerContacts() {
	tags := []string{"Contacts"}
	register(s, huma.Operation{OperationID: "contacts", Method: http.MethodGet, Path: "/contacts", Tags: tags,
		Summary: "Contacts of your address books, sorted, with search and a group filter"}, Device,
		func(ctx context.Context, in *contactsListInput) (*contactsListOutput, error) {
			u := puser(principal(ctx))
			books, err := s.collectionsOf(ctx, u, in.Books, pim.KindAddressBook)
			if err != nil {
				return nil, err
			}
			out := &contactsListOutput{}
			var list []pim.ContactSummary
			if q := strings.TrimSpace(in.Q); q != "" {
				ids := make([]int64, len(books))
				for i, b := range books {
					ids[i] = b.ID
				}
				found, err := s.pim.Search(ctx, u, pim.KindAddressBook, pim.CompCard, q, ids, 200)
				if err != nil {
					return nil, err
				}
				hit := map[string]bool{}
				for _, o := range found {
					hit[strconv.FormatInt(o.CollectionID, 10)+"/"+o.URI] = true
				}
				all, err := s.pim.ContactSummaries(ctx, u, books)
				if err != nil {
					return nil, err
				}
				for _, c := range all {
					if hit[strconv.FormatInt(c.Book, 10)+"/"+c.URI] {
						list = append(list, c)
					}
				}
			} else {
				list, err = s.pim.ContactSummaries(ctx, u, books)
				if err != nil {
					return nil, err
				}
			}
			out.Body.Contacts = []pim.ContactSummary{}
			for _, c := range list {
				if in.Group != "" && !hasGroup(c.Groups, in.Group) {
					continue
				}
				out.Body.Contacts = append(out.Body.Contacts, c)
			}
			return out, nil
		})

	register(s, huma.Operation{OperationID: "contact-create", Method: http.MethodPost, Path: "/contacts", Tags: tags,
		Summary: "Add a contact", DefaultStatus: 201}, Device,
		func(ctx context.Context, in *contactCreateInput) (*contactOutput, error) {
			u := puser(principal(ctx))
			b, err := s.pim.Collection(ctx, u, in.Body.Book)
			if err != nil {
				return nil, err
			}
			c, err := s.pim.CreateContact(ctx, u, b, in.Body.Contact)
			return &contactOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "contact", Method: http.MethodGet, Path: "/contacts/{book}/{uri}", Tags: tags,
		Summary: "One contact in full"}, Device,
		func(ctx context.Context, in *contactPath) (*contactOutput, error) {
			u := puser(principal(ctx))
			b, err := s.pim.Collection(ctx, u, in.Book)
			if err != nil {
				return nil, err
			}
			c, err := s.pim.Contact(ctx, u, b, in.URI)
			if err == nil {
				s.reads.Note(ctx, u.ID, readaudit.KindContact, strconv.FormatInt(b.ID, 10)+"/"+in.URI, c.FN, readaudit.Opened)
			}
			return &contactOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "contact-update", Method: http.MethodPut, Path: "/contacts/{book}/{uri}", Tags: tags,
		Summary: "Change a contact (fields not in the model stay on the card)"}, Device,
		func(ctx context.Context, in *contactUpdateInput) (*contactOutput, error) {
			u := puser(principal(ctx))
			b, err := s.pim.Collection(ctx, u, in.Book)
			if err != nil {
				return nil, err
			}
			c, err := s.pim.UpdateContact(ctx, u, b, in.URI, in.Body.ETag, in.Body.Contact)
			return &contactOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "contact-delete", Method: http.MethodDelete, Path: "/contacts/{book}/{uri}", Tags: tags,
		Summary: "Delete a contact"}, Device,
		func(ctx context.Context, in *contactDeleteInput) (*empty, error) {
			u := puser(principal(ctx))
			b, err := s.pim.Collection(ctx, u, in.Book)
			if err != nil {
				return nil, err
			}
			return &empty{}, s.pim.DeleteContact(ctx, u, b, in.URI, in.ETag)
		})

	register(s, huma.Operation{OperationID: "contact-photo", Method: http.MethodGet, Path: "/contacts/{book}/{uri}/photo", Tags: tags,
		Summary:   "A contact's photo, square, at 64, 128 or 256 pixels",
		Responses: map[string]*huma.Response{"200": {Description: "The photo", Content: map[string]*huma.MediaType{"image/jpeg": {}}}}}, Device,
		func(ctx context.Context, in *contactPhotoInput) (*huma.StreamResponse, error) {
			u := puser(principal(ctx))
			b, err := s.pim.Collection(ctx, u, in.Book)
			if err != nil {
				return nil, err
			}
			raw, etag, err := s.pim.ContactPhoto(ctx, u, b, in.URI)
			if err != nil {
				return nil, err
			}
			key := fmt.Sprintf("%d/%s/%s/%d", b.ID, in.URI, etag, in.Size)
			data, ok := contactPhotos.get(key)
			if !ok {
				data, err = preview.Square(raw, in.Size)
				if err != nil {
					return nil, fault.New(404, "no_photo", "The photo cannot be read")
				}
				contactPhotos.put(key, data)
			}
			tag := `"` + etag + "-" + strconv.Itoa(in.Size) + `"`
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("ETag", tag)
				if in.V == etag {
					// The address names the version: it never changes.
					hctx.SetHeader("Cache-Control", "private, max-age=31536000, immutable")
				} else {
					hctx.SetHeader("Cache-Control", "private, no-cache")
				}
				if in.IfNoneMatch == tag {
					hctx.SetStatus(http.StatusNotModified)
					return
				}
				hctx.SetHeader("Content-Type", "image/jpeg")
				hctx.SetHeader("Content-Length", strconv.Itoa(len(data)))
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})

	register(s, huma.Operation{OperationID: "contact-photo-set", Method: http.MethodPut, Path: "/contacts/{book}/{uri}/photo", Tags: tags,
		Summary: "Set a contact's photo (any common picture; cropped square, 512 pixels at most)"}, Device,
		func(ctx context.Context, in *contactPhotoPut) (*contactOutput, error) {
			raw, err := io.ReadAll(io.LimitReader(in.body, maxPhotoBytes+1))
			if err != nil {
				return nil, err
			}
			if len(raw) > maxPhotoBytes {
				return nil, pim.ErrTooLarge
			}
			sq, err := preview.Square(raw, 512)
			if errors.Is(err, preview.ErrTooLarge) {
				return nil, fault.Invalid("photo_too_large", "This picture is too large")
			}
			if err != nil {
				return nil, fault.Invalid("not_a_picture", "This is not a picture")
			}
			u := puser(principal(ctx))
			b, err := s.pim.Collection(ctx, u, in.Book)
			if err != nil {
				return nil, err
			}
			c, err := s.pim.SetContactPhoto(ctx, u, b, in.URI, sq)
			return &contactOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "contact-photo-delete", Method: http.MethodDelete, Path: "/contacts/{book}/{uri}/photo", Tags: tags,
		Summary: "Remove a contact's photo"}, Device,
		func(ctx context.Context, in *contactPath) (*contactOutput, error) {
			u := puser(principal(ctx))
			b, err := s.pim.Collection(ctx, u, in.Book)
			if err != nil {
				return nil, err
			}
			c, err := s.pim.SetContactPhoto(ctx, u, b, in.URI, nil)
			return &contactOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "contact-copy", Method: http.MethodPost, Path: "/contacts/{book}/{uri}/copy", Tags: tags,
		Summary: "Copy or move a contact to another address book"}, Device,
		func(ctx context.Context, in *copyInput) (*contactOutput, error) {
			u := puser(principal(ctx))
			from, err := s.pim.Collection(ctx, u, in.Book)
			if err != nil {
				return nil, err
			}
			to, err := s.pim.Collection(ctx, u, in.Body.To)
			if err != nil {
				return nil, err
			}
			c, err := s.pim.CopyContact(ctx, u, from, in.URI, to, in.Body.Move)
			return &contactOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "contact-groups", Method: http.MethodGet, Path: "/contacts/groups", Tags: tags,
		Summary: "The groups used in your address books, with how many are in each"}, Device,
		func(ctx context.Context, in *booksQuery) (*contactGroupsOutput, error) {
			u := puser(principal(ctx))
			books, err := s.collectionsOf(ctx, u, in.Books, pim.KindAddressBook)
			if err != nil {
				return nil, err
			}
			out := &contactGroupsOutput{}
			out.Body.Groups, err = s.pim.Groups(ctx, u, books)
			return out, err
		})

	register(s, huma.Operation{OperationID: "contact-group-rename", Method: http.MethodPost, Path: "/contacts/groups/rename", Tags: tags,
		Summary: "Rename a group on every contact in it"}, Device,
		func(ctx context.Context, in *contactGroupRenameInput) (*countOutput, error) {
			u := puser(principal(ctx))
			books, err := s.collectionsOf(ctx, u, in.Body.Books, pim.KindAddressBook)
			if err != nil {
				return nil, err
			}
			out := &countOutput{}
			out.Body.Changed, err = s.pim.RenameGroup(ctx, u, books, in.Body.From, in.Body.To)
			return out, err
		})

	register(s, huma.Operation{OperationID: "contact-group-members", Method: http.MethodPost, Path: "/contacts/groups/members", Tags: tags,
		Summary: "Put contacts in a group, or take them out"}, Device,
		func(ctx context.Context, in *contactGroupMembersInput) (*countOutput, error) {
			u := puser(principal(ctx))
			colls, err := s.collMap(ctx, u, in.Body.Contacts)
			if err != nil {
				return nil, err
			}
			out := &countOutput{}
			out.Body.Changed, err = s.pim.SetGroupMembers(ctx, u, colls, in.Body.Contacts, in.Body.Group, in.Body.Add)
			return out, err
		})

	register(s, huma.Operation{OperationID: "contact-duplicates", Method: http.MethodGet, Path: "/contacts/duplicates", Tags: tags,
		Summary: "Contacts that look like the same person (same email, phone, or nearly the same name)"}, Device,
		func(ctx context.Context, in *booksQuery) (*duplicatesOutput, error) {
			u := puser(principal(ctx))
			books, err := s.collectionsOf(ctx, u, in.Books, pim.KindAddressBook)
			if err != nil {
				return nil, err
			}
			out := &duplicatesOutput{}
			out.Body.Sets, err = s.pim.Duplicates(ctx, u, books)
			return out, err
		})

	register(s, huma.Operation{OperationID: "contact-merge", Method: http.MethodPost, Path: "/contacts/merge", Tags: tags,
		Summary: "Merge contacts into the first (every distinct field kept; the others deleted)"}, Device,
		func(ctx context.Context, in *mergeInput) (*contactOutput, error) {
			u := puser(principal(ctx))
			colls, err := s.collMap(ctx, u, in.Body.Contacts)
			if err != nil {
				return nil, err
			}
			c, err := s.pim.MergeContacts(ctx, u, colls, in.Body.Contacts)
			return &contactOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "contact-import", Method: http.MethodPost, Path: "/contacts/import", Tags: tags,
		Summary: "Import a .vcf file (vCard 2.1, 3.0 or 4.0; a card already there by UID is updated)"}, Device,
		func(ctx context.Context, in *importInput) (*importOutput, error) {
			raw, err := io.ReadAll(io.LimitReader(in.body, maxImportBytes+1))
			if err != nil {
				return nil, err
			}
			if len(raw) > maxImportBytes {
				return nil, pim.ErrTooLarge
			}
			u := puser(principal(ctx))
			b, err := s.pim.Collection(ctx, u, in.Book)
			if err != nil {
				return nil, err
			}
			res, err := s.pim.ImportVCards(ctx, u, b, raw)
			return &importOutput{Body: res}, err
		})

	register(s, huma.Operation{OperationID: "contact-export", Method: http.MethodGet, Path: "/contacts/export", Tags: tags,
		Summary:   "An address book (or some of its contacts) as a .vcf file",
		Responses: map[string]*huma.Response{"200": {Description: "The cards", Content: map[string]*huma.MediaType{"text/vcard": {}}}}}, Device,
		func(ctx context.Context, in *exportInput) (*huma.StreamResponse, error) {
			u := puser(principal(ctx))
			b, err := s.pim.Collection(ctx, u, in.Book)
			if err != nil {
				return nil, err
			}
			data, err := s.pim.ExportVCards(ctx, u, b, in.URIs)
			if err != nil {
				return nil, err
			}
			name := b.Name + ".vcf"
			if len(in.URIs) == 1 {
				if c, err := s.pim.Contact(ctx, u, b, in.URIs[0]); err == nil {
					name = c.FN + ".vcf"
				}
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "text/vcard; charset=utf-8")
				hctx.SetHeader("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
				hctx.SetHeader("Content-Length", strconv.Itoa(len(data)))
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})
}

func hasGroup(gs []string, g string) bool {
	for _, x := range gs {
		if strings.EqualFold(x, g) {
			return true
		}
	}
	return false
}
