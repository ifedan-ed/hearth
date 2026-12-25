package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/mailadmin"
	"hearth/internal/mailprov"
)

// Administration, Mailboxes (internal/mailadmin): Hearth Mail's domains,
// mailboxes, groups and lists, read and written live on the mail server
// through its management API. Reading is an admin's; every change needs
// a fresh confirmation and is audited.

type mailOverviewOutput struct{ Body mailadmin.HostedOverview }

type mailDomainPath struct {
	ID string `path:"id" maxLength:"64"`
}

type mailDomainAddInput struct {
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"253"`
	}
}

type mailDomainOutput struct{ Body mailadmin.HostedDomain }

type mailDomainRemoveInput struct {
	ID string `path:"id" maxLength:"64"`
	// Confirm: what the admin was shown about the domain's DNS records
	// (HostedRecords.confirm); refused when that changed since.
	Confirm string `query:"confirm" maxLength:"128"`
}

type mailDomainEnableInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		Enabled bool `json:"enabled"`
	}
}

type mailDomainDNSInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		// Provider: the DNS provider account that publishes the domain's
		// records; empty for records added by hand.
		Provider string `json:"provider" maxLength:"64"`
	}
}

type mailDNSProviderInput struct{ Body mailadmin.NewDNSProvider }

type mailDNSProviderOutput struct{ Body mailadmin.DNSProvider }

type mailRecordsOutput struct{ Body mailadmin.HostedRecords }

type mailContentsOutput struct{ Body mailadmin.HostedContents }

type mailNewMailboxInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body mailadmin.NewHostedMailbox
}

type mailMailboxOutput struct{ Body mailadmin.HostedMailbox }

type mailAccountChangeInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body mailadmin.HostedAccountChange
}

// mailOwnerInput names the person a mailbox goes to.
type mailOwnerInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		UserID int64 `json:"userId" minimum:"1"`
	}
}

type mailOwnerOutput struct{ Body mailprov.Assignment }

type mailPasswordInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		Password string `json:"password" minLength:"8" maxLength:"256"`
	}
}

type mailRenameInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		// Name is the new address's local part.
		Name string `json:"name" maxLength:"64"`
	}
}

type mailRenameOutput struct {
	Body struct {
		Address string `json:"address"`
	}
}

type mailNewGroupInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body mailadmin.NewHostedGroup
}

type mailGroupOutput struct{ Body mailadmin.HostedGroup }

type mailMembersOutput struct {
	Body struct {
		Members []mailadmin.HostedMember `json:"members"`
	}
}

type mailMembersInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		Members []string `json:"members" maxItems:"5000"`
	}
}

type mailNewListInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body mailadmin.NewHostedList
}

type mailListOutput struct{ Body mailadmin.HostedList }

type mailLimitsOutput struct{ Body mailadmin.MailLimits }

// The ranges are checked by mailadmin (checkLimits), whose refusals name
// the field in plain words.
type mailLimitsInput struct{ Body mailadmin.MailLimitsChange }

type mailOutgoingOutput struct{ Body mailadmin.MailOutgoing }

type mailOutgoingInput struct{ Body mailadmin.MailOutgoingChange }

type mailRelayTestInput struct{ Body mailadmin.MailRelayServer }

type mailRelayTestOutput struct{ Body mailadmin.MailRelayTest }

type mailListChangeInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body mailadmin.HostedListChange
}

func (s *Server) registerMailAdmin() {
	tags := []string{"Administration"}
	op := func(id, method, path, summary string) huma.Operation {
		o := huma.Operation{OperationID: id, Method: method, Path: path, Tags: tags, Summary: summary}
		if method == http.MethodPost {
			o.DefaultStatus = http.StatusCreated
		}
		return o
	}
	m := s.mailadmin

	// Domains.
	register(s, op("admin-mail-overview", http.MethodGet, "/admin/mail/domains", "Hearth Mail's domains, with their DKIM and DNS state"), Admin,
		func(ctx context.Context, _ *empty) (*mailOverviewOutput, error) {
			o, err := m.Overview(ctx)
			return &mailOverviewOutput{Body: o}, err
		})
	register(s, op("admin-mail-domain-add", http.MethodPost, "/admin/mail/domains", "Add a domain to Hearth Mail"), AdminFresh,
		func(ctx context.Context, in *mailDomainAddInput) (*mailDomainOutput, error) {
			d, err := m.AddDomain(ctx, actor(principal(ctx)), in.Body.Name)
			return &mailDomainOutput{Body: d}, err
		})
	register(s, op("admin-mail-domain-enable", http.MethodPut, "/admin/mail/domains/{id}/enabled", "Switch a domain on or off"), AdminFresh,
		func(ctx context.Context, in *mailDomainEnableInput) (*empty, error) {
			return &empty{}, m.SetDomainEnabled(ctx, actor(principal(ctx)), in.ID, in.Body.Enabled)
		})
	register(s, op("admin-mail-domain-dns", http.MethodPut, "/admin/mail/domains/{id}/dns", "Publish a domain's DNS records through a provider, or by hand"), AdminFresh,
		func(ctx context.Context, in *mailDomainDNSInput) (*empty, error) {
			return &empty{}, m.SetDomainDNS(ctx, actor(principal(ctx)), in.ID, in.Body.Provider)
		})
	// DNS providers. The token goes in and never comes out: no route
	// here answers it.
	register(s, op("admin-mail-dns-provider-add", http.MethodPost, "/admin/mail/dns-providers", "Connect a DNS provider account for automatic publishing"), AdminFresh,
		func(ctx context.Context, in *mailDNSProviderInput) (*mailDNSProviderOutput, error) {
			p, err := m.AddDNSProvider(ctx, actor(principal(ctx)), in.Body)
			return &mailDNSProviderOutput{Body: p}, err
		})
	register(s, op("admin-mail-dns-provider-remove", http.MethodDelete, "/admin/mail/dns-providers/{id}", "Remove a DNS provider account no domain publishes through"), AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, m.RemoveDNSProvider(ctx, actor(principal(ctx)), in.ID)
		})
	// Removed domains' published records: a failed removal run again, or
	// put away with its records left in the zone.
	// A retry makes nothing: 204, not the 201 of the page's other POSTs.
	retry := op("admin-mail-dns-removal-retry", http.MethodPost, "/admin/mail/dns-removals/{id}/retry", "Run a failed removal of a removed domain's DNS records again")
	retry.DefaultStatus = http.StatusNoContent
	register(s, retry, AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, m.RetryDNSRemoval(ctx, actor(principal(ctx)), in.ID)
		})
	register(s, op("admin-mail-dns-removal-dismiss", http.MethodDelete, "/admin/mail/dns-removals/{id}", "Put away a failed removal, its records left in the zone"), AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, m.DismissDNSRemoval(ctx, actor(principal(ctx)), in.ID)
		})
	register(s, op("admin-mail-domain-remove", http.MethodDelete, "/admin/mail/domains/{id}", "Remove an empty domain"), AdminFresh,
		func(ctx context.Context, in *mailDomainRemoveInput) (*empty, error) {
			return &empty{}, m.RemoveDomain(ctx, actor(principal(ctx)), in.ID, in.Confirm)
		})
	register(s, op("admin-mail-domain-records", http.MethodGet, "/admin/mail/domains/{id}/records", "The DNS records a domain needs"), Admin,
		func(ctx context.Context, in *mailDomainPath) (*mailRecordsOutput, error) {
			r, err := m.DomainRecords(ctx, in.ID)
			return &mailRecordsOutput{Body: r}, err
		})
	register(s, op("admin-mail-domain-contents", http.MethodGet, "/admin/mail/domains/{id}/contents", "A domain's mailboxes, groups and lists"), Admin,
		func(ctx context.Context, in *mailDomainPath) (*mailContentsOutput, error) {
			c, err := m.Contents(ctx, in.ID)
			return &mailContentsOutput{Body: c}, err
		})

	// Mailboxes.
	register(s, op("admin-mail-mailbox-add", http.MethodPost, "/admin/mail/domains/{id}/mailboxes", "Make a mailbox on a domain"), AdminFresh,
		func(ctx context.Context, in *mailNewMailboxInput) (*mailMailboxOutput, error) {
			b, err := m.CreateMailbox(ctx, actor(principal(ctx)), in.ID, in.Body)
			return &mailMailboxOutput{Body: b}, err
		})
	register(s, op("admin-mail-mailbox-change", http.MethodPut, "/admin/mail/mailboxes/{id}", "Change a mailbox's name, quota and aliases"), AdminFresh,
		func(ctx context.Context, in *mailAccountChangeInput) (*empty, error) {
			return &empty{}, m.UpdateMailbox(ctx, actor(principal(ctx)), in.ID, in.Body)
		})
	register(s, op("admin-mail-mailbox-password", http.MethodPut, "/admin/mail/mailboxes/{id}/password", "Give a mailbox a new password"), AdminFresh,
		func(ctx context.Context, in *mailPasswordInput) (*empty, error) {
			return &empty{}, m.SetPassword(ctx, actor(principal(ctx)), in.ID, in.Body.Password)
		})
	register(s, op("admin-mail-mailbox-rename", http.MethodPut, "/admin/mail/mailboxes/{id}/address", "Rename a mailbox; its old address stays as an alias"), AdminFresh,
		func(ctx context.Context, in *mailRenameInput) (*mailRenameOutput, error) {
			out := &mailRenameOutput{}
			var err error
			out.Body.Address, err = m.RenameMailbox(ctx, actor(principal(ctx)), in.ID, in.Body.Name)
			return out, err
		})
	// Whose a mailbox is (internal/mailprov assign.go): no password of
	// the mailbox is asked.
	register(s, op("admin-mail-mailbox-assign", http.MethodPut, "/admin/mail/mailboxes/{id}/owner", "Assign a mailbox to a person, or move it to another"), AdminFresh,
		func(ctx context.Context, in *mailOwnerInput) (*mailOwnerOutput, error) {
			got, err := s.mailprov.Assign(ctx, actor(principal(ctx)), in.ID, in.Body.UserID)
			return &mailOwnerOutput{Body: got}, err
		})
	register(s, op("admin-mail-mailbox-unassign", http.MethodDelete, "/admin/mail/mailboxes/{id}/owner", "Leave a mailbox without a Hearth account"), AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, s.mailprov.Unassign(ctx, actor(principal(ctx)), in.ID)
		})
	register(s, op("admin-mail-mailbox-remove", http.MethodDelete, "/admin/mail/mailboxes/{id}", "Delete a mailbox and its mail"), AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, m.DeleteMailbox(ctx, actor(principal(ctx)), in.ID)
		})

	// Group mailboxes.
	register(s, op("admin-mail-group-add", http.MethodPost, "/admin/mail/domains/{id}/groups", "Make a group mailbox on a domain"), AdminFresh,
		func(ctx context.Context, in *mailNewGroupInput) (*mailGroupOutput, error) {
			g, err := m.CreateGroup(ctx, actor(principal(ctx)), in.ID, in.Body)
			return &mailGroupOutput{Body: g}, err
		})
	register(s, op("admin-mail-group-change", http.MethodPut, "/admin/mail/groups/{id}", "Change a group mailbox's name, quota and aliases"), AdminFresh,
		func(ctx context.Context, in *mailAccountChangeInput) (*empty, error) {
			return &empty{}, m.UpdateGroup(ctx, actor(principal(ctx)), in.ID, in.Body)
		})
	register(s, op("admin-mail-group-members", http.MethodGet, "/admin/mail/groups/{id}/members", "A group mailbox's members"), Admin,
		func(ctx context.Context, in *mailDomainPath) (*mailMembersOutput, error) {
			list, err := m.GroupMembers(ctx, in.ID)
			out := &mailMembersOutput{}
			out.Body.Members = list
			return out, err
		})
	register(s, op("admin-mail-group-members-set", http.MethodPut, "/admin/mail/groups/{id}/members", "Set a group mailbox's members by address"), AdminFresh,
		func(ctx context.Context, in *mailMembersInput) (*empty, error) {
			return &empty{}, m.SetGroupMembers(ctx, actor(principal(ctx)), in.ID, in.Body.Members)
		})
	register(s, op("admin-mail-group-remove", http.MethodDelete, "/admin/mail/groups/{id}", "Delete a group mailbox and its mail"), AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, m.DeleteGroup(ctx, actor(principal(ctx)), in.ID)
		})

	// Mailing lists.
	register(s, op("admin-mail-list-add", http.MethodPost, "/admin/mail/domains/{id}/lists", "Make a mailing list on a domain"), AdminFresh,
		func(ctx context.Context, in *mailNewListInput) (*mailListOutput, error) {
			l, err := m.CreateList(ctx, actor(principal(ctx)), in.ID, in.Body)
			return &mailListOutput{Body: l}, err
		})
	register(s, op("admin-mail-list-change", http.MethodPut, "/admin/mail/lists/{id}", "Change a mailing list's name, aliases and recipients"), AdminFresh,
		func(ctx context.Context, in *mailListChangeInput) (*empty, error) {
			return &empty{}, m.UpdateList(ctx, actor(principal(ctx)), in.ID, in.Body)
		})
	register(s, op("admin-mail-list-remove", http.MethodDelete, "/admin/mail/lists/{id}", "Delete a mailing list"), AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, m.DeleteList(ctx, actor(principal(ctx)), in.ID)
		})

	// Limits: what the mail server lets people send, kept on the server.
	register(s, op("admin-mail-limits", http.MethodGet, "/admin/mail/limits", "Hearth Mail's sending limits"), Admin,
		func(ctx context.Context, _ *empty) (*mailLimitsOutput, error) {
			l, err := m.Limits(ctx)
			return &mailLimitsOutput{Body: l}, err
		})
	register(s, op("admin-mail-limits-set", http.MethodPut, "/admin/mail/limits", "Change Hearth Mail's sending limits"), AdminFresh,
		func(ctx context.Context, in *mailLimitsInput) (*empty, error) {
			return &empty{}, m.SetLimits(ctx, actor(principal(ctx)), in.Body)
		})

	// Outgoing mail: straight to each recipient's server, or through a relay.
	register(s, op("admin-mail-outgoing", http.MethodGet, "/admin/mail/outgoing", "How people's mail leaves Hearth Mail"), Admin,
		func(ctx context.Context, _ *empty) (*mailOutgoingOutput, error) {
			o, err := m.Outgoing(ctx)
			return &mailOutgoingOutput{Body: o}, err
		})
	register(s, op("admin-mail-outgoing-set", http.MethodPut, "/admin/mail/outgoing", "Send people's mail directly or through a relay"), AdminFresh,
		func(ctx context.Context, in *mailOutgoingInput) (*empty, error) {
			return &empty{}, m.SetOutgoing(ctx, actor(principal(ctx)), in.Body)
		})
	register(s, op("admin-mail-outgoing-test", http.MethodPost, "/admin/mail/outgoing/test", "Connect and sign in to a relay, sending nothing"), AdminFresh,
		func(ctx context.Context, in *mailRelayTestInput) (*mailRelayTestOutput, error) {
			r, err := m.TestOutgoing(ctx, in.Body)
			return &mailRelayTestOutput{Body: r}, err
		})
}
