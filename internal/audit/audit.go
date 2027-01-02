// Package audit records sign-ins, admin actions and security changes in
// the append-only audit_log table (migration 00002).
//
// An entry is written with the same transaction as the change it describes,
// so a change never commits without its entry nor an entry without its
// change. Failed sign-ins have no change to go with and are written on
// their own. Entries never hold a password, code, token or key.
package audit

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
)

// Actions recorded. Grouped by prefix, which the admin screen filters on.
const (
	SigninOK        = "signin.ok"
	SigninFailed    = "signin.failed"
	SigninThrottled = "signin.throttled"
	SignOut         = "signin.signout"
	// LookBackPassword: a one-time password for an administrator, made on
	// the command line of a copy for looking back (internal/auth,
	// lookback.go).
	LookBackPassword = "signin.look_back_password"
	SecondFactorFail = "signin.second_factor_failed"
	// SigninNotHere: one of the person's own app passwords was sent
	// where it does not open (a mailbox that is no longer theirs, a scope
	// it lacks); refused without counting, written once a day per
	// password and login (internal/auth appPassword).
	SigninNotHere = "signin.app_password_not_here"
	// WebViewFromApp: the native app opened a web screen signed in, with
	// a one-time ticket (internal/auth, webticket.go).
	WebViewFromApp = "signin.web_view_from_app"
	// AppHandoffMade: an app session made a code to sign another app in
	// (Hearth Talk by Hearth; internal/auth, handoff.go);
	// AppFromHandoff: that app signed in with it.
	AppHandoffMade = "signin.app_handoff"
	AppFromHandoff = "signin.app_from_handoff"
	// AppSigninAllowed: a person allowed a native app in on the web page
	// (internal/auth, appsignin.go); AppFromBrowser: that app then signed
	// in with the code it was given.
	AppSigninAllowed  = "signin.app_allowed"
	AppFromBrowser    = "signin.app_from_browser"
	PasswordChanged   = "security.password_changed"
	PasswordConfirmed = "security.password_confirmed"
	TOTPEnabled       = "security.totp_enabled"
	TOTPDisabled      = "security.totp_disabled"
	BackupCodesMade   = "security.backup_codes_generated"
	PasskeyAdded      = "security.passkey_added"
	PasskeyRemoved    = "security.passkey_removed"
	AppPasswordMade   = "security.app_password_created"
	AppPasswordGone   = "security.app_password_revoked"
	SessionRevoked    = "security.session_revoked"
	// Sync devices (docs/sync-api.md section 3): connected through the
	// browser grant, removed (by the person, by itself, or with "sign out
	// everywhere"), and removed because one token was used by two holders
	// (details: the device's name).
	SyncDeviceAdded   = "security.sync_device_added"
	SyncDeviceRemoved = "security.sync_device_removed"
	SyncTokenReused   = "security.sync_token_reused"
	// VirusFound: a virus found by the scan, the upload refused (strict
	// mode) or the owner and admins warned (details: the signature's
	// name); the weekly summary for admins counts these.
	VirusFound = "security.virus_found"
	// VirusIgnored and VirusDeleted: a finding an admin dismissed as a
	// false alarm, or whose file was deleted for good.
	VirusIgnored = "admin.virus_ignored"
	VirusDeleted = "security.virus_deleted"
	UserCreated  = "admin.user_created"
	UserDeleted  = "admin.user_deleted"
	// UserDeletionKept: an account deleted while a retention policy keeps
	// its deleted files; disabled now, removed when the days have passed
	// (details: keptUntil).
	UserDeletionKept  = "admin.user_deletion_kept"
	UserDisabled      = "admin.user_disabled"
	UserEnabled       = "admin.user_enabled"
	UserAdminChanged  = "admin.user_admin_changed"
	UserPasswordReset = "admin.user_password_reset"
	UserTwoFactorOff  = "admin.user_two_factor_reset"
	// UserSigninWaitsCleared: an admin lifted a person's sign-in waits
	// (auth ClearSigninWaits; details: cleared, the counts removed).
	UserSigninWaitsCleared = "admin.user_signin_waits_cleared"

	UserGroupsChanged = "admin.user_groups_changed"
	GroupCreated      = "admin.group_created"
	GroupRenamed      = "admin.group_renamed"
	GroupDeleted      = "admin.group_deleted"
	// GroupAdminChanged: a member made one of a group's admins, or no
	// longer one (details: the username and the new state).
	GroupAdminChanged = "admin.group_admin_changed"
	// Invitations (docs/plans/organisations.md, O1): made, sent again
	// with a new link, revoked (target: the invitation, named by its
	// address), and accepted by the new account (details: who invited).
	InviteCreated  = "admin.invite_created"
	InviteResent   = "admin.invite_resent"
	InviteRevoked  = "admin.invite_revoked"
	InviteAccepted = "signin.invite_accepted"
	// Self-service sign-in (docs/decisions.md, 2026-12-06): a reset link
	// mailed to an account and the password set with one; an account
	// asked for on the sign-in page whose address was confirmed (by the
	// new account, or by nobody while it waits for an admin), approved or
	// declined; accounts an admin added by address alone; the settings.
	ResetSent             = "signin.reset_sent"
	PasswordResetByMail   = "security.password_reset_by_mail"
	SignupConfirmed       = "signin.signup_confirmed"
	SignupWaiting         = "signin.signup_waiting"
	SignupApproved        = "admin.signup_approved"
	SignupDeclined        = "admin.signup_declined"
	UserAddedByEmail      = "admin.user_added_by_email"
	SigninSettingsChanged = "admin.signin_settings_changed"
	// GuestMadeMember: a guest's account became a member's (users
	// member.go), by its person or by an admin or inviter (the actor;
	// details: the username before, the groups joined).
	GuestMadeMember = "security.guest_made_member"
	// PolicyChanged: a security policy saved or removed, for everyone or
	// a group, or the ways that count (details: before and after).
	PolicyChanged = "admin.policy_changed"
	// TwoFactorSetupDue: a sign-in found a two-factor policy's grace
	// period over and stopped at the setup step.
	TwoFactorSetupDue = "security.two_factor_setup_due"
	// MailProvisioningChanged: Administration, Mailboxes saved (details:
	// the fields).
	MailProvisioningChanged = "admin.mail_provisioning_changed"
	// MailReconciled: the reconcile of Hearth's people with Hearth Mail's
	// directory changed something or refused to (details: the counts,
	// "refused").
	MailReconciled = "admin.mail_reconciled"
	// MailLinked: whose a mailbox on the mail server is changed (target:
	// the person; details: the address, and how: "linked" by its address
	// or "adopted" by this Hearth's mark, both the reconcile's; "assigned"
	// or "moved" (with from) by an admin; "unassigned", the person it was
	// taken from as target).
	MailLinked = "admin.mail_linked"
	// MailAdminChanged: Hearth Mail administered from Administration,
	// Mailboxes (internal/mailadmin): a domain, mailbox, group or list
	// added, changed or removed, a password reset (target: the domain or
	// address; details: the operation and what changed, never a password).
	MailAdminChanged = "admin.mail_admin_changed"
	// MailTracked: an admin looked up what happened to the mail from or to
	// an address (target: the address; details: the time looked at and how
	// many messages were shown).
	MailTracked = "admin.mail_tracked"
	// EmailCodeOn: the person chose emailed codes as their second step.
	EmailCodeOn = "security.email_code_enabled"
	// A person's own address, changed with the code mailed to the new
	// one (auth emailchange.go); the addresses in its details are masked.
	EmailChanged = "security.email_changed"
	// The organisation's identity provider (O10a, internal/sso): its
	// settings saved (details: the fields, never the secret); an account
	// linked to a provider's subject (details: how), made at a first
	// sign-in, disabled or enabled again because the provider no longer
	// knows, or again knows, the person; sessions ended by the provider's
	// back-channel logout.
	SSOChanged             = "admin.sso_changed"
	IdentityLinked         = "identity.linked"
	IdentityAccountCreated = "identity.account_created"
	IdentityDisabled       = "identity.disabled_by_provider"
	IdentityEnabled        = "identity.enabled_by_provider"
	SSOLogout              = "signin.sso_logout"
	UserQuotaChanged       = "admin.user_quota_changed"
	// UserPlanChanged: an account's plan set (internal/users SetPlan; by
	// an admin, or by the sign-up hook with no actor; details: the plan).
	UserPlanChanged = "admin.user_plan_changed"
	// A meeting service's settings saved or removed in Administration,
	// Meetings (internal/meetingsettings; details: the settings changed,
	// by name, never a value).
	MeetingSettingsChanged = "admin.meeting_settings_changed"
	MeetingSettingsRemoved = "admin.meeting_settings_removed"
	// An app switched off or on for everybody in Administration, Apps
	// (internal/appswitch; details: the apps that went off with it).
	AppTurnedOff = "admin.app_turned_off"
	AppTurnedOn  = "admin.app_turned_on"
	// Another Hearth server put on, or taken off, the list of connected
	// servers (internal/ocm servers.go).
	ServerConnected    = "admin.server_connected"
	ServerDisconnected = "admin.server_disconnected"
	// KerberosChanged: Kerberos sign-in's settings saved (internal/
	// kerbsignin; details: the fields and the keytab's principals, never
	// its keys).
	KerberosChanged = "admin.kerberos_changed"
	// An account linked to a Kerberos principal, or unlinked (details:
	// the principal and who linked it: admin or self).
	KerberosLinked   = "identity.kerberos_linked"
	KerberosUnlinked = "identity.kerberos_unlinked"
	// The default storage quota and a group's (internal/quota; details:
	// the quota in bytes, -1 for none).
	DefaultQuotaChanged = "admin.default_quota_changed"
	GroupQuotaChanged   = "admin.group_quota_changed"
	// How long meetings may last: the site's, a group's and a person's own
	// (internal/quota meetings.go; details: minutes, -1 for none, -2 for a
	// person's own No limit).
	MeetingLimitChanged      = "admin.meeting_limit_changed"
	GroupMeetingLimitChanged = "admin.group_meeting_limit_changed"
	UserMeetingLimitChanged  = "admin.user_meeting_limit_changed"
	// Administration, Spaces (team folders became spaces in sharing step
	// S5; old entries keep their admin.team_folder_* actions).
	SpaceQuotaChanged = "admin.space_quota_changed"
	SpaceManagerAdded = "admin.space_manager_added"
	SpaceDeleted      = "admin.space_deleted"
	// A space, its wiki or a page published to the web as a public link,
	// and such a link taken down (internal/spaces publish.go; target: the
	// space or the page; details: what it shows, password, end).
	// CommentApproved and CommentRejected: a held comment under a Spaces
	// page reviewed by one of its managers or an admin (details: the
	// comment's id, never its text); ModerationChanged: the admins'
	// comment moderation settings.
	CommentApproved   = "content.comment_approved"
	CommentRejected   = "content.comment_rejected"
	ModerationChanged = "admin.comment_moderation_changed"
	WebPublished      = "security.web_published"
	WebUnpublished    = "security.web_unpublished"
	MountCreated      = "admin.mount_created"
	MountChanged      = "admin.mount_changed"
	MountDeleted      = "admin.mount_deleted"
	// The audit itself (O6, internal/readaudit): how long entries are
	// kept changed (details: before and after), entries older than that
	// deleted by the timed job (details: how many of each), an export
	// made (details: what, the dates and the format).
	AuditKeepChanged = "admin.audit_keep_changed"
	AuditPruned      = "admin.audit_pruned"
	AuditExported    = "admin.audit_exported"
	// AuditVerified: an admin checked the log's hash chain (details:
	// whether it held, entries checked, faults found).
	AuditVerified = "admin.audit_verified"
	// LegalHoldOn and LegalHoldOff: a legal hold put on a person (or its
	// reason changed; details: the reason) and released (O7).
	LegalHoldOn  = "admin.legal_hold_on"
	LegalHoldOff = "admin.legal_hold_off"
	// DevicesWiped: every session, sync device and app password of a
	// person ended, the apps told to wipe (O9; details: how many).
	DevicesWiped = "security.devices_wiped"
	// SCIMChanged: provisioning switched on or off, or a new token made
	// (O10, internal/scim; details: which, never the token).
	SCIMChanged = "admin.scim_changed"
)

