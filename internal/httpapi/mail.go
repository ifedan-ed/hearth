package httpapi

// Mail as the web app uses it (internal/mailapp does the work). Each
// mailbox's JMAP goes through /mail/accounts/{id}/jmap, /upload and
// /download, so the browser never holds a mail server's token; the rest
// is what only Hearth can do: sign-ins, timed work, invitations into
// Hearth Calendar, contacts, files and search.
//
// Mail is for members: guests have no mailboxes here.

import (
	"context"
	"encoding/json"
	"errors"
	"hearth/internal/readaudit"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/embed"
	"hearth/internal/fault"
	"hearth/internal/index"
	"hearth/internal/index/mailsrc"
	"hearth/internal/jmap"
	"hearth/internal/mailapp"
	"hearth/internal/searchpage"
	"hearth/internal/vectors"
)

// muser is the signed-in person as the mail app sees them.
func muser(p *Principal) mailapp.User {
	email := ""
	if p.User.Email != nil {
		email = *p.User.Email
	}
	return mailUser(p.User.ID, p.User.Username, email, p.User.DisplayName, p.User.Kind)
}

func mailUser(id int64, username, email, name, kind string) mailapp.User {
	if name == "" {
		name = username
	}
	return mailapp.User{ID: id, Username: username, Email: email, Name: name, Guest: kind == "guest"}
}

type mailBootOutput struct{ Body mailapp.MailBoot }

// mailForward is where an administrator forwards one of the person's
// mailboxes (internal/mailadmin forward.go).
type mailForward struct {
	Account  int64  `json:"account"`
	To       string `json:"to"`
	KeepCopy bool   `json:"keepCopy"`
}

type mailForwardsOutput struct {
	Body struct {
		Forwards []mailForward `json:"forwards"`
	}
}

type mailAccountsOutput struct {
	Body struct {
		Accounts []mailapp.MailAccount `json:"accounts"`
	}
}

type mailAccountOutput struct {
	Body struct {
		Account mailapp.MailAccount `json:"account"`
	}
}

type mailAccountPath struct {
	ID int64 `path:"id"`
}

type mailAccountPatchInput struct {
	ID   int64 `path:"id"`
	Body struct {
		// Colour is one of mailapp.Colours; left out: kept.
		Colour string `json:"colour,omitempty" enum:"blue,orange,violet,green,pink,teal,amber,slate"`
		// Hidden takes the mailbox out of the person's lists, or puts it
		// back (it stays connected); left out: kept. The native mailbox
		// is never hidden.
		Hidden *bool `json:"hidden,omitempty"`
	}
}

// mailOrderInput is the person's own order of their mailboxes: every
// one of their mailboxes' ids, once.
type mailOrderInput struct {
	Body struct {
		IDs []int64 `json:"ids" maxItems:"100"`
	}
}

type mailProbeInput struct {
	Address string `query:"address" maxLength:"300"`
}

type mailProbeOutput struct{ Body mailapp.Probe }

type mailAddInput struct {
	Body struct {
		Address  string `json:"address" maxLength:"300"`
		Username string `json:"username,omitempty" maxLength:"254"`
		Secret   string `json:"secret" maxLength:"4096"`
		Auth     string `json:"auth" enum:"password,token"`
	}
}

type mailAddIMAPInput struct {
	Body struct {
		IMAP     mailapp.IMAPSettings `json:"imap"`
		Password string               `json:"password" maxLength:"4096"`
	}
}

type rawJSONOutput struct {
	ContentType string `header:"Content-Type"`
	Body        []byte
}

type mailJMAPInput struct {
	ID      int64 `path:"id"`
	RawBody []byte
}

type mailUploadInput struct {
	ID          int64  `path:"id"`
	AccountID   string `path:"accountId" maxLength:"256"`
	ContentType string `header:"Content-Type"`
	streamBody
}

type mailBlobOutput struct{ Body jmap.Blob }

type mailDownloadInput struct {
	ID        int64  `path:"id"`
	AccountID string `path:"accountId" maxLength:"256"`
	BlobID    string `path:"blobId" maxLength:"512"`
	Name      string `query:"name" maxLength:"255"`
	Type      string `query:"type" maxLength:"255"`
	Inline    bool   `query:"inline" doc:"Show it (pictures in a message, the viewer) rather than save it"`
}

type mailOAuthStartInput struct {
	Address  string `query:"address" maxLength:"300"`
	Provider string `query:"provider" enum:"google,microsoft"`
	Fresh    bool   `query:"fresh" doc:"Ask the provider for its sign-in form even when the browser is signed in there"`
}

type mailOAuthCallbackInput struct {
	Code        string `query:"code" maxLength:"4096"`
	State       string `query:"state" maxLength:"256"`
	Error       string `query:"error" maxLength:"256"`
	Description string `query:"error_description" maxLength:"1000"`
}

type mailViewInput struct {
	Body struct {
		View string `json:"view" maxLength:"32"`
	}
}

type mailSemanticInput struct {
	Body struct {
		Enabled bool `json:"enabled"`
	}
}

