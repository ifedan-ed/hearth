# Sign-in

People sign in to Hearth with a Hearth account, through your
organisation's identity provider, with their computer's Kerberos sign-in,
or any of these. A Hearth account is a username
or email address and a password, with two-factor sign-in and passkeys.

This page covers:

- Hearth's own accounts: wrong passwords, sessions and emailed codes;
- what people can do without you: emailed sign-in codes, forgotten
  passwords and creating accounts;
- the look of the sign-in page;
- connecting an identity provider: OpenID Connect, Microsoft Entra ID or
  SAML 2.0;
- Kerberos sign-in for computers joined to Active Directory, FreeIPA or
  an MIT realm;
- provisioning accounts from your directory with SCIM.

> Note: Hearth is only ever the client of a provider, and only ever a
> Kerberos service. It does not act as an OpenID Connect, SAML or
> Kerberos provider for other systems.

## Signing in with Hearth accounts

Passwords are stored as argon2id hashes and must be at least eight
characters long. People add an authenticator app (TOTP), passkeys and
backup codes under Settings > Two-factor and passkeys, and can sign in
with a passkey alone. Phone and desktop apps that speak WebDAV, CalDAV or
CardDAV use app passwords, one per device, each revocable. An app
password is made for Files and DAV or for Mail: a Mail password signs a
mail program in to Hearth Mail and opens the same person's calendars and
contacts, and never their files.

### How wrong passwords and codes are held back

Hearth never locks an account for good. Wrong tries are held back with
growing waits instead:

- a password: two wrong tries are free, then 1 minute, then 5 minutes,
  then that way of signing in is closed for a day;
- a two-factor code: one wrong try is free, then 1 minute, then a day.