// Passwords (internal/passwords): a vault account made for a member, the
// vault opened with Hearth's sign-in (the sealed user key handed to the
// browser), "Unlock with Hearth's sign-in" turned on or off, and its
// "Require two-factor" turned on or off.
const (
	PasswordsAccountMade  = "security.passwords_account_created"
	PasswordsUnlock       = "security.passwords_unlock"
	PasswordsSigninOn     = "security.passwords_signin_unlock_on"
	PasswordsSigninOff    = "security.passwords_signin_unlock_off"
	PasswordsTwoFactorOn  = "security.passwords_unlock_two_factor_on"
	PasswordsTwoFactorOff = "security.passwords_unlock_two_factor_off"
)

// Talk (internal/talk): a person's Talk keys made, the sealed copy of their
// unlock key released to a session (the server could open their messages
// then; docs/talk-format.md), and "Require two-factor to open messages"
// turned on or off.
const (
	TalkKeysMade = "security.talk_keys_created"
	TalkUnlock   = "security.talk_unlock"
	// TalkPasskeyWrap: a passkey with PRF can now open the person's
	// messages on its own.
	TalkPasskeyWrap  = "security.talk_passkey_wrap"
	TalkTwoFactorOn  = "security.talk_unlock_two_factor_on"
	TalkTwoFactorOff = "security.talk_unlock_two_factor_off"
	// TalkCopilotOn and Off: the Copilot let into a room or sent out of
	// it (the target is the room); while on, members' devices may hand it
	// the room's recent messages.
	TalkCopilotOn  = "talk.copilot_on"
	TalkCopilotOff = "talk.copilot_off"
	// TalkRoomCopy: an open conversation's sealed copy of its keys given
	// to someone who joined it by themselves (the target is the room).
	TalkRoomCopy = "talk.room_copy"
)

