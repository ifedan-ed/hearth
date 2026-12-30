# Security policies

Security policies are the rules your organisation sets for its members.
You manage them under Administration > Security. A policy can:

- require two-factor sign-in;
- sign people out after a time without use, and limit how long a session
  lasts;
- make your identity provider the only way in;
- limit the mailboxes people add, and what they share;
- watermark PDFs and pictures;
- audit who reads what;
- keep deleted files longer;
- restrict the Copilot;
- encrypt new folders end to end.

Nothing is enforced until you save a policy. A new Hearth has none.

![Administration, Security with a policy for everyone and one for a group.](../images/admin-security.png)

## How policies combine

A policy is for Everyone or for one group. A person can be covered by
everyone's policy and by the policies of several of their groups. Their
rules are the strictest of all of them:

- a switch that restricts (two-factor required, no public links, Copilot
  off) applies if any policy turns it on;
- a number that limits (sign out after, longest session, link days) is
  the smallest one set;
- Keep deleted files (days) is the longest one set;
- two lists (allowed mail domains, allowed models) allow only what both
  allow.

Changes reach people who are already signed in within a few seconds, at
their next request. Every save is recorded in the audit log with the
values before and after.

> Note: Guests are not covered by policies. They sign in only with a
> mailed code and see only what was shared with them.

## Adding a policy

1. Go to Administration > Security and select Add policy.
2. Under For, choose Everyone or a group. Each group can have one policy.
3. Set the rules described on this page.
4. Select Save.

Select a policy in the list to change it. To delete it, select Remove in
its dialog; its people are then covered by the other policies only.

Each row in the list sums up what the policy sets, and counts the links
and plain folders that the policy now stops or would leave plain.

## Applying the regulated preset

Regulated preset fills everyone's policy with strict values in one step.
Its dialog lists what it sets; select Apply to everyone to save it:

- two-factor required, by authenticator app or passkey, with 3 sign-ins
  or 14 days to set it up;
- sign out after 15 minutes unused, and a longest session of 12 hours;
- new folders end-to-end encrypted by default;
- links need a password and end within 30 days;
- no guests, and no sharing with other servers;
- reads audited, and audit entries kept for six years;
- no web search for the Copilot.

A value that is already stricter stays. What the preset does not cover
(the mail policy, sign-in through the provider, retention, the models)
is left as it was.

> Note: The preset is not a mode. Every value can be changed in the
> policy afterwards, like any other.

## Requiring two-factor authentication

Turn on Two-factor required to make people set up a second factor.

Sign-ins allowed and Days allowed are the grace period: how many
sign-ins, and how many days from their first sign-in under the policy,
people have to set it up. Whichever ends first ends the grace period. 0
and 0 means at the next sign-in.

- During the grace period, people sign in as usual and see a "Two-factor
  required" dialog with how many sign-ins they have left, Later and Set
  up.
- After it, sign-in stops at a "Set up two-factor" step that opens
  nothing else until one of the allowed ways is set up. People see their
  backup codes once, then continue.
- New accounts made from an invitation get no grace period.

### Choosing the ways that count

Ways that count, at the top of the page, is one setting for the whole
server: Authenticator app, Passkey and Emailed code. The first two are on
by default.