type mailSemanticOutput struct {
	Body struct {
		Available bool            `json:"available"`
		Enabled   bool            `json:"enabled"`
		Status    *mailsrc.Status `json:"status,omitempty"`
		Error     string          `json:"error,omitempty"`
	}
}

type mailMeaningInput struct {
	Q        string `query:"q" maxLength:"500"`
	Accounts string `query:"accounts" maxLength:"2000" doc:"Account ids, comma-separated"`
	Limit    int    `query:"limit" minimum:"1" maximum:"100" default:"40"`
}

type mailSimilarInput struct {
	Account  int64  `query:"account"`
	EmailID  string `query:"emailId" maxLength:"256"`
	Accounts string `query:"accounts" maxLength:"2000"`
	Limit    int    `query:"limit" minimum:"1" maximum:"100" default:"30"`
}

type mailHitsOutput struct {
	Body struct {
		Results []mailsrc.Hit `json:"results"`
	}
}

type mailTimedOutput struct {
	Body struct {
		Timed []mailapp.Timed `json:"timed"`
	}
}

type mailKeyOutput struct {
	Body struct {
		Key string `json:"key"`
	}
}

type mailSnoozeInput struct {
	ID   int64 `path:"id"`
	Body struct {
		EmailIDs  []string  `json:"emailIds" maxItems:"500"`
		SnoozedID string    `json:"snoozedId" maxLength:"256"`
		Until     time.Time `json:"until"`
		Subject   string    `json:"subject,omitempty" maxLength:"1000"`
	}
}

type mailRemindInput struct {
	ID   int64 `path:"id"`
	Body struct {
		EmailID   string    `json:"emailId" maxLength:"256"`
		MessageID string    `json:"messageId,omitempty" maxLength:"1000" doc:"The message's Message-ID, where creating it answered one (an IMAP mailbox, which gives the message a new id in Sent)"`
		At        time.Time `json:"at"`
		Subject   string    `json:"subject,omitempty" maxLength:"1000"`
	}
}

type mailSendLaterInput struct {
	ID   int64 `path:"id"`
	Body struct {
		EmailID    string     `json:"emailId" maxLength:"256"`
		IdentityID string     `json:"identityId" maxLength:"256"`
		At         time.Time  `json:"at"`
		RemindAt   *time.Time `json:"remindAt,omitempty"`
		Subject    string     `json:"subject,omitempty" maxLength:"1000"`
	}
}

type mailTimedPath struct {
	ID   int64  `path:"id"`
	Kind string `path:"kind" enum:"snooze,remind,send"`
	Key  string `path:"key" maxLength:"600"`
}

type mailDoneOutput struct {
	Body struct {
		Done bool `json:"done"`
	}
}

type mailBlobInput struct {
	ID   int64 `path:"id"`
	Body struct {
		BlobID string `json:"blobId" maxLength:"512"`
	}
}

type mailInvitationOutput struct{ Body mailapp.Invitation }

// mailHintsInput: a message's "Add to calendar" suggestions and its text
// and HTML (for the meeting link), capped as a message body is.
type mailHintsInput struct {
	Body struct {
		Hints []mailapp.HintCheck `json:"hints" maxItems:"8"`
		Text  string              `json:"text,omitempty" maxLength:"262144"`
	}
}

type mailHintsOutput struct{ Body mailapp.HintsChecked }

type mailRespondInput struct {
	ID   int64 `path:"id"`
	Body struct {
		BlobID   string `json:"blobId" maxLength:"512"`
		Answer   string `json:"answer" enum:"ACCEPTED,TENTATIVE,DECLINED"`
		Calendar int64  `json:"calendar,omitempty" doc:"Calendar id; 0 for the default"`
	}
}

type mailAnsweredOutput struct{ Body mailapp.Answered }

type mailResultOutput struct {
	Body struct {
		Result string `json:"result"`
	}
}

type mailContactsInput struct {
	Q     string `query:"q" maxLength:"200"`
	Limit int    `query:"limit" minimum:"1" maximum:"50" default:"8"`
}

type mailContactsOutput struct {
	Body struct {
		Contacts []mailapp.ContactHit `json:"contacts"`
	}
}

type mailKnownInput struct {
	Emails string `query:"emails" maxLength:"10000" doc:"Addresses, comma-separated"`
}

type mailKnownOutput struct {
	Body struct {
		Known map[string]bool `json:"known"`
	}
}

// mailInvitationsBody is which arriving invitations go into Calendar.
type mailInvitationsBody struct {
	Invitations string `json:"invitations" enum:"known,always,never"`
}

type mailInvitationsInput struct{ Body mailInvitationsBody }
type mailInvitationsOutput struct{ Body mailInvitationsBody }

type mailOtherDeleteInput struct {
	Email string `path:"email" maxLength:"254"`
}

// mailOthersOutput is the person's Other contacts and their switch.
type mailOthersOutput struct {
	Body struct {
		Enabled  bool                   `json:"enabled"`
		Contacts []mailapp.OtherContact `json:"contacts"`
	}
}

type mailSaveContactInput struct {
	Body mailapp.ContactDetails
}

type mailPathInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Path string `json:"path" maxLength:"4096"`
		// Shared: the group mailbox the message is sent from (its JMAP
		// account id within the mailbox's session; mailapp groups.go).
		Shared string `json:"shared,omitempty" maxLength:"255"`
	}
}

type mailAttachedOutput struct{ Body mailapp.Attached }

type mailLinkInput struct {
	Body struct {
		Path string `json:"path" maxLength:"4096"`
	}
}

type mailLinkOutput struct{ Body mailapp.FileLink }

type mailUploadTargetInput struct {
	Body struct {
		Name string `json:"name" maxLength:"255"`
	}
}

type mailPathOutput struct {
	Body struct {
		Path string `json:"path"`
	}
}

type mailSaveInput struct {
	ID   int64 `path:"id"`
	Body struct {
		BlobID string `json:"blobId" maxLength:"512"`
		Name   string `json:"name" maxLength:"255"`
		Folder string `json:"folder" maxLength:"4096"`
		// Shared: the group mailbox the message is in, as mailPathInput's.
		Shared string `json:"shared,omitempty" maxLength:"255"`
	}
}

type mailUnsubscribeInput struct {
	Body struct {
		URL string `json:"url" maxLength:"4096"`
	}
}

type mailSearchInput struct {
	Q      string `query:"q" maxLength:"500"`
	Limit  int    `query:"limit" minimum:"1" maximum:"50" default:"8"`
	Paged  bool   `query:"paged" doc:"Paged through (the search's Mail group): every page reads the same, deeper lists"`
	Cursor string `query:"cursor" maxLength:"200" doc:"The next page of a paged search: the answer's next, as it was"`
}

type mailSearchOutput struct {
	Body struct {
		Results []mailapp.FoundMail `json:"results"`
		// Next asks for the page after this one (absent: the last).
		Next string `json:"next,omitempty"`
	}
}

// accountIDs reads "1,2,3".
func accountIDs(s string) []int64 {
	var out []int64
	for _, part := range strings.Split(s, ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil && id > 0 {
			out = append(out, id)
		}
	}
	return out
}