Each account and each kind of secret has its own count. A browser or
phone that signed in before keeps its own, more lenient count, so a
stranger's guesses do not lock the owner out of their usual device. A
wrong app password holds back only that app password: the right one
always signs in, even while an old one on the same phone is waiting.
To lift a person's waits at once, see
[Clearing sign-in waits](users.md#clearing-sign-in-waits).

Every network (an IPv4 address or an IPv6 /64) also has a ceiling across
all accounts: 300 wrong tries in 15 minutes by default
(`SIGNIN_FAILURES_PER_IP`, `SIGNIN_WINDOW_MINUTES`). The answer is the
same whether the account exists or not.

> Note: These counts need the visitor's real address. Set
> `TRUSTED_PROXIES` for your reverse proxy
> ([Installing](install.md#configuring-the-reverse-proxy)).

### Emailed sign-in codes

A member can sign in with a six-digit code sent to their account's email
address instead of their password (Get a code on the password page). The
mail also has a link, Or sign in with this link, which does the same in
the browser where the sign-in began. An authenticator app or a passkey
is still asked after the code. Guests
always sign in this way, from Guest sign in.

To switch members' codes off or on:

1. Go to Administration > Sign-in.
2. Under Accounts, set Emailed sign-in codes for members. The change is
   saved at once.

Switched off, the password page no longer offers Get a code; Forgot
password and Guest sign in stay.

Default: on. A code is never sent to an account without an email
address, a disabled account, or an account whose security policy allows
only your identity provider. The sign-in page answers the same in every
case.

"The mail could not be sent" on that page means that Hearth cannot reach
or sign in to its outgoing mail server, whoever asks. A single mail that
the server refuses is only in Hearth's log ("sign-in code not sent").

### Forgotten passwords

Forgot password on the sign-in page sends a link to the account's email
address. The link works once, for 30 minutes. Using it sets a new
password and signs every other browser out of the account; app passwords
and sync devices keep working. An authenticator app or a passkey is
still asked afterwards.

No link is sent to a guest, a disabled account, an account without an
email address, or an account whose security policy allows only your
identity provider. The page says "Check your mail" in every case.

> Note: Emailed codes, reset links and the links below need outgoing
> mail (`MAIL_SMTP_HOST`). Without it the sign-in page offers none of
> them.

Mail that a signed-out visitor can cause is limited: five such emails an
hour to one account or address, and sixty requests an hour from one
network.

### Letting people create accounts

By default only you create or invite accounts. To let people create
their own from the sign-in page:

1. Go to Administration > Sign-in.
2. Under Accounts, set Creating accounts to Open or Needs approval. The
   choice is saved at once.
3. Optionally type the email domains allowed to create an account in
   Allowed email domains, separated by commas, and select Save domains.
   Empty allows any address.

4. Optionally tick Default groups: every account made from the sign-in
   page joins them. The choice is saved at once. (The list shows when
   you have groups.)

| Setting | What happens |
| --- | --- |
| Off | The sign-in page has no Create account. This is the default. |
| Open | The account works as soon as the person opens the link sent to their address. |
| Needs approval | After that link, the account waits until an administrator approves it. See [Approving new accounts](users.md#approving-new-accounts). |

People give a name, a username, their email address and a password. A
browser that supports passkeys also offers Use a passkey instead: the
passkey is then made on the page the emailed link opens, on whichever
device opens it, and the account has no password.

A new account is a member with no admin rights, in the default groups,
and has the [default quota](users.md#setting-the-default-quota).

Until the account exists, someone who signs in with the password (or
passkey) they chose is told why not: their address is still to be
confirmed, or the account is waiting for an administrator's approval. A
wrong password reads as any wrong password, so the sign-in page tells
nobody whether someone asked for an account.

The emails a signed-out visitor can cause are limited as for Forgotten
passwords above. There is no other limit and no robot check.

The phone and desktop apps show Create account on their sign-in screen
while creating accounts is not Off; it opens this page in the browser.

### Letting guests get a full account

A [guest](users.md#adding-guests) can turn their account into a member's
by themselves when you allow it. It is off by default: once it is on,
anybody a member shares with can become a member.

1. Go to Administration > Sign-in.
2. Under Accounts, turn on Guests can get a full account.

Guests then find Get a full account under Settings > Account. They choose
a username, and a password or a passkey. No email is sent and no
administrator approves it, also when Creating accounts is Off or Needs
approval.

- Allowed email domains apply: a guest with an address in another domain
  is not offered it.
- They join the Default groups.
- It is not offered where a [security policy](security-policies.md) turns
  guests off or makes your organisation's provider the only way to sign
  in.

A guest who uses Create account on the sign-in page, where you allow
that, becomes a member in the same way, with the link sent to their
address.

You can also [make a guest a member yourself](users.md#making-a-guest-a-member).

### Charging for accounts

Hearth has no billing of its own. A server that charges for accounts
can add a sign-up hook to its build: it can refuse a sign-up with its
own message, put a plan on the account, and hear of each new account
(to make a customer at a payment provider, for example). Without one,
every account is allowed and has no plan.

An account's plan is shown in its details under Administration > Users
when it has one, and can be set through the administration API
(`PATCH /api/v1/admin/users/{id}` with `plan`). How to write a hook is
described on the Sign-up hooks page of the Technical reference.

### How long sessions last

A browser session ends after 168 hours unused (`SESSION_IDLE_HOURS`) and
30 days after sign-in at the latest (`SESSION_MAX_DAYS`). The phone and
desktop apps stay signed in while they are used, and end after 180 days
unused (`APP_SESSION_IDLE_DAYS`).

A [security policy](security-policies.md#signing-people-out) can shorten
both limits for browsers.

### Allowing emailed codes

Emailed codes count as a second factor only when you allow them under
Administration > Security, Ways that count, and only when outgoing mail
is set up.

> Note: An emailed code proves only that someone can read the mailbox,
> which is weaker than an authenticator app or a passkey.

## Choosing the look of the sign-in page

Administration > Theming sets what the sign-in page looks like: the
organisation's name, a slogan, the logo, the colour, and one of three
designs (Split, Card or Photo) with its background. The Legal notice and
Privacy policy links appear at the foot of the page when set.

Every design behaves the same. When a provider is switched on, its "Sign
in with" button leads the other ways in.

## Connecting your organisation's identity provider

You connect a provider under Administration > Sign-in. Nothing changes
for anyone until you turn on Sign-in through your organisation and
select Save.

![Administration, Sign-in with an OpenID Connect provider.](../images/admin-signin.png)

Under Provider, choose one of:

- OpenID Connect: Zitadel, Keycloak, Okta, Google Workspace and any other
  standard provider.
- Microsoft Entra ID: a preset with Entra's own rules.
- SAML 2.0: AD FS, Entra ID, Okta, Keycloak, Shibboleth and others.

Button name is the name on the sign-in page, for example "Sign in with
Contoso".

### Configuring OpenID Connect

1. At your provider, register a web application: a confidential client
   using the authorization code flow.
2. Give it Hearth's Redirect URI, shown at the foot of Hearth's page, for
   example `https://hearth.example.org/api/v1/auth/sso/callback`.
3. If the provider supports back-channel logout, register Hearth's
   Back-channel logout URI too
   (`https://hearth.example.org/api/v1/auth/sso/logout`).
4. In Hearth, type the Issuer (the provider's address, whose
   `/.well-known/openid-configuration` must answer), the Client ID and the
   Client secret.
5. Keep the Scopes as suggested: `openid profile email offline_access`.
6. Check the Claims: Username (`preferred_username`), Email (`email`),
   Name (`name`) and Groups (`groups`). Change them if your provider uses
   other names.
7. Choose New people ([Choosing what happens to new people](#choosing-what-happens-to-new-people)),
   turn on Sign-in through your organisation and select Save.

The client secret is sealed with the master key and never shown again;
the field then reads "Saved". Leave it empty to keep the saved one.

`offline_access` lets Hearth check every ten minutes that each person may
still sign in ([Ending access](#ending-access)). Every round trip uses
PKCE, state and nonce, and the ID token is checked against the
provider's keys.

Notes for some providers:

- Zitadel: create a Web application with the code flow and a client
  secret. Turn on "User roles inside ID token" if you map roles to groups.
- Keycloak: the issuer is the realm's address
  (`https://id.example.org/realms/contoso`). Add a "groups" mapper to the
  client's scope for group mapping.
- Okta: the issuer is your Okta domain or its authorization server. Add a
  groups claim in the authorization server's claims.
- Google Workspace: the issuer is `https://accounts.google.com`. Google
  sends no groups claim, so map groups in Hearth by hand or with SCIM from
  another directory.

> Note: Hearth is tested against Keycloak and Zitadel. Other providers
> follow the same standard but have not been tested by the project.

### Configuring Microsoft Entra ID

Choose Microsoft Entra ID under Provider. Hearth fills the scopes and
claims for Entra and builds the issuer from the tenant ID. Use the
tenant's ID (a GUID), not its domain name.

In the Microsoft Entra admin centre:

1. Under App registrations, select New registration. Give it a name,
   choose "Accounts in this organizational directory only", and add a
   Redirect URI of type Web: Hearth's Redirect URI from Administration >
   Sign-in.
2. Under Authentication, set Front-channel logout URL to Hearth's
   Front-channel logout URL. Leave ID tokens and Access tokens (the
   implicit flow) off.
3. Under Certificates & secrets, select New client secret. Copy its Value
   (not its ID) into Hearth's Client secret.
4. Under Token configuration, select Add optional claim, token type ID,
   and add `email`, `xms_edov`, `verified_primary_email` and
   `verified_secondary_email`. Accept adding the Microsoft Graph email
   permission when asked.
5. For groups, use app roles: under App roles, create one role per Hearth
   group (allowed member types Users/Groups, a Value such as `ward-4`).
   Then under Enterprise applications, open the app, and under Users and
   groups assign people or groups to the roles.
6. Under API permissions, check that Microsoft Graph has the delegated
   permissions `openid`, `profile`, `email` and `offline_access`, and
   select Grant admin consent.
7. On the Overview, copy the Application (client) ID into Hearth's Client
   ID and the Directory (tenant) ID into Tenant ID.
8. In Hearth, map each role's Value under Groups from the provider, turn
   on Sign-in through your organisation and select Save.

> Warning: An Entra client secret has an end date. Note it, and make a new
> secret before it ends, or nobody can sign in through Entra.

What Hearth does differently for Entra:

- Entra sends no `email_verified`. Hearth trusts an address only when the
  token carries `xms_edov` true or names the address in
  `verified_primary_email` or `verified_secondary_email`. Only a trusted
  address links an existing account, accepts an invitation or is kept on
  a new account.
- Groups come from the `roles` claim. If you use Entra's groups claim
  instead (Add groups claim, Security groups, emitted as Group ID, then
  map those IDs), note that Entra stops listing groups after 200. Hearth
  does not ask Microsoft Graph for the rest, and in that case leaves the
  person's mapped groups as they were.
- Entra has no back-channel logout. When a person signs out at Microsoft,
  Entra loads Hearth's front-channel logout address in a hidden frame,
  and the browser sessions that came through that Entra session end.
- Hearth disables an account only for Entra's answers that mean the
  person may no longer sign in (disabled, not in the tenant, locked, a
  guest removed). Other refusals are logged and asked again later.

> Note: The Entra rules are tested with tokens shaped like Entra's. They
> have not yet been tested against a real Entra tenant.

### Configuring SAML 2.0

1. Choose SAML 2.0 under Provider. Hearth suggests the attributes `uid`,
   `mail`, `displayName` and `groups`; AD FS and Entra name theirs by URI,
   so change them to match.
2. Under Service provider, copy Hearth's Metadata URL (or select Copy
   metadata to paste the document) into your provider. The Entity ID,
   Assertion consumer service and Single logout addresses are shown for
   providers set up by hand.
3. Give Hearth your provider's metadata: its Metadata URL (read at every
   save and again each day) or, without one, the XML pasted under
   Metadata.
4. Set the switches:
   - The provider verifies addresses: turn on only if your provider
     guarantees that the addresses it sends belong to the person. Linking
     and invitations rely on it.
   - Encrypted assertions only: refuse assertions that are not encrypted.
     Encrypted ones are read either way.
   - Sign-in started at the provider: allow sign-ins that begin in the
     provider's portal (unsolicited responses). Off by default.
5. Turn on Sign-in through your organisation and select Save.

Hearth refuses an assertion without its own signature, one signed with
SHA-1, a transient NameID, and an answer used before or meant for another
request. Single logout works both ways.

> Note: SAML has no way for Hearth to ask whether a person may still sign
> in. End access through SCIM or by disabling the account in Hearth.

> Note: Hearth's SAML is tested against Keycloak. AD FS, Entra ID, Okta
> and Shibboleth have not been tested by the project.

### Choosing what happens to new people

New people decides what happens when someone signs in through the
provider for the first time and Hearth has no account linked to them:

- Invited people only: only someone with an open invitation to the
  address the provider vouches for gets an account. Everyone else is
  refused with "There is no account for this sign-in".
- An account at first sign-in: anyone the provider lets through gets a
  member account.

In both cases an open invitation for that address is used, with its
groups. Accounts made through the provider have no Hearth password.

### Linking existing accounts

When an existing Hearth account has the same verified address, the
person is asked for their Hearth password once, on a "Link and sign in"
page. A person who set up an authenticator app or a passkey in Hearth is
also asked for a code: one from the app, or a backup code. From then on
the provider's sign-in opens that account.

An account your directory made with SCIM has no Hearth password. It is
linked at the person's first sign-in through the provider, when the
provider vouches for the same address. An admin's account, and one that
set up an authenticator app or a passkey, is not linked this way.

### Mapping groups from the provider

Under Groups from the provider, select Add mapping, type a Claim value
(Attribute value for SAML) and choose the Hearth group it means.

At every sign-in, the person's mapped groups follow the claim: they join
the groups whose values they carry and leave the mapped ones they no
longer carry. Groups you did not map stay as admins set them.

### Counting the provider's two-factor authentication

Turn on Count the provider's two-factor if your provider enforces it.
Hearth then accepts the provider's statement that a second factor was
used for security policies that require two-factor sign-in: the `amr`
claim `mfa` for OpenID Connect, and REFEDS MFA or Microsoft's
multiple-authentication class for SAML.

### Signing out at the provider

Turn on Sign out at the provider too to end the provider's session when
someone signs out of Hearth.

Signing out at the provider ends the browser sessions that came through
it, through back-channel logout (OpenID Connect), front-channel logout
(Entra) or single logout (SAML). The phone and desktop apps stay signed
in.

### Ending access

With `offline_access`, Hearth uses each linked person's refresh token
every ten minutes. When the provider refuses it, because the person was
disabled or removed there, Hearth disables the account and records it as
the provider's doing. A later sign-in through the provider, or an
accepted refresh, enables it again. A provider that does not answer
changes nothing.

The line under the switch counts the accounts linked, followed and
disabled by the provider.

### Making the provider the only way in

A [security policy](security-policies.md#allowing-only-organisation-sign-in)
can make the provider the only way in, for everyone or chosen groups.

> Note: Hearth's admins always keep their own sign-in, so a fault at the
> provider never locks you out.

### Signing in from the phone app

The phone app signs in through the system's browser sheet and comes back
to the app. Nothing extra is needed at the provider beyond the Redirect
URI above.

## Signing in with Kerberos

On a computer joined to your Active Directory domain, FreeIPA domain or
MIT Kerberos realm, people are already signed in to the realm. With
Kerberos sign-in on, the browser proves that to Hearth (HTTP Negotiate,
also called SPNEGO), and the person is signed in without typing a
password. Windows, macOS and Linux all work, with Chrome, Edge, Firefox
and Safari.

What you need:

- a service principal for Hearth, `HTTP/<the address people open>@<REALM>`,
  for example `HTTP/hearth.example.org@CORP.EXAMPLE.ORG`. The host is the
  name in the browser's address bar, not the server's own name;
- its keytab, a file with the principal's keys, made as below;
- browsers that are allowed to use Kerberos with Hearth's address (see
  Setting up browsers);
- the computers' clocks within five minutes of the server's.

### Making the keytab

Active Directory. Make a user account for the service (for example
`svc-hearth`) with a long random password that never expires. On a domain
controller, as a domain admin:

```
setspn -S HTTP/hearth.example.org CORP\svc-hearth
ktpass /out hearth.keytab /princ HTTP/hearth.example.org@CORP.EXAMPLE.ORG ^
  /mapuser CORP\svc-hearth /crypto AES256-SHA1 /ptype KRB5_NT_PRINCIPAL ^
  /pass * /mapop set
```

Then, in the account's properties, tick "This account supports Kerberos
AES 256 bit encryption". `setspn -S` refuses a principal that another
account already has: each `HTTP/` name may belong to one account only.

FreeIPA. As an IPA admin:

```
ipa service-add HTTP/hearth.example.org
ipa-getkeytab -s ipa.example.org -p HTTP/hearth.example.org -k hearth.keytab
```

MIT Kerberos. On the KDC:

```
kadmin.local -q "addprinc -randkey HTTP/hearth.example.org"
kadmin.local -q "ktadd -k hearth.keytab HTTP/hearth.example.org"
```

> Warning: The keytab is the service's password. Copy it to your own
> computer over a safe channel, upload it, then delete every other copy.
> Running `ktpass`, `ipa-getkeytab` or `ktadd` again makes new keys and
> the uploaded keytab stops working: upload the new one.

### Turning on Kerberos sign-in

1. Go to Administration > Sign-in. Under Kerberos, fill in the Realm (as
   it is written in tickets, usually upper case: `CORP.EXAMPLE.ORG`) and
   the Service principal.
2. Under Keytab, select Choose file and pick the keytab.
3. Turn on Kerberos sign-in and select Save.

Hearth checks the keytab when you save: it must be a keytab and hold a
key of the service principal. After saving, the section lists the
keytab's keys (principal, key version and encryption type, never the
keys themselves) and shows Keytab loads. The keytab is stored sealed with
the server's master key, as every other secret.

The sign-in page then shows Sign in with Kerberos. With Try it when the
sign-in page opens on, the page tries Kerberos by itself as it opens, so
people on joined computers land straight in Hearth; it does not try
again in a tab where someone has just signed out.

### Choosing how a principal finds its account

The principal `alice@CORP.EXAMPLE.ORG` is matched to an account by
Account:

- Username: the account linked to `alice@CORP.EXAMPLE.ORG`. An account
  Kerberos made is linked as it is made. Any other account, even one
  named `alice`, is reached only once it is linked: by you, under Linked
  accounts below the Kerberos settings (type the username and the
  principal), or by its person, who signs in another way and selects
  Link this computer in Settings, Two-factor and passkeys. Until then a
  ticket for `alice` is refused with "This account is not linked". So
  somebody who made an account called `ceo` before your CEO first
  signed in with Kerberos never receives the CEO's sign-in.
- Email address at the mail domain: the member whose whole address is
  `alice@` your Mail domain (say `corp.example`; required with this
  choice). An address at another domain never matches. Members change
  their own address only through a code mailed to the new one, so nobody
  can take the address a principal is found by. A linked account is
  found by its link first.

Only users of the realm you entered sign in, and only plain user
principals: `alice/admin@CORP.EXAMPLE.ORG` and users of trusted realms
are refused. Guests never sign in with Kerberos.

No account decides what happens to a principal without an account:
Refuse (the default), or Make an account when creating accounts is Open.
The account is named as the principal, has no password and is a plain
member; it is made only while Creating accounts (under Accounts) is
Open, and only with the Username mapping.

### Kerberos and two-factor sign-in

A Kerberos ticket counts as the password, not as a second factor. A
person with an authenticator app or a passkey is still asked for it after
Kerberos, and a two-factor security policy still applies.

If your realm signs in with smart cards or Windows Hello for Business,
turn on Counts as two-factor: the ticket then counts as both factors, no
second step is asked, and two-factor policies are met.

Kerberos follows the same rules as every other way in: the sign-in is in
the audit log, session limits apply, a disabled account is refused, and a
policy that makes your identity provider the only way in refuses
Kerberos too. Tokens that fail the keytab's check count against the
network as wrong tries; a computer that simply has no ticket does not.

An account made by Kerberos has no password. Before security changes it
confirms with a fresh ticket (Confirm with Kerberos).

### Setting up browsers

Browsers send a ticket only to addresses they are told to trust.

- Chrome and Edge on Windows: add Hearth's address to the Local intranet
  zone (Internet Options > Security > Local intranet > Sites), usually by
  Group Policy (Site to Zone Assignment List, value `1`).
- Chrome and Edge everywhere (and on macOS and Linux, where there is no
  intranet zone): set the policy `AuthServerAllowlist` to Hearth's host,
  for example `hearth.example.org` or `*.example.org`. On Windows by
  Group Policy, on macOS with a configuration profile, on Linux in
  `/etc/opt/chrome/policies/managed/` (Chrome) or
  `/etc/opt/edge/policies/managed/` (Edge):

  ```json
  { "AuthServerAllowlist": "hearth.example.org" }
  ```

- Firefox: set `network.negotiate-auth.trusted-uris` to
  `https://hearth.example.org` (in `about:config`, or for everyone with
  the `Authentication` policy in `policies.json`).
- Safari on macOS: nothing to set; it uses the Mac's Kerberos ticket for
  any site that asks. The Mac must be joined to the domain or have a
  ticket (`kinit`).

On Linux, the person needs a ticket: computers joined with SSSD (FreeIPA,
or Active Directory with `realm join`) get one at sign-in; others run
`kinit alice@CORP.EXAMPLE.ORG`.

### Behind a reverse proxy

The browser sends its ticket in the `Authorization` header after Hearth
answers `401` with `WWW-Authenticate: Negotiate`. The proxy must pass
both through unchanged and must not ask for authentication itself.
Caddy, Traefik and nginx do this as configured in
[Installing Hearth](install.md#configuring-the-reverse-proxy). Use the
same host name in the service principal as in the address people open:
the browser asks for a ticket for that name.

### When Kerberos sign-in does not work

What the sign-in page says, and what to do:

- This computer did not sign in with Kerberos: the browser sent no
  ticket. Check the browser's settings above, that the person is signed
  in to the realm (`klist` on macOS and Linux, `klist` in a Windows
  command prompt), and that the address is the one in the service
  principal.
- This computer has no Kerberos ticket for this site: Windows offered
  NTLM instead. The service principal is not registered for this name
  (`setspn -Q HTTP/hearth.example.org`), or the address is not trusted.
- This computer's clock is more than 5 minutes off: set the computer's
  or the server's time (both should follow NTP).
- Kerberos sign-in is not set up correctly: the ticket is for a key the
  keytab does not have, usually because the keys were made again. Upload
  a new keytab. The server's log says "a ticket for a key the keytab does
  not hold".
- This computer's sign-in is not one of this organisation's: the user is
  of another realm, or is not a plain user principal.
- There is no account for this computer's sign-in: see Choosing how a
  principal finds its account.

## Provisioning accounts with SCIM

Your directory (Entra ID, Okta and others) can create, change, switch off
and remove accounts and groups in Hearth with SCIM 2.0.

1. Go to Administration > Sign-in. Under Provisioning (SCIM), turn on
   Accounts and groups from the directory.
2. Copy the SCIM address (`https://hearth.example.org/api/v1/scim/v2`).
3. Select Make a token and copy it.
4. Give the address and the token to your directory.

> Note: The token is shown only once; Hearth keeps only its hash. New
> token replaces it, and the directory's old token stops working.

For Entra ID, go to Enterprise applications, open the app, then
Provisioning, mode Automatic. Tenant URL is the SCIM address and Secret
Token the token. Map `userName` to `userPrincipalName` (or `mail`), and
assign the users and groups to provision.

What the directory can do:

- Users: create (a new account without a password, or an existing
  member's account with the same address taken over), change, switch off
  and on (`active`), and delete. Deleting switches the account off and
  forgets the link; its files stay until an admin deletes the account.
  Admins' and guests' accounts are never taken over. An account that you
  make an admin later stays on and keeps its address, whatever the
  directory sends; its name still follows the directory.
- Groups: create (or take over an admin's group with the same name),
  rename, add and remove members, and delete. Members added by SCIM are
  plain members, never group admins.

Every change goes through the same code as an admin's and appears in the
audit log as made by "directory (SCIM)".

> Note: SCIM is tested with Hearth's own client. It has not been run
> against a real Entra or Okta provisioning job yet.

## Features not available yet

- Mail about sign-ins from new devices for Hearth's own accounts.