// Talk's bots (internal/talkbots): a bot made, changed or deleted, its
// secret made anew, an outgoing bot put into or taken out of a room by
// its owner, and a post or delivery that failed (with why, never the
// bot's address or a message). The target is the bot.
const (
	TalkBotMade     = "talk.bot_created"
	TalkBotChanged  = "talk.bot_changed"
	TalkBotDeleted  = "talk.bot_deleted"
	TalkBotSecret   = "talk.bot_secret_new"
	TalkBotRoomIn   = "talk.bot_room_added"
	TalkBotRoomOut  = "talk.bot_room_removed"
	TalkBotPostFail = "talk.bot_post_failed"
)

// TalkDialInSet: an admin set Talk's phone dial-in (Administration >
// Talk): details the numbers and the provider's addresses, emptied when
// it was turned off.
const TalkDialInSet = "talk.dialin_set"

// Hearth Mail's admin console through Hearth (internal/mailconsole): an
// admin let through the console's gate (the browser's gate cookie made;
// details: none), and an admin signed in to the console as the mail
// server's admin account (details: the account and the assertion's id,
// which the mail server's log names too).
const (
	MailConsoleOpened = "admin.mail_console_opened"
	MailConsoleSignin = "admin.mail_console_signin"
)

// AppLinkMade: a link to one of the apps' own builds made on the server
// (hearth releases link; details: app, platform, version, build and when
// it ends, never the link or its token).
const AppLinkMade = "admin.app_link_created"

