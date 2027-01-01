# Desktop sync

A sync app keeps a folder on your computer the same as your files on
Hearth: what you change on one side appears on the other. You can:

- sync folders with a desktop sync app;
- open Hearth in your computer's file manager over WebDAV, without
  installing anything;
- see and remove the devices connected to your account.

> Note: Hearth Desktop, Hearth's own sync app for Windows, macOS and
> Linux, is being tested and is not released yet, so there is no download
> link here. Until then, use a desktop sync app or WebDAV.

> Warning: Keep a synced folder out of any other sync program's folder,
> such as OneDrive, iCloud or Dropbox, and let only one program sync it.
> Those programs take files off the disk to save space, and a second sync
> program can read that as a deletion.

## Syncing with a desktop sync app

1. Install a desktop sync app that works with Hearth for your system.
2. When it asks for a server address, type your Hearth address, for
   example `https://hearth.example.org`.
3. Your browser opens a page titled "Connect" followed by the app's name.
   Sign in if asked (with your second step, if you use one), then select
   Grant access.
4. The page says Connected. Go back to the app and choose which folders
   to sync and where to keep them on your computer.

The app gets an app password of its own, listed in Settings > App
passwords. Revoke it there to disconnect that computer.

Large files are sent in chunks, and favourites and file locks work.

### Resolving a file changed in two places

If a file was changed on two devices at once, Hearth keeps the first
change that arrives and refuses the second, so nothing is overwritten
unseen. The sync app then keeps your version as a conflict copy next
to the file. Open both, keep what you want and delete the copy.

> Note: What a sync replaces or deletes on Hearth is kept: an overwritten
> file in the file's versions, a deleted one in the trash. See
> [Files](files.md).

## How Hearth Desktop works

Hearth Desktop is in testing. This is what it does:

- **One folder.** It keeps a folder on your computer, `Hearth` in your
  home folder unless you choose another, the same as your files on
  Hearth, in both directions. It works from the tray or the menu bar.
- **Signing in** happens in your browser, on the Connect a device page
  below. The app never asks for your password.
- **Conflicts.** When a file was changed in two places, both versions
  stay, and the app lists them under Conflicts. Keep Both leaves two
  files. Keep This Copy puts the copy in the original's place and moves
  the original to your computer's trash. It is offered only when the app
  knows for certain which file is the original.
- **Many files removed at once.** The app stops and asks before it sends
  a large removal to Hearth. Allow removes them there too; Keep Files
  brings them back to your computer.
- **Files it cannot sync** are listed under Needs Attention, with the
  reason.
- **Folders shared with you again.** When someone stops sharing a folder
  and shares it again later, it comes fresh from Hearth. Your old copy is
  moved whole to `.hearthsync/recovered` in the synced folder. It is
  never uploaded or mixed with the new one.
- **Signing out or uninstalling** leaves the folder and its files on your
  computer.

On Windows the folder must be on a drive formatted as NTFS. Network
drives, and USB sticks formatted as FAT or exFAT, are refused.

## Accessing Hearth with your file manager over WebDAV

You can open Hearth as a network drive without installing anything.

> Note: WebDAV needs an app password. Your account password is not
> accepted there.

1. In Hearth, go to Settings > App passwords, type a name such as
   "Laptop" and select Create. Keep the window open: the password is
   shown only once.
2. Connect with this address, your username and the app password:

   ```
   https://hearth.example.org/remote.php/dav/files/<username>/
   ```

   - Windows: in File Explorer, right-click This PC, choose Map network
     drive, then Connect to a Web site that you can use to store your
     documents and pictures, and paste the address.
   - macOS: in the Finder, choose Go > Connect to Server and paste the
     address.
   - Linux (GNOME Files): choose Other Locations and type the address
     with `davs://` instead of `https://`.

Tools such as rclone work with the same address and an app password.

A network drive reads and writes over the network each time. It keeps no
copy on your computer.

## Connecting a device to Hearth

Hearth's own sync apps connect to your account through the Connect a
device page in your browser, never by asking for your password. The
Hearth phone app uses it today when you connect it for sync, and the
desktop app, now in testing, uses it too.

1. Start the connection in the app. Your browser opens the Connect a
   device page; sign in if asked.
2. Check the device's name and system, From (where the request came
   from) and Requested (when).
3. Select Allow, or Cancel if you did not start this.

The page then says "Connected. You can close this page." Every new device
is also announced in your notifications.

> Warning: If the page says "This request came from another network than
> this browser", make sure it really is your own device before you select
> Allow.

A request lasts two minutes and can be allowed only once.

A device without a screen of its own (a server, for example) shows a
short code and an address instead. Open the address on another computer,
type the code under Code on the device and select Connect. After five
wrong codes the device is refused and has to start again.

## Seeing and removing devices

Settings > Devices lists every device connected for sync, with its system
and when and from where it was last seen. Select Remove next to one to
disconnect it at once.

Signing out everywhere, wiping your devices (Settings > Sessions) and an
administrator resetting your password also disconnect every device.
Changing your own password does not.

> Note: Guest accounts cannot sync.
