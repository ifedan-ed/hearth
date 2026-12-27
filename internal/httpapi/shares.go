package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/ocm"
	"hearth/internal/shares"
)

// Sharing: the person's side (make, change, remove shares; answer shares
// from other servers). Public links are in public.go, federation's own
// endpoints in ocm.go.

type sharesOutput struct {
	Body struct {
		Shares []shares.Share `json:"shares"`
		// LinksViewOnly: links to this item give viewing only (a notebook
		// or a section; shares/notebooklinks.go). Only with ?path=.
		LinksViewOnly bool `json:"linksViewOnly,omitempty" doc:"Links to this item are view only (a notebook or a section)"`
	}
}

type shareOutput struct{ Body shares.Share }

type accessOutput struct {
	Body struct {
		Access []shares.Access `json:"access"`
	}
}

type incomingOutput struct {
	Body struct {
		Shares []shares.Incoming `json:"shares"`
	}
}

type sharesForInput struct {
	Path string `query:"path" maxLength:"4096"`
}

// shareBody is what the sharing panel sends. On a change, fields left out
// stay; "" removes a password, 0 a download limit, "none" an expiry.
type shareBody struct {
	Path          string      `json:"path,omitempty" maxLength:"4096"`
	Type          string      `json:"type,omitempty" enum:"user,group,team,link,email,remote,guest" doc:"guest: an address, which makes a guest for it (or is the account that has it)"`
	WithID        int64       `json:"withId,omitempty"`
	With          string      `json:"with,omitempty" maxLength:"400" doc:"An email address (email) or name@server (remote)"`
	Permissions   *files.Perm `json:"permissions,omitempty" minimum:"1" maximum:"31"`
	Password      *string     `json:"password,omitempty" maxLength:"200"`
	ExpiresAt     *string     `json:"expiresAt,omitempty" doc:"RFC 3339 time or date (YYYY-MM-DD), or \"none\""`
	DownloadLimit *int32      `json:"downloadLimit,omitempty" minimum:"0" maximum:"100000"`
	HideDownload  *bool       `json:"hideDownload,omitempty"`
	Label         *string     `json:"label,omitempty" maxLength:"100"`
	Note          *string     `json:"note,omitempty" maxLength:"2000"`

	ExpectedFileID *int64 `json:"expectedFileId,omitempty" minimum:"1" doc:"Refuse if the item is no longer the one selected"`
}

type shareCreateInput struct {
	Body shareBody
}

type shareUpdateInput struct {
	ID   int64 `path:"id"`
	Body shareBody
}

type shareMailInput struct {
	ID   int64 `path:"id"`
	Body struct {
		To string `json:"to" minLength:"3" maxLength:"254" doc:"The email address to send the link to"`
	}
}

// request turns the body into the service's Request.
func (b shareBody) request() (shares.Request, error) {
	r := shares.Request{Path: b.Path, ExpectedFileID: b.ExpectedFileID, Type: b.Type, WithID: b.WithID, WithText: b.With, Permissions: b.Permissions,
		Password: b.Password, DownloadLimit: b.DownloadLimit, HideDownload: b.HideDownload, Label: b.Label, Note: b.Note}
	if b.ExpiresAt != nil {
		t, err := parseExpiry(*b.ExpiresAt)
		if err != nil {
			return r, err
		}
		r.Expires = &t
	}
	return r, nil
}

// parseExpiry reads a time or a date (a date means the end of that day,
// UTC); "none" or "" is no expiry (the zero time).
func parseExpiry(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "none" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if d, err := time.Parse("2006-01-02", s); err == nil {
		return d.Add(24*time.Hour - time.Second), nil
	}
	return time.Time{}, shares.ErrExpiry
}

// Recipients are the autocomplete answers of the sharing panel.
type Recipients struct {
	People []recipient `json:"people"`
	Groups []recipient `json:"groups"`
	Teams  []recipient `json:"teams"`
	// Email is set when the search text is an email address; Remote when it
	// has the form of a federated id name@server (whether there is such a
	// server, share-recipients-server says).
	Email  string `json:"email,omitempty"`
	Remote string `json:"remote,omitempty"`
}

