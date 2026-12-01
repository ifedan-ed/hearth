# Phone apps

You can use Hearth on a phone in three ways: in the phone's web
browser, in the Hearth app, or through other apps that speak the usual
standards (WebDAV for files, CalDAV and CardDAV for calendars and
contacts). The web app works at phone width on its own; the Hearth app
adds what a browser cannot do, such as uploads that go on in the
background, scanning documents and your phone's own Contacts and
Calendar.

## What is available

| App | State |
| --- | --- |
| Hearth for iPhone and iPad (iOS 26 or later) | Available from your administrator, not in the App Store yet |
| Hearth for Android (Android 10 or later) | Available from your administrator, not on Google Play yet |
| Hearth for Mac | Not released yet |
| Hearth for Windows and Linux | Not released yet |
| The Nextcloud phone apps | Work with Hearth for files |
| DAVx5, Thunderbird and other CalDAV and CardDAV apps | Work with Hearth for calendars, contacts and tasks |

## Installing the Hearth app

Until the app is in the stores, your administrator gives it to you from
Hearth's own download page.

- Android: you get the app as an APK file to download. When you open
  it, Android asks whether your browser may install apps; allow it for
  this install, then select Install. Later versions update from inside
  the app.
- iPhone and iPad: the app installs only on devices your organisation
  has registered with Apple. Your administrator registers your device
  and sends you an install link, which works for 15 minutes. Open it in
  Safari on the device and confirm the install.

Hearth refuses an app version your organisation no longer supports. The
app then shows "Update Hearth"; install the newer version the same way.

## Signing in

The app signs in the same way as the web app.

1. Open Hearth. The app already knows your organisation's address.
2. Type your username or email address and your password, then your
   authenticator code, a backup code or a passkey if two-factor sign-in
   is on. You can also sign in with a passkey alone, or with a code sent
   to your email address.

The app stays signed in until you sign out. It is signed out by itself
only when you have not used it for a long time (six months unless your
organisation chose otherwise), or when you or an administrator end all
your sessions.

## Finding your way around

- On a phone, the bar at the bottom has Home, Files, Library, Talk and
  Mail. Settings opens from the account button.
- On an iPad or an Android tablet, a sidebar holds the same places.
- Home has quick actions (upload photos, upload files, scan, new folder)
  and your recent files.
- Library, Talk and Mail are Hearth's web pages shown inside the app.
  Office documents, PDFs and books open full screen in Hearth's own
  editor and reader.

## Files

Files shows My files, Recent, Favourites, Shared (with you and by you),
Links and Offline. Folders open from the copy kept on the phone at
once, also without a connection, and are then refreshed from Hearth.

Each file and folder has a menu (beside the row, or press and hold) to
open, share, mark as a favourite, keep offline, download or save to the
phone, rename, move and delete.

- Keep offline keeps a copy on the phone and updates it when the file
  changes on Hearth.
- Changes you make without a connection are shown at once and sent when
  the phone is online again.
- Uploads and downloads go on when you close the app.
- Search finds names on the phone as you type, then adds Hearth's own
  results.

### When a file changed in two places

If a file changed on Hearth while you were changing it on the phone,
the app does not overwrite either version. The transfer is marked as a
conflict, and you choose:

- Keep both: your version is saved beside the other under a new name.
- Replace: your version replaces the one on Hearth. The one on Hearth is
  kept in the file's versions.
- Discard: your change is dropped.

### Hearth in the Files app and in pickers

As soon as you sign in, Hearth appears as a location in the iPhone and
iPad Files app, and on Android in the Files app and in every app's file
picker. You can open, add, edit, rename, move and delete files there.
Not released yet: Hearth in the Mac's Finder.

### Sending to Hearth

From any app's share sheet, choose Send to Hearth, pick a folder, and
the file or text is uploaded there. The upload goes
on after the sheet closes.

## Scan

Scan turns paper into a PDF with the phone's camera.

1. On Home, select Scan, or choose a scan from the New menu in Files.
2. Point the camera at the page. The edges are found by themselves;
   adjust the crop if needed and add more pages.
3. Save. The pages become one PDF, or one picture per page, named after
   the date and time (for example "Scan 2026-11-30 14.05").

Scans go into the folder your last scan went to. They are queued like
any upload, so scanning works without a connection.

## Contacts and Calendar on iPhone and iPad

The Hearth app can put your Hearth contacts, calendars and task lists
into the iPhone's own Contacts, Calendar and Reminders apps. It uses an
app password made only for this, never your account password.

1. In the Hearth app, open Settings, then Contacts and Calendar. The app
   also offers this once after your first sign-in.
2. Select Add. Safari opens and downloads a configuration profile.
3. Open the iPhone's Settings app. Select Profile Downloaded near the
   top, then Install, and enter your device passcode.
   The install screen shows Verified with your server's name when your
   administrator has profile signing set up, and Unsigned otherwise.
   Both install the same accounts.
4. Back in Hearth, the screen changes from Downloaded to Added once the
   iPhone has signed in with the new password.

Your address books, calendars and task lists then appear in Contacts,
Calendar and Reminders, and changes go both ways.

To stop, select Remove in the Hearth app. The app password stops working
at once. Remove the profile itself in the iPhone's Settings, General,
VPN & Device Management.

## Contacts and Calendar on Android

The Hearth app adds a Hearth account to Android, so no other app is
needed.

1. In the Hearth app, open Settings, then Contacts and Calendar, and
   select Add.
2. Allow access to contacts and calendars when Android asks.
3. A Hearth account appears in Android's Settings, Passwords and
   accounts.

Your contacts and calendars then show in Google Contacts, your phone's
calendar app and any other contacts or calendar app. Changes you make on
the phone are sent at once; changes made on Hearth arrive within the
hour, or straight away with Sync now.

Android has no place of its own for tasks. If you install OpenTasks,
your Hearth task lists sync into it as well; without it, tasks stay on
Hearth.

Remove, or signing out of the app, takes the account and the contacts
and calendars it brought off the phone.

## Other apps

### Calendars and contacts

Any app that speaks CalDAV and CardDAV, such as DAVx5 or Thunderbird,
works with Hearth.

1. In Hearth, make an app password for the app (Settings, App
   passwords; see [Settings](settings.md#app-passwords)).
2. In the app, add a CalDAV or CardDAV account with your Hearth address
   (for example `https://hearth.example.org`), your username and the app
   password.

Most apps find your calendars and address books from the address alone.
If one asks for the full address, use
`https://hearth.example.org/remote.php/dav/`.

### The Nextcloud apps

The Nextcloud phone app works with Hearth for files.

1. In the Nextcloud app, add an account with your Hearth address.
2. The app opens a browser page titled "Connect" followed by the app's
   name. Sign in if asked, then select Grant access.
3. The page says Connected; go back to the app.

The app gets its own app password, listed in Settings, App passwords.

## Links

When the Hearth app is installed, Hearth links you open on the phone
(a public link, a folder or file, a Talk room, Mail, Calendar) open in
the app. Sign-in pages and administration stay in the browser.

## Notifications

Not released yet: push notifications in the Hearth app. Until then,
your notifications are under the bell in the web app.

## A lost phone

If your phone is lost or stolen, sign it out from a computer: Settings,
Sessions, and select Sign out beside it, or Wipe all my devices. With a
wipe, the Hearth app deletes its copy of your files, keys and cache the
next time it connects. See [Privacy and security](privacy.md).