func (s *Server) registerMail() {
	tags := []string{"Mail"}
	reg := func(op huma.Operation) huma.Operation {
		op.Tags = tags
		return op
	}

	register(s, reg(huma.Operation{OperationID: "mail-boot", Method: http.MethodGet, Path: "/mail/boot",
		Summary: "What the mail screen starts from: accounts, sessions, the last view's inbox"}), Member,
		func(ctx context.Context, _ *empty) (*mailBootOutput, error) {
			b, err := s.mail.Boot(ctx, muser(principal(ctx)))
			return &mailBootOutput{Body: b}, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-accounts", Method: http.MethodGet, Path: "/mail/accounts",
		Summary: "Your mailboxes"}), Member,
		func(ctx context.Context, _ *empty) (*mailAccountsOutput, error) {
			list, err := s.mail.Accounts(ctx, muser(principal(ctx)))
			out := &mailAccountsOutput{}
			out.Body.Accounts = list
			return out, err
		})

	// Asked for by Mail's settings alone: it is the mail server's to answer.
	register(s, reg(huma.Operation{OperationID: "mail-forwards", Method: http.MethodGet, Path: "/mail/forwards",
		Summary: "Where an administrator forwards your mailboxes' mail"}), Member,
		func(ctx context.Context, _ *empty) (*mailForwardsOutput, error) {
			list, err := s.mail.Accounts(ctx, muser(principal(ctx)))
			if err != nil {
				return nil, err
			}
			own := map[string]int64{}
			for _, a := range list {
				if a.Native || a.Owned {
					own[strings.ToLower(a.Username)] = a.ID
				}
			}
			found, err := s.mailadmin.ForwardsOf(ctx, slices.Sorted(maps.Keys(own)))
			if err != nil {
				return nil, err
			}
			out := &mailForwardsOutput{}
			out.Body.Forwards = []mailForward{}
			for address, f := range found {
				out.Body.Forwards = append(out.Body.Forwards, mailForward{Account: own[address], To: f.To, KeepCopy: f.KeepCopy})
			}
			return out, nil
		})

	register(s, reg(huma.Operation{OperationID: "mail-probe", Method: http.MethodGet, Path: "/mail/probe",
		Summary: "How a mailbox at this address can be signed in to"}), Member,
		func(ctx context.Context, in *mailProbeInput) (*mailProbeOutput, error) {
			p, err := s.mail.ProbeAddress(ctx, in.Address)
			return &mailProbeOutput{Body: p}, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-account-add", Method: http.MethodPost, Path: "/mail/accounts",
		Summary: "Add a JMAP mailbox with a password, app password or API token (checked first)", DefaultStatus: 201}), Member,
		func(ctx context.Context, in *mailAddInput) (*mailAccountOutput, error) {
			a, err := s.mail.AddWithSecret(ctx, muser(principal(ctx)), in.Body.Address, in.Body.Username, in.Body.Secret, in.Body.Auth)
			out := &mailAccountOutput{}
			out.Body.Account = a
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-account-add-imap", Method: http.MethodPost, Path: "/mail/accounts/imap",
		Summary: "Add an IMAP and SMTP mailbox (checked first)", DefaultStatus: 201}), Member,
		func(ctx context.Context, in *mailAddIMAPInput) (*mailAccountOutput, error) {
			a, err := s.mail.AddIMAP(ctx, muser(principal(ctx)), in.Body.IMAP, in.Body.Password)
			out := &mailAccountOutput{}
			out.Body.Account = a
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-account-remove", Method: http.MethodDelete, Path: "/mail/accounts/{id}",
		Summary: "Disconnect an additional mailbox (nothing on the mail server is touched; the native one is an admin's)", DefaultStatus: 204}), Member,
		func(ctx context.Context, in *mailAccountPath) (*empty, error) {
			return &empty{}, s.mail.Remove(ctx, muser(principal(ctx)), in.ID)
		})

	register(s, reg(huma.Operation{OperationID: "mail-account-update", Method: http.MethodPatch, Path: "/mail/accounts/{id}",
		Summary: "Change a mailbox's colour, or hide or show it"}), Member,
		func(ctx context.Context, in *mailAccountPatchInput) (*mailAccountOutput, error) {
			u := muser(principal(ctx))
			if in.Body.Hidden != nil {
				if err := s.mail.SetHidden(ctx, u, in.ID, *in.Body.Hidden); err != nil {
					return nil, err
				}
			}
			out := &mailAccountOutput{}
			var err error
			if in.Body.Colour != "" {
				out.Body.Account, err = s.mail.SetColour(ctx, u, in.ID, in.Body.Colour)
			} else {
				out.Body.Account, err = s.mail.Account(ctx, u, in.ID)
			}
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-accounts-order", Method: http.MethodPut, Path: "/mail/accounts/order",
		Summary: "Put one's mailboxes in an order of one's own (the native one stays first)", DefaultStatus: 204}), Member,
		func(ctx context.Context, in *mailOrderInput) (*empty, error) {
			return &empty{}, s.mail.Reorder(ctx, muser(principal(ctx)), in.Body.IDs)
		})

	register(s, reg(huma.Operation{OperationID: "mail-session", Method: http.MethodGet, Path: "/mail/accounts/{id}/session",
		Summary: "A mailbox's JMAP session, its URLs pointing at Hearth"}), Member,
		func(ctx context.Context, in *mailAccountPath) (*rawJSONOutput, error) {
			raw, err := s.mail.BrowserSession(ctx, muser(principal(ctx)), in.ID)
			return &rawJSONOutput{ContentType: "application/json", Body: raw}, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-jmap", Method: http.MethodPost, Path: "/mail/accounts/{id}/jmap",
		Summary: "A JMAP request to a mailbox (RFC 8620 3.3), passed on with its sign-in", MaxBodyBytes: 10 << 20}), Member,
		func(ctx context.Context, in *mailJMAPInput) (*rawJSONOutput, error) {
			if !json.Valid(in.RawBody) {
				return nil, fault.New(400, "bad_json", "Not a JMAP request")
			}
			raw, err := s.mail.API(ctx, muser(principal(ctx)), in.ID, in.RawBody)
			if err == nil && s.reads.On() {
				// The messages opened (their bodies answered) are reads of
				// the organisation's audit (O6); parsed only while it is on.
				// A message of a group mailbox is named with the group's
				// account: message ids are only unique within one.
				for _, m := range readaudit.OpenedMessages(raw) {
					ref := strconv.FormatInt(in.ID, 10) + "/"
					if s.mail.InGroupMailbox(ctx, muser(principal(ctx)), in.ID, m.Account) {
						ref += m.Account + "/"
					}
					s.reads.Note(ctx, principal(ctx).User.ID, readaudit.KindMail, ref+m.ID, "", readaudit.Opened)
				}
			}
			return &rawJSONOutput{ContentType: "application/json", Body: raw}, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-upload", Method: http.MethodPost, Path: "/mail/accounts/{id}/upload/{accountId}",
		Summary: "Upload a blob to a mailbox (an attachment)"}), Member,
		func(ctx context.Context, in *mailUploadInput) (*mailBlobOutput, error) {
			// A longer body that does not say so is refused as it is read
			// (jmap.HTTPConn.Upload, imapjmap.Conn.Upload): a streamed body
			// has no limit from the operation's MaxBodyBytes.
			if in.size > jmap.MaxUpload {
				return nil, jmap.ErrUploadSize
			}
			b, err := s.mail.Upload(ctx, muser(principal(ctx)), in.ID, in.AccountID, in.ContentType, in.body)
			return &mailBlobOutput{Body: b}, err
		})

	register(s, withBytes("The blob, with its own media type", []string{"application/octet-stream"}, reg(huma.Operation{OperationID: "mail-download", Method: http.MethodGet, Path: "/mail/accounts/{id}/download/{accountId}/{blobId}",
		Summary: "Download a blob of a mailbox (an attachment, an inline picture)"})), Member,
		func(ctx context.Context, in *mailDownloadInput) (*huma.StreamResponse, error) {
			rc, typ, err := s.mail.Download(ctx, muser(principal(ctx)), in.ID, in.AccountID, in.BlobID)
			if err != nil {
				return nil, err
			}
			action := readaudit.Downloaded
			if in.Inline {
				action = readaudit.Opened
			}
			s.reads.Note(ctx, principal(ctx).User.ID, readaudit.KindMail, strconv.FormatInt(in.ID, 10)+"/"+in.BlobID, in.Name, action)
			if in.Type != "" {
				typ = in.Type
			}
			if typ == "" {
				typ = "application/octet-stream"
			}
			kind := "attachment"
			if in.Inline {
				kind = "inline"
			}
			name := in.Name
			if name == "" {
				name = "attachment"
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer rc.Close()
				hctx.SetHeader("Content-Type", typ)
				hctx.SetHeader("Content-Disposition", contentDisposition(kind, name))
				// A mail's part is someone's and from someone else: never in
				// a shared cache, and never run as a page of this site.
				hctx.SetHeader("Cache-Control", "private, max-age=3600")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; sandbox")
				hctx.SetStatus(http.StatusOK)
				// The length is not known, so only a broken connection tells
				// the browser that a part is missing.
				if _, err := io.Copy(hctx.BodyWriter(), rc); err != nil {
					panic(http.ErrAbortHandler)
				}
			}}, nil
		})

	// Signing in to a Gmail or Microsoft mailbox with the provider's own
	// page: a navigation, not a fetch, so the answers are redirects.
	register(s, reg(huma.Operation{OperationID: "mail-oauth-start", Method: http.MethodGet, Path: "/mail/oauth/start",
		Summary: "Start signing in to a Gmail or Microsoft mailbox with the provider's own page", DefaultStatus: 302}), Member,
		func(ctx context.Context, in *mailOAuthStartInput) (*redirectOutput, error) {
			to, err := s.mail.StartOAuth(ctx, muser(principal(ctx)), in.Address, in.Provider, in.Fresh)
			if err != nil {
				return &redirectOutput{Status: 302, Location: "/mail?connectError=" + url.QueryEscape(errMessage(err))}, nil
			}
			return &redirectOutput{Status: 302, Location: to}, nil
		})

	register(s, reg(huma.Operation{OperationID: "mail-oauth-callback", Method: http.MethodGet, Path: "/mail/oauth/callback",
		Summary: "Where Google or Microsoft sends the browser back after signing in", DefaultStatus: 302}), Member,
		func(ctx context.Context, in *mailOAuthCallbackInput) (*redirectOutput, error) {
			if in.Error != "" {
				msg := in.Description
				if msg == "" {
					msg = "The mail server did not sign you in (" + in.Error + ")"
				}
				return &redirectOutput{Status: 302, Location: "/mail?connectError=" + url.QueryEscape(msg)}, nil
			}
			a, err := s.mail.FinishOAuth(ctx, muser(principal(ctx)), in.State, in.Code)
			if err != nil {
				return &redirectOutput{Status: 302, Location: "/mail?connectError=" + url.QueryEscape(errMessage(err))}, nil
			}
			return &redirectOutput{Status: 302, Location: "/mail?account=" + a.Ref()}, nil
		})

	register(s, reg(huma.Operation{OperationID: "mail-view", Method: http.MethodPut, Path: "/mail/prefs/view",
		Summary: "Remember the view to open first", DefaultStatus: 204}), Member,
		func(ctx context.Context, in *mailViewInput) (*empty, error) {
			return &empty{}, s.mail.SetView(ctx, muser(principal(ctx)), in.Body.View)
		})

	semantic := func(ctx context.Context, u mailapp.User) (*mailSemanticOutput, error) {
		out := &mailSemanticOutput{}
		out.Body.Available = s.mail.Index() != nil
		prefs, err := s.mail.Prefs(ctx, u)
		if err != nil {
			return nil, err
		}
		out.Body.Enabled = prefs.Semantic
		if out.Body.Available && prefs.Semantic {
			st, err := s.mail.Index().Status(ctx, u.ID)
			if err != nil {
				out.Body.Error = toAPI(ctx, s.log, err).Error()
			} else {
				out.Body.Status = &st
			}
		}
		return out, nil
	}
	register(s, reg(huma.Operation{OperationID: "mail-semantic", Method: http.MethodGet, Path: "/mail/semantic",
		Summary: "Search by meaning: offered, switched on, and how far indexing is"}), Member,
		func(ctx context.Context, _ *empty) (*mailSemanticOutput, error) {
			return semantic(ctx, muser(principal(ctx)))
		})

	register(s, reg(huma.Operation{OperationID: "mail-semantic-set", Method: http.MethodPut, Path: "/mail/semantic",
		Summary: "Switch search by meaning on (your mail is indexed) or off (its vectors deleted)"}), Member,
		func(ctx context.Context, in *mailSemanticInput) (*mailSemanticOutput, error) {
			u := muser(principal(ctx))
			if err := s.mail.SetSemantic(ctx, u, in.Body.Enabled); err != nil {
				return nil, err
			}
			return semantic(ctx, u)
		})

	register(s, reg(huma.Operation{OperationID: "mail-semantic-search", Method: http.MethodGet, Path: "/mail/semantic/search",
		Summary: "Mail found by meaning"}), Member,
		func(ctx context.Context, in *mailMeaningInput) (*mailHitsOutput, error) {
			out := &mailHitsOutput{Body: struct {
				Results []mailsrc.Hit `json:"results"`
			}{Results: []mailsrc.Hit{}}}
			if s.mail.Index() == nil {
				return out, index.ErrMeaningOff
			}
			hits, err := s.mail.Index().Search(ctx, principal(ctx).User.ID, in.Q, accountIDs(in.Accounts), in.Limit)
			out.Body.Results = orEmpty(hits)
			return out, meaningErr(err)
		})

	register(s, reg(huma.Operation{OperationID: "mail-semantic-similar", Method: http.MethodGet, Path: "/mail/semantic/similar",
		Summary: "Mail like one message, by its meaning"}), Member,
		func(ctx context.Context, in *mailSimilarInput) (*mailHitsOutput, error) {
			out := &mailHitsOutput{Body: struct {
				Results []mailsrc.Hit `json:"results"`
			}{Results: []mailsrc.Hit{}}}
			if s.mail.Index() == nil {
				return out, index.ErrMeaningOff
			}
			hits, err := s.mail.Index().Similar(ctx, principal(ctx).User.ID, in.Account, in.EmailID, accountIDs(in.Accounts), in.Limit)
			out.Body.Results = orEmpty(hits)
			return out, meaningErr(err)
		})

	register(s, reg(huma.Operation{OperationID: "mail-timed", Method: http.MethodGet, Path: "/mail/accounts/{id}/timed",
		Summary: "A mailbox's waiting snoozes, reminders and scheduled sends"}), Member,
		func(ctx context.Context, in *mailAccountPath) (*mailTimedOutput, error) {
			list, err := s.mail.Timed(ctx, muser(principal(ctx)), in.ID)
			out := &mailTimedOutput{}
			out.Body.Timed = list
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-snooze", Method: http.MethodPost, Path: "/mail/accounts/{id}/snooze",
		Summary: "Bring a snoozed conversation back at a time"}), Member,
		func(ctx context.Context, in *mailSnoozeInput) (*mailKeyOutput, error) {
			key, err := s.mail.Snooze(ctx, muser(principal(ctx)), in.ID, in.Body.EmailIDs, in.Body.SnoozedID, in.Body.Until, in.Body.Subject)
			out := &mailKeyOutput{}
			out.Body.Key = key
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-remind", Method: http.MethodPost, Path: "/mail/accounts/{id}/remind",
		Summary: "Bring a sent message back if nobody answered by a time"}), Member,
		func(ctx context.Context, in *mailRemindInput) (*mailKeyOutput, error) {
			key, err := s.mail.Remind(ctx, muser(principal(ctx)), in.ID, in.Body.EmailID, in.Body.MessageID, in.Body.At, in.Body.Subject)
			out := &mailKeyOutput{}
			out.Body.Key = key
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-send-later", Method: http.MethodPost, Path: "/mail/accounts/{id}/send-later",
		Summary: "Send a message waiting in Scheduled at a time"}), Member,
		func(ctx context.Context, in *mailSendLaterInput) (*mailKeyOutput, error) {
			b := in.Body
			key, err := s.mail.SendLater(ctx, muser(principal(ctx)), in.ID, b.EmailID, b.IdentityID, b.At, b.RemindAt, b.Subject)
			out := &mailKeyOutput{}
			out.Body.Key = key
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-timed-cancel", Method: http.MethodDelete, Path: "/mail/accounts/{id}/timed/{kind}/{key}",
		Summary: "Cancel a snooze, reminder or scheduled send"}), Member,
		func(ctx context.Context, in *mailTimedPath) (*mailDoneOutput, error) {
			done, err := s.mail.CancelTimed(ctx, muser(principal(ctx)), in.ID, in.Kind, in.Key)
			out := &mailDoneOutput{}
			out.Body.Done = done
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-timed-run", Method: http.MethodPost, Path: "/mail/accounts/{id}/timed/{kind}/{key}/run",
		Summary: "Do a snooze, reminder or scheduled send now (Unsnooze)"}), Member,
		func(ctx context.Context, in *mailTimedPath) (*mailDoneOutput, error) {
			done, err := s.mail.RunTimedNow(ctx, muser(principal(ctx)), in.ID, in.Kind, in.Key)
			out := &mailDoneOutput{}
			out.Body.Done = done
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-event-hints", Method: http.MethodPost, Path: "/mail/event-hints",
		Summary: "Whether a message's suggested events are in your calendar already, and its meeting link"}), Member,
		func(ctx context.Context, in *mailHintsInput) (*mailHintsOutput, error) {
			if err := s.switches.Refuse(ctx, "calendar"); err != nil {
				return nil, err
			}
			r, err := s.mail.CheckHints(ctx, muser(principal(ctx)), in.Body.Hints, in.Body.Text)
			return &mailHintsOutput{Body: r}, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-invitation", Method: http.MethodPost, Path: "/mail/accounts/{id}/invitation",
		Summary: "An invitation in a message, against your calendar"}), Member,
		func(ctx context.Context, in *mailBlobInput) (*mailInvitationOutput, error) {
			if err := s.switches.Refuse(ctx, "calendar"); err != nil {
				return nil, err
			}
			inv, err := s.mail.InspectInvitation(ctx, muser(principal(ctx)), in.ID, in.Body.BlobID)
			return &mailInvitationOutput{Body: inv}, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-invitation-respond", Method: http.MethodPost, Path: "/mail/accounts/{id}/invitation/respond",
		Summary: "Accept, tentatively accept or decline: into your calendar, the answer mailed to the organiser"}), Member,
		func(ctx context.Context, in *mailRespondInput) (*mailAnsweredOutput, error) {
			if err := s.switches.Refuse(ctx, "calendar"); err != nil {
				return nil, err
			}
			a, err := s.mail.RespondInvitation(ctx, muser(principal(ctx)), in.ID, in.Body.BlobID, in.Body.Answer, in.Body.Calendar)
			return &mailAnsweredOutput{Body: a}, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-invitation-cancel", Method: http.MethodPost, Path: "/mail/accounts/{id}/invitation/cancel",
		Summary: "Apply a cancellation to your calendar"}), Member,
		func(ctx context.Context, in *mailBlobInput) (*mailResultOutput, error) {
			if err := s.switches.Refuse(ctx, "calendar"); err != nil {
				return nil, err
			}
			r, err := s.mail.CancelInvitation(ctx, muser(principal(ctx)), in.ID, in.Body.BlobID)
			out := &mailResultOutput{}
			out.Body.Result = r
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-invitation-reply", Method: http.MethodPost, Path: "/mail/accounts/{id}/invitation/reply",
		Summary: "Record an attendee's answer on an event you organise"}), Member,
		func(ctx context.Context, in *mailBlobInput) (*mailResultOutput, error) {
			if err := s.switches.Refuse(ctx, "calendar"); err != nil {
				return nil, err
			}
			r, err := s.mail.ApplyReply(ctx, muser(principal(ctx)), in.ID, in.Body.BlobID)
			out := &mailResultOutput{}
			out.Body.Result = r
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-contacts", Method: http.MethodGet, Path: "/mail/contacts",
		Summary: "Recipients from the directory, your contacts and your Other contacts"}), Member,
		func(ctx context.Context, in *mailContactsInput) (*mailContactsOutput, error) {
			list, err := s.mail.SearchContacts(ctx, muser(principal(ctx)), in.Q, in.Limit)
			out := &mailContactsOutput{}
			out.Body.Contacts = list
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-contacts-known", Method: http.MethodGet, Path: "/mail/contacts/known",
		Summary: "Which of these addresses are in your contacts"}), Member,
		func(ctx context.Context, in *mailKnownInput) (*mailKnownOutput, error) {
			known, err := s.mail.KnownSenders(ctx, muser(principal(ctx)), strings.Split(in.Emails, ","))
			out := &mailKnownOutput{}
			out.Body.Known = known
			return out, err
		})

	others := func(ctx context.Context, u mailapp.User) (*mailOthersOutput, error) {
		on, list, err := s.mail.OtherContacts(ctx, u)
		out := &mailOthersOutput{}
		out.Body.Enabled, out.Body.Contacts = on, orEmpty(list)
		return out, err
	}
	register(s, reg(huma.Operation{OperationID: "mail-other-contacts", Method: http.MethodGet, Path: "/mail/other-contacts",
		Summary: "People you wrote to who are not in your contacts, and whether they are kept"}), Member,
		func(ctx context.Context, _ *empty) (*mailOthersOutput, error) {
			return others(ctx, muser(principal(ctx)))
		})

	register(s, reg(huma.Operation{OperationID: "mail-other-contacts-set", Method: http.MethodPut, Path: "/mail/other-contacts",
		Summary: "Keep people you write to as Other contacts, or stop (they are deleted)"}), Member,
		func(ctx context.Context, in *mailSemanticInput) (*mailOthersOutput, error) {
			u := muser(principal(ctx))
			if err := s.mail.SetOtherContacts(ctx, u, in.Body.Enabled); err != nil {
				return nil, err
			}
			return others(ctx, u)
		})

	register(s, reg(huma.Operation{OperationID: "mail-other-contact-delete", Method: http.MethodDelete, Path: "/mail/other-contacts/{email}",
		Summary: "Forget one of your Other contacts", DefaultStatus: 204}), Member,
		func(ctx context.Context, in *mailOtherDeleteInput) (*empty, error) {
			return &empty{}, s.mail.DeleteOtherContact(ctx, muser(principal(ctx)), in.Email)
		})

	register(s, reg(huma.Operation{OperationID: "mail-invitations", Method: http.MethodGet, Path: "/mail/prefs/invitations",
		Summary: "Which invitations that arrive by mail go into your calendar"}), Member,
		func(ctx context.Context, _ *empty) (*mailInvitationsOutput, error) {
			p, err := s.mail.Prefs(ctx, muser(principal(ctx)))
			out := &mailInvitationsOutput{}
			out.Body.Invitations = p.Invitations
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-invitations-set", Method: http.MethodPut, Path: "/mail/prefs/invitations",
		Summary: "Choose which invitations that arrive by mail go into your calendar"}), Member,
		func(ctx context.Context, in *mailInvitationsInput) (*mailInvitationsOutput, error) {
			if err := s.mail.SetInvitations(ctx, muser(principal(ctx)), in.Body.Invitations); err != nil {
				return nil, err
			}
			return &mailInvitationsOutput{Body: in.Body}, nil
		})

	register(s, reg(huma.Operation{OperationID: "mail-contact-save", Method: http.MethodPut, Path: "/mail/contacts",
		Summary: "Save a sender to your contacts, or fill in their card"}), Member,
		func(ctx context.Context, in *mailSaveContactInput) (*mailResultOutput, error) {
			if err := s.switches.Refuse(ctx, "contacts"); err != nil {
				return nil, err
			}
			r, err := s.mail.SaveContact(ctx, muser(principal(ctx)), in.Body)
			out := &mailResultOutput{}
			out.Body.Result = r
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-attach-file", Method: http.MethodPost, Path: "/mail/accounts/{id}/attach-file",
		Summary: "Attach a file from Files (copied on the server)"}), Member,
		func(ctx context.Context, in *mailPathInput) (*mailAttachedOutput, error) {
			a, err := s.mail.AttachFile(ctx, muser(principal(ctx)), in.ID, in.Body.Shared, in.Body.Path)
			return &mailAttachedOutput{Body: a}, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-share-link", Method: http.MethodPost, Path: "/mail/share-link",
		Summary: "A read-only link to a file, to send instead of attaching it"}), Member,
		func(ctx context.Context, in *mailLinkInput) (*mailLinkOutput, error) {
			l, err := s.mail.ShareLink(ctx, muser(principal(ctx)), in.Body.Path)
			return &mailLinkOutput{Body: l}, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-upload-target", Method: http.MethodPost, Path: "/mail/upload-target",
		Summary: "Where to upload a large file that goes out as a link"}), Member,
		func(ctx context.Context, in *mailUploadTargetInput) (*mailPathOutput, error) {
			p, err := s.mail.UploadTarget(ctx, muser(principal(ctx)), in.Body.Name)
			out := &mailPathOutput{}
			out.Body.Path = p
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-save-to-files", Method: http.MethodPost, Path: "/mail/accounts/{id}/save-to-files",
		Summary: "Save an attachment into Files (copied on the server)"}), Member,
		func(ctx context.Context, in *mailSaveInput) (*mailPathOutput, error) {
			p, err := s.mail.SaveAttachment(ctx, muser(principal(ctx)), in.ID, in.Body.Shared, in.Body.BlobID, in.Body.Name, in.Body.Folder)
			out := &mailPathOutput{}
			out.Body.Path = p
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-unsubscribe", Method: http.MethodPost, Path: "/mail/unsubscribe",
		Summary: "Leave a mailing list with its one-click link (RFC 8058)", DefaultStatus: 204}), Member,
		func(ctx context.Context, in *mailUnsubscribeInput) (*empty, error) {
			return &empty{}, s.mail.OneClickUnsubscribe(ctx, in.Body.URL)
		})

	register(s, reg(huma.Operation{OperationID: "mail-search", Method: http.MethodGet, Path: "/mail/search",
		Summary: "Mail in every mailbox, by words and by meaning (the top bar's search)"}), Member,
		func(ctx context.Context, in *mailSearchInput) (*mailSearchOutput, error) {
			at, err := searchpage.At(in.Cursor)
			if err != nil {
				return nil, err
			}
			// A cursor is only ever a paged search's.
			list, end, more, err := s.mail.SearchMailPage(ctx, muser(principal(ctx)), in.Q, in.Limit, at, in.Paged || in.Cursor != "")
			out := &mailSearchOutput{}
			out.Body.Results, out.Body.Next = list, searchpage.Next(end, more)
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-important", Method: http.MethodGet, Path: "/mail/important",
		Summary: "Unread and starred conversations in every inbox, newest first (the dashboard)"}), Member,
		func(ctx context.Context, in *mailImportantInput) (*mailSearchOutput, error) {
			list, err := s.mail.Important(ctx, muser(principal(ctx)), in.Limit)
			out := &mailSearchOutput{}
			out.Body.Results = list
			return out, err
		})
}

type mailImportantInput struct {
	Limit int `query:"limit" minimum:"1" maximum:"20" default:"6"`
}

func orEmpty[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}

// meaningErr words the indexer's refusals for people.
func meaningErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, index.ErrMeaningOff), errors.Is(err, index.ErrNotIndexed):
		return err
	case errors.Is(err, mailsrc.ErrNotOn):
		return fault.New(409, "semantic_not_on", "Switch the search of your mail on in Settings, Search first")
	case errors.Is(err, embed.ErrModel), errors.Is(err, vectors.ErrVectors):
		return fault.New(503, "semantic_down", "Search by meaning is not working right now")
	}
	return err
}

// errMessage is what a person may read of an error.
func errMessage(err error) string {
	if f, ok := fault.As(err); ok {
		return f.Message
	}
	return "Something went wrong"
}
