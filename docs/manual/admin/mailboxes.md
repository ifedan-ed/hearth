# Mailboxes and mail

Mail touches Hearth in three ways, each set up on its own:

- outgoing mail from Hearth itself: invitations, guests' sign-in codes,
  emailed two-factor codes, calendar invitations to outside people,
  signing requests, booking confirmations and the weekly summary;
- a Hearth Mail mailbox made for every new member (Administration >
  Mailboxes);
- the mailboxes people connect in Mail, and the policy that limits them.

Mail itself stays on the mail servers. Hearth keeps only how to reach
each mailbox, with passwords and tokens sealed by the master key.

## Configuring outgoing mail

Hearth sends its own mail through an SMTP server you name. Set all of
these settings, or none:

| Setting | Example | Notes |
| --- | --- | --- |
| `MAIL_SMTP_HOST` | `smtp.example.org` | |
| `MAIL_SMTP_PORT` | `587` | 465 for tls, 587 for starttls |
| `MAIL_SMTP_TLS` | `starttls` | `tls`, `starttls`, or `none` (only for a relay on localhost) |
| `MAIL_SMTP_USERNAME` | `noreply@example.org` | leave empty for a relay without login |
| `MAIL_SMTP_PASSWORD_FILE` | `/run/hearth/smtp-password` | a file holding the password; needs the username |
| `MAIL_FROM` | `noreply@example.org` | a plain address |
| `MAIL_FROM_NAME` | `Hearth` | the sender's name (default `Hearth`) |

Restart Hearth after changing them.

> Note: Without outgoing mail, inviting people, guests and emailed codes
> are not available.

Administration > Mail server shows these settings as Hearth uses them,
each with the setting it comes from, and whether a password is set (never
the password). You cannot change them there: they are part of the
deployment, so a change means editing the settings and restarting
Hearth. To check them:

1. Open Administration > Mail server.
2. In Send test mail to, keep your own address or type another.
3. Select Send test mail.

Hearth sends a short message and shows what the mail server answered:
Sent with its last reply (for example `250 2.0.0 Ok: queued as 4F2B1`),
or Refused with the step, the code and the server's words (for example
`mail: auth: 535 5.7.8 authentication failed`). Mailboxes and Mail
policy at the foot of the page open the other mail settings.

Hearth never sends to placeholder addresses (those in the reserved
example domains, such as `example.com`, and in `.invalid`, `.local` and
similar), nor to accounts that have only a placeholder address.

> Note: If your rules require it (HIPAA, for example), every company your
> mail passes through must sign an agreement with you. Sending through
> your own Hearth Mail, with no outside relay, avoids one such company. It
> needs a clean server address with matching reverse DNS, outbound port 25
> open at your host, and SPF, DKIM and DMARC for your domain.

## Creating a mailbox for every new member

With Hearth Mail, the suite's mail server, Hearth can make a mailbox for
each new member and connect it as their own mailbox in Mail.

### Connecting Hearth Mail

On the mail server, make an API key for an account that may manage
accounts (find, create, change and delete them, and read domains) but not
change the server's settings. Then set:

- `MAIL_PROVISION_URL`: the mail server's address, such as
  `https://mail.example.org` (the origin only, no path);
- `MAIL_PROVISION_TOKEN_FILE`: a file holding that API key.

Restart Hearth. Administration > Mailboxes then reads "Hearth Mail
connected". Without the settings it reads "Hearth Mail not connected" and
cannot be switched on.

### Switching on mailboxes for new members

1. Go to Administration > Mailboxes.
2. Type the Domain the mail server hosts, such as `example.org`.
3. Under Address, choose the pattern for new addresses: first.last,
   firstlast, flast, first or username.
4. Optionally set a Quota (GB) for each mailbox. Leave it empty to use
   the mail server's own.
5. Set Keep a deleted member's mail (days).
6. Turn on A mailbox for every new member and select Save. Hearth checks
   that the mail server hosts the domain.

![Administration, Mailboxes.](../images/admin-mailboxes.png)

From then on, when an invitation is accepted, or someone signs in through
your organisation's provider for the first time, Hearth makes a mailbox
at the first free address of the pattern, with a random password and the
quota, and connects it as the person's own mailbox in Mail. Names without
the letters a to z (in Arabic script, for example) use the username
instead.

The line under the switch counts the active mailboxes and those kept
after their owner's account was deleted.

### Removing a member's mailbox

When you delete an account, its mailbox is locked at once (a new password
nobody knows, its other sign-ins removed) and deleted with its mail after
the number of days you set.

> Note: If the person is under a [legal
> hold](retention.md#placing-a-legal-hold-on-people), the mail server is
> told to hold their mailbox too.

### Connecting a mailbox by hand

For people who joined before Mailboxes was switched on, or whose mailbox
is on Hearth Mail already, connect it from the server. The password is
read from standard input. Run:

```sh
docker compose exec -T hearth /hearth mail native set --username <username> \
  --address https://mail.example.org --login <address> < password.txt
```

To disconnect it, run:

```sh
docker compose exec hearth /hearth mail native remove --username <username>
```

The mail stays on the server.

A person's own mailbox is listed first in Mail and is the default sender.
Only an admin can remove it.

## Limiting the mailboxes people add

People can add other mailboxes beside their own: Gmail, Microsoft 365,
and any IMAP or JMAP server. The Other mailboxes rule in a [security
policy](security-policies.md#limiting-other-mailboxes) can allow any,
only those on domains you list, or none but their own.

A mailbox the policy does not allow is refused when added, and one added
before is switched off without deleting anything on its server.

> Note: Mail is read in the web app. The Hearth phone and desktop apps
> have no Mail; on a phone, people use the browser or the device's own
> mail app (through ActiveSync, where your mail server offers it).

## Allowing Gmail and Microsoft sign-in pages

People can always connect Gmail or Microsoft mailboxes with an app
password. To let them use Google's or Microsoft's own sign-in page
instead, register an OAuth client with each and give Hearth its details.

The redirect address for both is
`https://hearth.example.org/api/v1/mail/oauth/callback`.

### Registering a Google client

1. In the Google Cloud console, create an OAuth client of type Web
   application, with the redirect address above.
2. On the consent screen, add the scope `https://mail.google.com/`, plus
   `openid` and `email`.
3. Set `MAIL_GOOGLE_CLIENT_ID` to the client ID and
   `MAIL_GOOGLE_CLIENT_SECRET_FILE` to a file holding its secret.

### Registering a Microsoft client

1. In the Microsoft Entra admin centre, register an application with a
   Web redirect URI set to the address above.
2. Under API permissions, add the delegated permissions
   `IMAP.AccessAsUser.All`, `SMTP.Send`, `offline_access`, `openid` and
   `email`.
3. Make a client secret, then set `MAIL_MICROSOFT_CLIENT_ID` and
   `MAIL_MICROSOFT_CLIENT_SECRET_FILE`.

### Registering clients on other mail servers

Some mail servers accept OAuth sign-in only from clients they know. Name
the clients registered for Hearth on them in `MAIL_OAUTH_CLIENTS`, as
`issuer=client-id` pairs separated by commas:

```
MAIL_OAUTH_CLIENTS=https://mail.example.org=hearth-example-org
```

## Other mail settings

- `MAIL_LINK_THRESHOLD_MB` (default 10): attachments larger than this are
  sent as share links.
- `MAIL_ALLOW_PRIVATE_SERVERS` (default false): lets mailboxes live on
  private or loopback addresses.

> Warning: Leave `MAIL_ALLOW_PRIVATE_SERVERS` off in production. It is for
> tests on one machine.

All mail settings are in the [configuration reference](configuration.md).