type recipient struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Sub   string `json:"sub,omitempty"`
	Guest bool   `json:"guest,omitempty"`
}

type recipientsInput struct {
	Q string `query:"q" maxLength:"400"`
}

type recipientsOutput struct{ Body Recipients }

type peopleElsewhereOutput struct {
	Body struct {
		People []shares.RemotePerson `json:"people"`
	}
}

type serverThereOutput struct {
	Body struct {
		There bool `json:"there"`
	}
}

type serverThereInput struct {
	Address string `query:"address" maxLength:"400" doc:"name@server, typed in full"`
}

type connectedServersOutput struct {
	Body struct {
		Servers []ocm.ConnectedServer `json:"servers"`
	}
}

type connectServerInput struct {
	Body struct {
		Address string `json:"address" maxLength:"300" doc:"The other server's address: cloud.example.org"`
	}
}

type connectedServerOutput struct{ Body ocm.ConnectedServer }

type remoteSharesOutput struct {
	Body struct {
		Shares []shares.RemoteShare `json:"shares"`
	}
}

type shareSettingsOutput struct{ Body shares.ShareSettings }

type shareSettingsInput struct{ Body shares.ShareSettings }

type remoteAnswerInput struct {
	ID     int64  `path:"id"`
	Answer string `path:"answer" enum:"accept,decline"`
}