// TalkRoomTarget names a Talk room as a target (by id only: a room's
// name is the members' words).
func TalkRoomTarget(id int64) Target {
	return Target{Type: "talk_room", ID: id}
}

// Actor is who did it; zero for nobody known (a failed sign-in).
type Actor struct {
	ID   int64
	Name string
}

// Target is what it was done to.
type Target struct {
	Type string
	ID   int64
	Name string
}

// UserTarget names an account as a target.
func UserTarget(id int64, username string) Target {
	return Target{Type: "user", ID: id, Name: username}
}

// Origin is where the request came from; internal/httpapi puts it into
// every request's context.
type Origin struct {
	IP        string
	UserAgent string
}

type originKey struct{}

// WithOrigin returns ctx carrying o.
func WithOrigin(ctx context.Context, o Origin) context.Context {
	return context.WithValue(ctx, originKey{}, o)
}

// OriginOf is the request's origin, empty outside a request (a command).
func OriginOf(ctx context.Context) Origin {
	o, _ := ctx.Value(originKey{}).(Origin)
	return o
}

// Record writes one entry through q (the change's transaction).
func Record(ctx context.Context, q *store.Queries, actor Actor, action string, target Target, details map[string]any) error {
	raw := []byte("{}")
	if len(details) > 0 {
		var err error
		if raw, err = json.Marshal(details); err != nil {
			return err
		}
	}
	o := OriginOf(ctx)
	var actorID *int64
	if actor.ID != 0 {
		actorID = &actor.ID
	}
	targetID := ""
	if target.ID != 0 {
		targetID = strconv.FormatInt(target.ID, 10)
	}
	ua := o.UserAgent
	if len(ua) > 256 {
		ua = ua[:256]
	}
	return q.InsertAudit(ctx, store.InsertAuditParams{
		ActorID: actorID, ActorName: actor.Name, Action: action, TargetType: target.Type, TargetID: targetID,
		TargetName: storable(target.Name), Ip: o.IP, UserAgent: storable(ua), Details: raw,
	})
}

