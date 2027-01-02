# Passwords

Passwords is a password manager. It keeps logins, cards, identities and
secure notes in a vault that only you can open. It works with
Bitwarden's apps and browser extensions too, so the same vault fills in
passwords on your phone and in your browser.

The vault is encrypted and decrypted in your browser. Hearth's server
passes the encrypted items along and never sees them in the clear.

> Note: Passwords is in the launcher only when your administrator has
> set it up.

## Setting up your vault

The first time you open Passwords, it asks you to set up the vault.

1. Choose a Vault password and type it again under Repeat the vault
   password. Make it long, and different from your Hearth password.
2. Leave Unlock with Hearth's sign-in ticked if you want the vault to
   open without the vault password while you are signed in to Hearth.
3. Select Create vault.

> Warning: Keep the vault password somewhere safe. Bitwarden's apps
> always ask for it, and if you turn off Unlock with Hearth's sign-in it
> is the only way in. An administrator cannot reset it for you.

## Unlocking and locking the vault

When the vault is locked, Passwords shows Unlock with Hearth's sign-in
(if it is on) and Unlock with vault password.

The vault locks again when you select Lock at the foot of the
navigation, when you close or reload the tab, and after the time without
use set in Passwords settings > Lock after. Time the computer was asleep
counts too.

> Note: Unlock with Hearth's sign-in keeps the vault key sealed on the
> server with Hearth's own key, so whoever runs the server could open
> such a vault. If that matters to you, turn it off in Passwords
> settings > Unlocking and use the vault password alone.

## Adding an item

1. Select New item and choose Login, Secure note, Card or Identity.
2. Give it a Name and fill in its fields. For a login: User name,
   Password, Websites (with Add website) and, if the site uses one, an
   Authenticator key (TOTP).
3. Add a Folder, tick Favourite, write Notes, and add Custom fields
   (Text, Hidden or Yes or no) with Add field.
4. Select Save.

Next to the password field, Generate a password fills in a new one.

Each time a login's password changes, the old one goes into its Password
history. The last five are kept.

## Using one-time codes

When a login has an Authenticator key, Passwords shows its One-time code
with a countdown, ready to copy. The key can be the secret itself, an
otpauth:// address from a QR code, or a Steam key.

## Copying a password

Each field has a copy button. Passwords and hidden fields stay as dots
until you show them.

Copied values are cleared from the clipboard after the time set in
Passwords settings > Clear copied values. If you are in another window
then (or use Safari, which lets a page change the clipboard only when you
press something on it), the value is cleared as soon as you come back to
Hearth or press anything on the page.

## Attaching a file to an item

Open an item and select Attach a file to keep a file with it, such as a
recovery document. Attachments are encrypted like the rest of the item.

## Finding items

The navigation has All items, Favourites, the Types (Logins, Secure
notes, Cards, Identities), your Folders, the Organisations you belong
to, and Trash.

Type in Search the vault above the list to find items as you type. While
the vault is unlocked, Hearth's search box in the header finds them too.

## Organising items in folders

To make a folder, select the plus next to Folders. Folders nest by name:
a folder called "Bank/Cards" appears inside "Bank".

## Restoring a deleted item

Deleted items go to Trash. Select Restore to bring one back, or Delete
for good to remove it.

## Generating a password

Select Generator in the navigation, or the generator next to a password
field.

- Password: choose the Length, Digits at least, Special at least, and
  Avoid look-alikes (letters such as l and 1).
- Passphrase: choose the number of Words, the Separator, and whether to
  Capitalise and Include a number.

Select Generate again for another, Copy to copy it, or Use to put it in
the password field.

## Sharing passwords through an organisation

To share passwords with others, make an organisation and put the shared
items in its collections.

1. Select the plus next to Organisations, give it a Name and the name of
   the First collection, and select Create.
2. Open the organisation, select Add people, find people (or a Whole
   team) and select Add. Only people who have set up their vault can be
   added; others show as Waiting.
3. For each member, choose a Role (Owner, Admin, Manager or User) and
   the Collections they may use, with Can edit, Can view, or Can view,
   not passwords. With the last, hidden fields stay hidden too.
4. To share an item, open it, choose Move to organisation, and pick the
   collection.

Members see the organisation's items in their vault. Leave organisation
takes you out of it, and its owner can Delete organisation.

## SSH keys, bank accounts, driving licences and passports

Bitwarden's apps make these. They show in Passwords too, under Types, and
you can change them here (an SSH private key only in the app).

## Using Bitwarden's apps

You can use the official Bitwarden apps for phones and computers, and
Bitwarden's browser extensions, with your Hearth vault.

1. In Passwords settings, look under Bitwarden apps for the Server and
   your Sign-in name.
2. In the Bitwarden app, choose to sign in to a self-hosted server and
   paste the Server address.
3. Sign in with the Sign-in name and your vault password.

If two-step login is on (see below), the app also asks for a code from
your authenticator app or your security key.

If you delete your account in a Bitwarden app, the vault and everything in
it are gone. Passwords then says that your old vault was deleted and asks
you to set up a new one.

## Enabling two-factor for the vault

Passwords settings > Two-factor has two separate choices. Both are off
until you turn them on.

- Require two-factor to unlock with Hearth's sign-in: the vault opens
  with your Hearth sign-in only if that sign-in used two-factor. This
  needs two-factor on your Hearth account first (Settings > Two-factor
  and passkeys).
- Two-step login in Bitwarden apps: Bitwarden's apps ask for a second
  step after the vault password. Use an Authenticator app, Security keys
  (up to five, passkeys too), or both.

When you turn two-step login on, Passwords shows a Recovery code once.
If the code could not be read, two-step login is on all the same: select
Try again to see it.

> Warning: Write the recovery code down. It is the only way into
> Bitwarden's apps if you lose your second factor.

To add a security key, select Add a key. Passwords opens a tab on the
vault's own address, because Bitwarden's apps check the key there.
Follow the steps in that tab, then return.

## Importing and exporting items

In Passwords settings:

- Import reads passwords exports (JSON without a password, or CSV) and
  exports from Bitwarden (JSON, password-protected JSON,
  JSON encrypted for the same account, or CSV). Choose the file, give its
  password if it has one, and select Import.
- Export writes your vault in Bitwarden's JSON format, With a password
  or Not encrypted.

> Warning: A file that is Not encrypted holds every password in plain
> text. Delete it as soon as you have used it.

## Changing the vault password

1. In Passwords settings, select Change vault password.
2. Type the Current vault password, then the new one twice.
3. Save.

Bitwarden's apps ask for the new password the next time they unlock.
