# Getting started

Hearth runs in your web browser. You sign in at the address your
organisation gave you, for example `https://hearth.example.org`. The same
account works in the Hearth phone apps, in desktop sync apps and in any
calendar, contacts or file app that supports the usual standards.

This page covers:

- signing in, with a password, a passkey, an emailed code or your
  organisation's account;
- resetting a forgotten password and creating an account;
- accepting an invitation;
- finding your way around Hearth;
- setting up two-factor authentication and passkeys;
- changing your password and signing out.

## Signing in

1. Open your organisation's Hearth address in your browser.
2. Type your username or your email address and select Next.
3. Type your password and select Sign in.

The name at the top of the password page takes you back to change it.

![The sign-in page.](../images/signin.png)

> Note: After a wrong password, Hearth makes you wait before the next
> try. Two wrong tries are free; then the waits grow to a minute, five
> minutes and a day for that kind of sign-in. The browser or phone you
> normally use keeps its own, more lenient count, so someone guessing
> your password elsewhere does not lock you out of your own computer.

### Signing in with a passkey

If you have added a passkey (see [Using passkeys](#using-passkeys)),
select Sign in with a passkey, or pick the passkey from the suggestions
that appear when you click the username field. Your device asks for your
fingerprint, face or PIN, and you are signed in without a password.

### Signing in with an emailed code

Instead of your password, Hearth can send a code to your account's email
address.

1. Type your username or email address and select Next.
2. Select Get a code.
3. Type the six-digit code from the email and select Sign in.

If your account has an authenticator app or a passkey, Hearth still asks
for it after the code.

> Note: Your administrator can switch emailed codes off. Get a code is
> then not offered. No code arrives for an account without an email
> address. Sign in with your password instead.

### Forgetting your password

1. Type your username or email address and select Next.
2. Select Forgot password, then Send link.
3. Open the link in the email. It works once, for 30 minutes.
4. Type a new password and select Save. You are signed in, and every
   other browser signed in to your account is signed out.

The page says "Check your mail" whether or not an account matches what
you typed. No email arrives for an account without an email address, or
when your organisation signs you in through its own system.

### Creating an account

When your administrator allows it, the sign-in page shows Create account.

1. Select Create account.
2. Type your name, a username, your email address and a password, and
   select Create account.
3. Open the link in the email within 24 hours. In the browser you
   started in you are signed in at once; in another browser you type
   your password first.

If the page then says "Waiting for approval", an administrator has to
approve the account. You get an email when it is ready.

### Signing in through your organisation

When your organisation signs you in through its own system (Microsoft
Entra ID, Google Workspace, Okta and others), the sign-in page shows a
button such as "Sign in with Contoso". Select it, sign in on your
organisation's page, and you return to Hearth signed in.

> Note: When you sign in through your organisation, your password and
> two-factor settings are managed there, not in Hearth.

### Signing in as a guest

If someone shared a folder with you by email and you have no account,
you sign in with a code sent to that address.

1. On the sign-in page, select Guest sign in.
2. Type the address the share was sent to and select Send code.
3. Type the six-digit code from the email and select Sign in.

The email also holds a link. Opening it in the same browser signs you in
at once. Opening it on another device shows the code to type where you
started, or lets you sign in on that device instead with Sign in here.

### Getting a full account

If your organisation allows it, a guest can get a full account. What was
shared with you, your comments and your chats stay.

1. Open Settings > Account and select Get a full account.
2. Type a username, and a password; or select Use a passkey instead.
3. Select Get account.

From then on you sign in with your username or address, not as a guest.

## Confirming your sign-in with a second step

When two-factor authentication is on for your account, Hearth asks for a
second proof after your password. The page shows the method you set up
first; the others are listed underneath.

- Authenticator app: type the six-digit code from the app and select
  Verify.
- Passkey: select Use passkey and confirm on your device.
- Emailed code: select Send code, then type the code from the email.
- Backup code: select Use a backup code and type one of the codes you
  saved. Each code works once.

Select Cancel to go back to the first step.

## Accepting an invitation

An invitation email holds a link that works once and only for a few
days.

1. Open the link. The page shows the address the invitation was sent
   to.
2. Check your name, choose a username, and choose a password of at
   least eight characters.
3. Select Create account. You are signed in straight away.

If the page says "This invitation can no longer be used", the link has
expired, was already used or was withdrawn. Ask whoever invited you to
send it again.

## Setting up two-factor when it is required

Your organisation can require two-factor authentication. You may be
allowed a few sign-ins or days without it; after that, sign-in stops at a
page titled "Set up two-factor" until you set it up.

1. Choose Authenticator app, Passkey or, if offered, Emailed codes.
2. Follow the steps for that method, as described in
   [Setting up two-factor authentication](#setting-up-two-factor-authentication).
3. Hearth shows your backup codes once. Save them somewhere safe, away
   from your computer, then select Continue.

> Warning: If you lose every second factor and your backup codes, only
> an administrator can reset your two-factor authentication. Hearth
> cannot recover it for you.

## Finding your way around

Every app in Hearth has the same frame:

- The header across the top has Apps (the nine dots), Search,
  Notifications and your picture. Copilot appears when available.
  On a computer the header also has Settings and the name of your
  organisation. Select the name to return to Home.
- The navigation on the left, with the folders, calendars or views of
  the app you are in. On a phone it folds away behind the menu button.
- The main area, and on a computer a details pane on the right when you
  select something.

![Home with the header, the navigation and the main area.](../images/home.png)

Apps opens the launcher. Press Ctrl+K (Cmd+K on a Mac) to open it from
anywhere. The launcher shows your recent apps and files. If you do not
see an app, select All apps or type its name in Find apps and files.
To open anything there in a new tab, right-click it, or hold Ctrl (Cmd on
a Mac) as you click.

On a phone, the open app's name or icon appears beside Apps. To return
to Home, select Apps > Dashboard. To open Settings, select your picture
and then Manage account.

Your picture opens the account menu. It shows how much storage you use
and has Manage account (your settings), Help, a choice of System, Light
or Dark appearance, and Sign out. Administrators also see Administration
there.

Back, in Hearth and in your browser, returns you to where you came from,
as you left it: the same folder, search, filter and place in the list. A
page you opened from a link outside Hearth goes back to the folder or
list it belongs to.

A long list shows fifty items at a time. Under it are Previous and Next,
and between them which items you see, for example 51-100 of 1,240. The
search field above a list looks through all of it, not only the items on
the page.

## Setting up two-factor authentication

Two-factor authentication adds a second step to signing in, so a stolen
password alone is not enough to reach your account. You set it up in
Settings > Two-factor and passkeys.

![Settings, Two-factor and passkeys.](../images/settings-two-factor.png)

### Using an authenticator app

1. Go to Settings > Two-factor and passkeys.
2. Next to Authenticator app, select Set up.
3. Scan the QR code with an authenticator app (for example Microsoft
   Authenticator, Google Authenticator, 1Password or Bitwarden). If you
   cannot scan, copy the secret shown under the code into the app by
   hand.
4. Type the six-digit code the app shows and select Turn on.
5. Hearth shows backup codes. Select Copy, store them safely, and select
   Done.

To stop using the app, select Turn off next to Authenticator app.

### Using backup codes

Backup codes let you in when your phone is lost or its battery is flat.
The line next to Backup codes says how many are left. Select New codes to
replace them all.

> Note: When you make new backup codes, the old ones stop working at
> once.

### Using passkeys

A passkey lets you sign in with your device's fingerprint, face or PIN
instead of typing a password. It counts as two-factor authentication on
its own.

1. Go to Settings > Two-factor and passkeys.
2. Select Add passkey.
3. Confirm on your device. Your browser may offer to keep the passkey in
   a password manager or on a security key instead.

The new passkey is named after the device, such as "Mac" or "iPhone".
Select the settings button next to a passkey to rename it, and the bin to
remove it. Each passkey shows when it was last used.

## Changing your password

1. Go to Settings > Password.
2. Type your current password, then the new one twice. It must be at
   least eight characters long.
3. Select Change password.

> Note: If your organisation signs you in through its own system, change
> your password there instead.

## Opening a link

If you open a link while signed out, sign in and Hearth goes to the
linked page. If you cannot open it, the page says so and shows the
account you are signed in as:

- Switch account signs you out and opens the same link once you sign in
  with another account.
- Dashboard goes to your start page.

Hearth uses the same words for something that does not exist and
something that is not shared with you.

## Signing out

Select your picture, then Sign out.

To see where else you are signed in, go to Settings > Sessions. Each
browser and phone is listed with its address and when it was last used.
Select Sign out next to one to end it, or Sign out all other browsers. If
a device is lost or stolen, see
[Wiping a lost or stolen device](privacy.md#wiping-a-lost-or-stolen-device).

If your organisation signs people out after a period without use, a
dialog titled "Signing out" counts down the last minute. Select Stay
signed in to keep working.

## Next steps

- [Files](files.md): uploading, organising and sharing your files.
- [Phone apps](phone-apps.md): Hearth on your iPhone or Android phone.
- [Settings](settings.md): your profile, appearance and time zone.