func (s *Server) registerShares() {
	tags := []string{"Sharing"}
	register(s, huma.Operation{OperationID: "shares-of", Method: http.MethodGet, Path: "/shares", Tags: tags,
		Summary: "The shares of a file or folder"}, Browser,
		func(ctx context.Context, in *sharesForInput) (*sharesOutput, error) {
			u := fuser(principal(ctx))
			list, err := s.shares.ForPath(ctx, u, in.Path)
			if err != nil {
				return nil, err
			}
			out := &sharesOutput{}
			out.Body.Shares = list
			out.Body.LinksViewOnly, err = s.shares.LinksViewOnly(ctx, u, in.Path)
			return out, err
		})

	register(s, huma.Operation{OperationID: "shares-mine", Method: http.MethodGet, Path: "/shares/mine", Tags: tags,
		Summary: "Everything one has shared"}, Browser,
		func(ctx context.Context, _ *empty) (*sharesOutput, error) {
			list, err := s.shares.SharedByMe(ctx, fuser(principal(ctx)))
			out := &sharesOutput{}
			out.Body.Shares = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "share-access", Method: http.MethodGet, Path: "/shares/access", Tags: tags,
		Summary: "Who reaches a file or folder, and why"}, Browser,
		func(ctx context.Context, in *sharesForInput) (*accessOutput, error) {
			list, err := s.shares.AccessList(ctx, fuser(principal(ctx)), in.Path)
			out := &accessOutput{}
			out.Body.Access = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "shares-with-me", Method: http.MethodGet, Path: "/shares/with-me", Tags: tags,
		Summary: "What others share with one, newest first"}, Browser,
		func(ctx context.Context, _ *empty) (*incomingOutput, error) {
			list, err := s.shares.SharedWithMe(ctx, fuser(principal(ctx)))
			out := &incomingOutput{}
			out.Body.Shares = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "me-share-settings", Method: http.MethodGet, Path: "/me/share-settings", Tags: tags,
		Summary: "How shares from others reach one's files"}, Member,
		func(ctx context.Context, _ *empty) (*shareSettingsOutput, error) {
			st, err := s.shares.SettingsOf(ctx, fuser(principal(ctx)))
			return &shareSettingsOutput{Body: st}, err
		})

	register(s, huma.Operation{OperationID: "me-share-settings-set", Method: http.MethodPut, Path: "/me/share-settings", Tags: tags,
		Summary: "Choose whether shares from others go into one's files at once"}, Member,
		func(ctx context.Context, in *shareSettingsInput) (*shareSettingsOutput, error) {
			st, err := s.shares.SetSettings(ctx, fuser(principal(ctx)), in.Body)
			return &shareSettingsOutput{Body: st}, err
		})

	register(s, huma.Operation{OperationID: "share-place", Method: http.MethodPost, Path: "/shares/{id}/place", Tags: tags,
		Summary: "Add something shared with one to one's files (at the top)"}, Browser,
		func(ctx context.Context, in *idPath) (*itemOutput, error) {
			u := fuser(principal(ctx))
			n, err := s.files.PlaceShare(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			it, err := s.item(ctx, u, n)
			return &itemOutput{Body: it}, err
		})

	register(s, huma.Operation{OperationID: "share-create", Method: http.MethodPost, Path: "/shares", Tags: tags,
		Summary: "Share a file or folder", DefaultStatus: 201}, Member,
		func(ctx context.Context, in *shareCreateInput) (*shareOutput, error) {
			r, err := in.Body.request()
			if err != nil {
				return nil, err
			}
			sh, err := s.shares.Create(ctx, fuser(principal(ctx)), r)
			return &shareOutput{Body: sh}, err
		})

	register(s, huma.Operation{OperationID: "share-update", Method: http.MethodPatch, Path: "/shares/{id}", Tags: tags,
		Summary: "Change a share's permissions or link options"}, Member,
		func(ctx context.Context, in *shareUpdateInput) (*shareOutput, error) {
			r, err := in.Body.request()
			if err != nil {
				return nil, err
			}
			sh, err := s.shares.Update(ctx, fuser(principal(ctx)), in.ID, r)
			return &shareOutput{Body: sh}, err
		})

	register(s, huma.Operation{OperationID: "share-mail", Method: http.MethodPost, Path: "/shares/{id}/mail", Tags: tags,
		Summary: "Mail a public link's address to someone (never its password)"}, Member,
		func(ctx context.Context, in *shareMailInput) (*empty, error) {
			return &empty{}, s.shares.MailLink(ctx, fuser(principal(ctx)), in.ID, in.Body.To)
		})

	register(s, huma.Operation{OperationID: "share-delete", Method: http.MethodDelete, Path: "/shares/{id}", Tags: tags,
		Summary: "Stop sharing"}, Member,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.shares.Delete(ctx, fuser(principal(ctx)), in.ID)
		})

	register(s, huma.Operation{OperationID: "share-recipients", Method: http.MethodGet, Path: "/shares/recipients", Tags: tags,
		Summary: "Whom one can share with: people, groups, teams, an email address, someone on another server"}, Member,
		func(ctx context.Context, in *recipientsInput) (*recipientsOutput, error) {
			return s.recipients(ctx, principal(ctx), in.Q)
		})

	// Apart from share-recipients, so the people here never wait for
	// another server's answer.
	register(s, huma.Operation{OperationID: "share-recipients-elsewhere", Method: http.MethodGet, Path: "/shares/recipients/elsewhere", Tags: tags,
		Summary: "People on the connected servers, found by name"}, Member,
		func(ctx context.Context, in *recipientsInput) (*peopleElsewhereOutput, error) {
			list, err := s.shares.PeopleElsewhere(ctx, fuser(principal(ctx)), in.Q)
			out := &peopleElsewhereOutput{}
			out.Body.People = list
			return out, err
		})

	// Apart too: nobody typing a mail address waits for its server.
	register(s, huma.Operation{OperationID: "share-recipients-server", Method: http.MethodGet, Path: "/shares/recipients/server", Tags: tags,
		Summary: "Whether an address is on another server one can share with"}, Member,
		func(ctx context.Context, in *serverThereInput) (*serverThereOutput, error) {
			there, err := s.shares.TakenElsewhere(ctx, fuser(principal(ctx)), in.Address)
			out := &serverThereOutput{}
			out.Body.There = there
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-connected-servers", Method: http.MethodGet, Path: "/admin/connected-servers", Tags: tags,
		Summary: "The other Hearth servers whose people are found in Share with"}, Admin,
		func(ctx context.Context, _ *empty) (*connectedServersOutput, error) {
			list, err := s.ocm.Servers(ctx)
			out := &connectedServersOutput{}
			out.Body.Servers = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-connected-server-add", Method: http.MethodPost, Path: "/admin/connected-servers", Tags: tags,
		Summary: "Connect another Hearth server", DefaultStatus: 201}, AdminFresh,
		func(ctx context.Context, in *connectServerInput) (*connectedServerOutput, error) {
			srv, err := s.ocm.Connect(ctx, actor(principal(ctx)), in.Body.Address)
			return &connectedServerOutput{Body: srv}, err
		})

	register(s, huma.Operation{OperationID: "admin-connected-server-remove", Method: http.MethodDelete, Path: "/admin/connected-servers/{id}", Tags: tags,
		Summary: "Disconnect another Hearth server (shares stay)"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.ocm.Disconnect(ctx, actor(principal(ctx)), in.ID)
		})

	register(s, huma.Operation{OperationID: "remote-shares", Method: http.MethodGet, Path: "/shares/remote", Tags: tags,
		Summary: "Shares other servers offered one"}, Browser,
		func(ctx context.Context, _ *empty) (*remoteSharesOutput, error) {
			list, err := s.shares.RemoteShares(ctx, fuser(principal(ctx)))
			out := &remoteSharesOutput{}
			out.Body.Shares = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "remote-share-answer", Method: http.MethodPost, Path: "/shares/remote/{id}/{answer}", Tags: tags,
		Summary: "Accept or decline a share from another server"}, Browser,
		func(ctx context.Context, in *remoteAnswerInput) (*empty, error) {
			return &empty{}, s.shares.AnswerRemote(ctx, fuser(principal(ctx)), in.ID, in.Answer == "accept")
		})

	register(s, huma.Operation{OperationID: "remote-share-leave", Method: http.MethodDelete, Path: "/shares/remote/{id}", Tags: tags,
		Summary: "Remove an accepted share from another server"}, Browser,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.shares.LeaveRemote(ctx, fuser(principal(ctx)), in.ID)
		})
}