A passkey counts on its own, since it is both steps at once. When people
sign in through your organisation's provider and you turned on Count the
provider's two-factor, the provider's second factor counts too
([Sign-in](signin.md#counting-the-providers-two-factor-authentication)).

> Note: Emailed code can be ticked only when outgoing mail is set up, and
> proves only that someone can read the mailbox.

App passwords and sync devices keep working under the policy. They can
only be made from a signed-in browser, so a stolen password alone cannot
make one, and someone stopped at the setup step cannot make new ones.

If someone loses every second factor, reset it in their dialog under
Administration > Users ([Users and groups](users.md#resetting-two-factor-authentication)).
After a reset, the person's grace period is over.

## Signing people out

- Sign out after (minutes): a browser that is not used for this long is
  signed out, from 5 to 1440 minutes. A minute before, a "Signing out"
  dialog counts down with Stay signed in. Use in any tab of the same
  browser counts for all its tabs, and the server also ends a session
  whose tab was closed.
- Longest session (hours): every browser session ends this long after
  sign-in, from 1 hour up to `SESSION_MAX_DAYS`.

Leave a field empty for no limit.

> Note: The phone apps are never signed out by these limits. With Sign
> out after, the app locks after that long unused and asks for the
> device's own unlock (Face ID, a fingerprint or the device code) before
> it shows anything; files and notifications keep arriving meanwhile.
> The longest session does not apply to apps.

## Allowing only organisation sign-in

Turn on Organisation sign-in only to make your identity provider the only
way in for the people covered. Their Hearth passwords and passkeys no
longer sign them in.

> Note: The rule applies only while a provider is switched on under
> Administration > Sign-in, and Hearth's admins are never held to it.

## Limiting other mailboxes

Other mailboxes limits which mailboxes people may add to Mail beside the
Hearth Mail mailbox Hearth made for them and the ones an administrator
assigned to them:

- Any: no limit.
- Allowed domains only: only addresses on the domains you list under
  Allowed domains (comma-separated).
- Organisation mail only: none besides those Hearth Mail mailboxes.

A mailbox the policy does not allow is refused when someone adds it. One
added before is switched off: it reads "Switched off by your
organisation", the person is told once, and nothing is deleted on its
server. It works again if the policy changes. See [Mailboxes and
mail](mailboxes.md).

## Restricting sharing

- Public links: turn off to stop public links altogether.
- Publish to the web: turn off to stop people publishing spaces, wikis
  and pages to the web, while file links still work.
- Links need a password: every new or changed link must have one. Links
  sent for signing do not ask for a password: they go to one person, who
  confirms who they are the way the sender chose.
- Links end within (days): every link ends at most this many days after
  it was made. A link without an end gets this one.
- Guests: turn off to stop sharing with outside addresses and guests.
- Other servers: turn off to stop sharing with, and accepting shares
  from, other Hearth or compatible servers, and chats and calls with
  people on them. Chats there already stay readable, and take no new messages.

Links are judged by the policy of the person who made them, when they are
made and every time they are opened. The share dialog follows the policy
too: it hides what is not allowed and asks for a password when one is
needed.

> Note: Turning off Public links stops the links made before too. They
> work again if the policy changes.

## Connecting other servers

People can always share with someone on another Hearth server by typing
the whole address, `name@server`. When two servers are connected, people
on one are also found by name in Share with, and in Talk's New chat, on the
other.

1. Go to Administration > Security, Connected servers.
2. Click Add server and type the other server's address, for example
   `cloud.example.org`: the one its people see in their browser.
3. Ask the other server's administrator to add your address in the same
   way.

Names are found once both servers have added each other. There is no
password or key to exchange.

A search finds the members people on that server find themselves. Guests,
and people whose policy has Other servers turned off, are not found. If
the other server is away, its people are left out of the results.

To disconnect a server, click Remove beside it. What is already shared
stays shared, and chats go on.

> Note: Both servers must be reachable over https on the internet, and
> [FEDERATION](configuration.md#federation) must be on.

## Sharing with OpenCloud, ownCloud Infinite Scale and Nextcloud

Hearth shares files with these by Open Cloud Mesh. Nothing needs setting in
Hearth. Chats are between Hearth servers only.

### OpenCloud and ownCloud Infinite Scale

Their administrator has to turn on Open Cloud Mesh and name your server.
People then have to accept an
[invitation](../user/sharing.md#inviting-someone-on-another-server) before
they can share with each other.

1. On the other server, set `OC_ENABLE_OCM=true` and
   `OC_ADD_RUN_SERVICES=ocm` for OpenCloud, or `OCIS_ENABLE_OCM=true` and
   `OCIS_ADD_RUN_SERVICES=ocm` for Infinite Scale.
2. Put a file `ocmproviders.json` where the other server can read it, with
   your address in place of `cloud.example.org`:

```json
[
  {
    "name": "Hearth",
    "full_name": "Hearth",
    "organization": "Example",
    "domain": "cloud.example.org",
    "homepage": "https://cloud.example.org",
    "services": [
      {
        "endpoint": {
          "type": { "name": "OCM", "description": "Open Cloud Mesh" },
          "name": "Hearth",
          "path": "https://cloud.example.org/ocm/",
          "is_monitored": false
        },
        "api_version": "0.0.1",
        "host": "https://cloud.example.org"
      },
      {
        "endpoint": {
          "type": { "name": "Webdav", "description": "WebDAV" },
          "name": "Hearth",
          "path": "https://cloud.example.org/public.php/webdav/",
          "is_monitored": false
        },
        "api_version": "0.0.1",
        "host": "https://cloud.example.org"
      }
    ]
  }
]
```

3. Set `OCM_OCM_PROVIDER_AUTHORIZER_PROVIDERS_FILE` to the file's path, and
   restart the other server.

These servers do not sign their requests, so Hearth takes them unsigned.

Known limits, tried with OpenCloud 9.3 and Infinite Scale 9.0:

- Their people cannot delete anything in a folder shared from Hearth. They
  can read, change and add.
- In Infinite Scale, a folder shared with Can edit can be read in Hearth but
  not changed. Choose Can edit with trashbin for that.

### Nextcloud

People share by address, `name@server`, both ways. No invitation is needed.

> Note: Invitations do not work with Nextcloud 35. Its Contacts app sends
> an accepted invitation without the signature that Nextcloud announces,
> which Hearth refuses, and Nextcloud refuses the signed one that Hearth
> sends.

## Adding watermarks

- Watermark links: PDFs and pictures seen through the covered people's
  public links carry the link and the time, in UTC to the minute.
- Watermark view-only files: PDFs and pictures that the covered people
  open without the right to change them (shared read-only, a space's
  library they only read) carry their name, address and the time.
- Watermark in Office: with either of the above, Office documents opened
  view only open in Office's secure view with the same line. Shown only
  when one of the two switches above is on.

The mark is drawn into the file by Hearth's PDF and picture engines, in
previews and zips too.

> Note: Some files are never marked: end-to-end encrypted files (the
> server cannot read them), other kinds of file than PDFs, pictures and
> (with Watermark in Office) Office documents, files fetched over WebDAV
> and by the sync apps (they receive the stored file), and shares with
> guests (not done yet).

## Auditing reads

Turn on Audit reads to record who opened or downloaded which file, mail
message, contact or event.

What counts as a read:

- a file opened in a viewer (Office, PDF, the reader, Notes), shown or
  downloaded in the browser, downloaded in a zip, over WebDAV or by a
  sync app;
- a mail message opened through Hearth, or one of its attachments;
- a contact or an event looked at.

Previews, thumbnails and lists are not reads. Reads appear under
Administration > Audit log, Reads ([Audit log](audit.md#auditing-reads)).

> Warning: Audit reads is off by default because it is personal data
> about your staff. Check what your rules and staff agreements allow
> before you turn it on.

## Keeping deleted files

Keep deleted files (days) holds back the covered people's deleted files
and old versions for at least this many days. Neither they nor the daily
clean-up can remove them for good earlier. Leave it empty to use the
server's usual rules. See [Retention and legal holds](retention.md).

## Restricting the Copilot

- Copilot: turn off to take the Copilot away from the covered people:
  its chat, its panel and the Office assistant.
- Models: tick the models they may use, from those you offer under
  Administration > Copilot. None ticked means any of them. This list is
  shown only when you offer more than one.
- Web search: turn off to stop the Copilot searching the web.
- Copilot may reach: untick Mail, Files, Calendar or Notes to keep the
  Copilot out of that area, as people's own switches in Settings do.

The rules are enforced on the server, not only by hiding buttons.

> Note: A model provider that sees health data, or other data under your
> rules, needs its own agreement with you: a business associate agreement
> under HIPAA, a data processing agreement under the GDPR. Point LiteLLM
> at a provider that signs one, or at a model on your own hardware
> ([Copilot and LiteLLM](copilot.md)).

## Encrypting new folders

New folders sets the encryption of the folders people make at the top of
their own files:

- As each person chooses: the default.
- End-to-end by default: the End-to-end encrypted switch in the New
  folder dialog starts on, and people may turn it off.
- End-to-end required: it is on and cannot be turned off. The server
  refuses a plain folder at the top of their files from the web, WebDAV
  and the sync apps alike.

Folders inside other folders, and the folders Hearth's own apps make
(Notes, Photos, mail attachments), are not covered. Folders made before
the policy stay as they are, and the list counts them; their owners move
the contents into an encrypted folder if needed. Hearth never encrypts
existing folders by itself.

> Note: End-to-end folders have no previews, search, Copilot or Office,
> because the server cannot read what is in them. The dialog reminds you
> of this.

Hearth does not force encryption at rest on everyone. See
[Encryption](encryption.md) for what each kind of encryption protects.

## Wiping a device remotely

Remote wipe is not a policy but an action, for an admin (Administration >
Users, a person's dialog, Wipe) or the person (Settings > Sessions, Wipe
all my devices). It ends every session, removes every sync device and
app password, and the apps delete Hearth's data when they next connect.
See [Users and groups](users.md#wiping-a-lost-device).