// storable is text the client chose (a name typed, its browser's name for
// itself) without the bytes Postgres refuses in text: an entry is never
// lost for them. A cut may have left half a character at the end.
func storable(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "")
}

// Entry is one entry as the admin screen shows it.
type Entry struct {
	ID         int64          `json:"id"`
	At         time.Time      `json:"at"`
	ActorID    int64          `json:"actorId,omitempty"`
	ActorName  string         `json:"actorName"`
	Action     string         `json:"action"`
	TargetType string         `json:"targetType"`
	TargetName string         `json:"targetName"`
	IP         string         `json:"ip"`
	UserAgent  string         `json:"userAgent"`
	Details    map[string]any `json:"details"`
}

// Query is which entries to list: those older than Before (0: from the
// newest), or a page of them (Offset); of actions starting with Prefix, and
// with Words in who, what, on what or from where, when given.
type Query struct {
	Before        int64
	Prefix, Words string
	Offset, Limit int32
}

// List returns entries newest first, and how many there are in all.
func List(ctx context.Context, q *store.Queries, in Query) ([]Entry, int64, error) {
	words := strings.TrimSpace(in.Words)
	rows, err := q.ListAudit(ctx, store.ListAuditParams{BeforeID: in.Before, ActionPrefix: in.Prefix, Words: words, Off: in.Offset, Lim: in.Limit})
	if err != nil {
		return nil, 0, err
	}
	total, err := q.CountAudit(ctx, store.CountAuditParams{ActionPrefix: in.Prefix, Words: words})
	if err != nil {
		return nil, 0, err
	}
	out := make([]Entry, 0, len(rows))
	for _, r := range rows {
		e := Entry{ID: r.ID, At: r.At, ActorName: r.ActorName, Action: r.Action, TargetType: r.TargetType,
			TargetName: r.TargetName, IP: r.Ip, UserAgent: r.UserAgent}
		if r.ActorID != nil {
			e.ActorID = *r.ActorID
		}
		_ = json.Unmarshal(r.Details, &e.Details)
		out = append(out, e)
	}
	return out, total, nil
}