// recipients answers the sharing panel's search: people by name (guests by
// their exact name only, as the directory never lists them), groups, one's
// own teams, and an email address or federated id typed in full.
func (s *Server) recipients(ctx context.Context, p *Principal, q string) (*recipientsOutput, error) {
	out := &recipientsOutput{}
	out.Body.People, out.Body.Groups, out.Body.Teams = []recipient{}, []recipient{}, []recipient{}
	q = strings.TrimSpace(q)
	if q == "" {
		return out, nil
	}
	people, err := s.users.SearchPeople(ctx, q, 10)
	if err != nil {
		return nil, err
	}
	for _, x := range people {
		if x.ID == p.User.ID {
			continue
		}
		name := x.DisplayName
		if name == "" {
			name = x.Username
		}
		out.Body.People = append(out.Body.People, recipient{ID: x.ID, Name: name, Sub: x.Username, Guest: x.Guest})
	}
	st := store.New(s.pool)
	groups, err := st.SearchGroups(ctx, store.SearchGroupsParams{Q: q, Lim: 5})
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		out.Body.Groups = append(out.Body.Groups, recipient{ID: g.ID, Name: g.Name})
	}
	teams, err := st.SearchTeamsOfUser(ctx, store.SearchTeamsOfUserParams{UserID: p.User.ID, Q: q, Lim: 5})
	if err != nil {
		return nil, err
	}
	for _, t := range teams {
		out.Body.Teams = append(out.Body.Teams, recipient{ID: t.ID, Name: t.Name})
	}
	if at := strings.LastIndexByte(q, '@'); at > 0 && at < len(q)-1 {
		if id, err := ocm.ParseCloudID(q); err == nil && strings.Contains(id.Server, ".") || strings.Contains(q, "://") || strings.Contains(q[at:], ":") {
			out.Body.Remote = q
		}
		if !strings.Contains(q, "://") && strings.Count(q, "@") == 1 && strings.Contains(q[at:], ".") {
			out.Body.Email = strings.ToLower(q)
		}
	}
	return out, nil
}
