# Getting started

Hearth runs in your web browser. Open the address your organisation gave
you, for example `https://hearth.example.org`, and sign in. The same
account works in the phone apps, the desktop sync app and any calendar,
contacts or file app that speaks the usual standards.

## Signing in

![The sign-in page](../images/signin.png)

1. Type your username or your email address.
2. Type your password. On some sign-in pages the password field appears
   only after you select Next.
3. Select Sign in.

If you type the wrong password, Hearth makes you wait before the next
try: two wrong tries are free, then the waits grow to a minute, then
five minutes, then a day for that kind of sign-in. The browser or phone
you normally use keeps its own, more lenient count, so someone guessing
your password elsewhere does not lock you out of your own computer.

### With a passkey

If you have added a passkey (see [Passkeys](#passkeys) below), select
Sign in with a passkey, or pick the passkey from the suggestions that
appear when you click the username field. Your device asks for your
fingerprint, face or PIN, and you are signed in without a password.

### Through your organisation

When your organisation signs you in through its own system (Microsoft
Entra ID, Google Workspace, Okta and so on), the sign-in page shows a
button such as "Sign in with Contoso". Select it, sign in on your
organisation's page, and you come back to Hearth signed in. Your
password and two-factor settings are then managed by your organisation,
not by Hearth.

### Guests

If someone shared a folder with you by email and you have no account,
select Sign in with a code, type the address the share was sent to and
select Send code. Type the six-digit code from the email and select
Sign in. The email also holds a link: opening it in the same browser
signs you in at once. Opening it on another device shows the code to
type where you started, or lets you sign in on that device instead with
Sign in here.

## The second step

When two-factor sign-in is on for your account, Hearth asks for a
second proof after your password. The page shows the way you set up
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
   least ten characters.
3. Select Create account. You are signed in straight away.

If the page says "This invitation can no longer be used", the link has
expired, was already used or was withdrawn. Ask whoever invited you to
send it again.

## When two-factor is required

Your organisation can require two-factor sign-in. You may be allowed a
few sign-ins or days without it; after that, sign-in stops at a page
titled "Set up two-factor" until you set one up.

1. Choose Authenticator app, Passkey or, if offered, Emailed codes.
2. Follow the steps for that method (described under
   [Two-factor sign-in](#two-factor-sign-in) below).
3. Hearth shows your backup codes once. Save them somewhere safe, away
   from your computer, then select Continue.

If you lose every second factor, an administrator can reset your
two-factor sign-in. Hearth itself cannot recover it for you.

## Finding your way around

![Home with the header, the navigation and the main area](../images/home.png)

Every app in Hearth has the same frame:

- The header across the top. From left to right: Apps (the nine dots),
  the name of your organisation (it takes you Home), Search, the
  Copilot, Notifications, Settings and your picture.
- The navigation on the left, with the folders, calendars or views of
  the app you are in. On a phone it folds away behind the menu button.
- The main area, and on a computer a details pane on the right when you
  select something.

Apps opens the launcher: a field to find an app or a recent file, the
apps you used last, every app, and your recent files. Press Ctrl+K
(Cmd+K on a Mac) to open it from anywhere.

Your picture opens the account menu. It shows how much storage you
use, and has Manage account (your settings), Help, a choice of System,
Light or Dark appearance, and Sign out. Administrators also see
Administration there.

## Two-factor sign-in

Go to Settings, then Two-factor and passkeys.

![Settings, Two-factor and passkeys](../images/settings-two-factor.png)

### Authenticator app

1. Next to Authenticator app, select Set up.
2. Scan the QR code with an authenticator app (for example Microsoft
   Authenticator, Google Authenticator, 1Password or Bitwarden). If you
   cannot scan, copy the secret shown under the code into the app by
   hand.
3. Type the six-digit code the app shows and select Turn on.
4. Hearth shows backup codes. Select Copy, store them safely, and select
   Done.

To stop using the app, select Turn off next to it.

### Backup codes

Backup codes let you in when your phone is lost or flat. The line next
to Backup codes says how many are left. Select New codes to replace
them all; the old ones stop working at once.

### Passkeys

A passkey lets you sign in with your device's fingerprint, face or PIN
instead of typing a password, and counts as two-factor sign-in on its
own.

1. Select Add passkey.
2. Confirm on your device. Your browser may offer to keep the passkey in
   a password manager or on a security key instead.

The new passkey is named after the device, such as "Mac" or "iPhone".
Use the settings button next to it to rename it, and the bin to remove
it. Each passkey shows when it was last used.

## Changing your password

1. Go to Settings, then Password.
2. Type your current password, then the new one twice. It must be at
   least ten characters long.
3. Select Change password.

If your organisation signs you in through its own system, change your
password there instead.

## Signing out

Select your picture, then Sign out.

To see where else you are signed in, go to Settings, then Sessions. Each
browser and phone is listed with its address and when it was last used.
Select Sign out next to one to end it, or Sign out all other browsers.
If a device is lost or stolen, see [Privacy and security](privacy.md).

If your organisation signs people out after a period without use, a
dialog titled "Signing out" counts down the last minute. Select Stay
signed in to keep working.

## Next steps

- [Files](files.md): upload, organise and share your files.
- [Phone apps](phone-apps.md): Hearth on your iPhone or Android phone.
- [Settings](settings.md): your profile, appearance and time zone.
