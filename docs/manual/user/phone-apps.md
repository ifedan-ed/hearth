# Phone apps

You can use Hearth on a phone or tablet in three ways:

- in the phone's web browser, where Hearth works at phone width on its
  own;
- in the Hearth app, which adds what a browser cannot do: uploads that
  carry on in the background, scanning documents, files kept offline,
  and your Hearth contacts and calendars in the phone's own apps;
- in other apps that support the usual standards: WebDAV for files,
  CalDAV and CardDAV for calendars, contacts and tasks.

## Available apps

| App | Where to get it |
| --- | --- |
| Hearth for Android (Android 10 or later) | [Hearth Suite on Google Play](https://play.google.com/store/apps/details?id=com.danvics.hearth) |
| Hearth Talk for Android (Android 10 or later), for chats and calls | [Hearth Talk on Google Play](https://play.google.com/store/apps/details?id=com.danvics.hearth.talk) |
| Hearth and Hearth Talk for iPhone and iPad (iOS 26 or later) | Not in the App Store yet; your administrator may have them for you |
| Hearth for Windows, Mac and Linux, which syncs your files | In testing |
| Phone sync apps | Work with Hearth for files ([how](#connecting-a-phone-sync-app)) |
| DAVx5, Thunderbird and other CalDAV and CardDAV apps | Work with Hearth for calendars, contacts and tasks ([how](#connecting-a-calendar-or-contacts-app)) |

> Note: The Hearth app has no Mail. On a phone or tablet, read your mail
> in Hearth in the browser, or in the device's own mail app through
> ActiveSync when your organisation's mail server offers it. Ask your
> administrator which applies to you.

## Installing the Hearth app

- Android: open
  [Hearth Suite on Google Play](https://play.google.com/store/apps/details?id=com.danvics.hearth)
  and select Install. On the phone the app is called Hearth. Google Play
  also brings new versions.
- Android, without Google Play: see
  [Downloading the Android apps](#downloading-the-android-apps).
- iPhone and iPad: until the app is in the App Store, your administrator
  sends you a link to it. The app installs only on devices your
  organisation has registered with Apple, so your administrator registers
  your device first. Open the link in Safari on the device, select Install
  and confirm. The link works for a few days at most; when it is over, ask
  for a new one.

> Note: Hearth refuses an app version your organisation no longer
> supports. The app then shows "Update Hearth". Update it in Google Play,
> or on an iPhone or iPad ask your administrator for the newer version.

### Downloading the Android apps

These links always give the newest version:

- [Hearth for Android](https://github.com/Hearthsuite/hearth-native/releases/download/phone-apps/hearth.apk)
- [Hearth Talk for Android](https://github.com/Hearthsuite/hearth-native/releases/download/phone-apps/hearth-talk.apk)

1. If you have the app from Google Play, remove it first. Android does not
   install one over the other.
2. Open the link on the phone. When the file has downloaded, open it and
   allow the install.
3. Open the app and sign in.

To update, download the file again and open it. The
[versions and checksums](https://github.com/Hearthsuite/hearth-native/releases/tag/phone-apps)
are on the download page.

## Signing in to the app

The app signs in the same way as the web app.

1. Open Hearth. In Server, type your Hearth's address, such as
   `hearth.example.org`, and select Continue. The app asks for it only
   once.
2. Type your username or email address and your password.
3. If two-factor authentication is on, give your authenticator code, a
   backup code or a passkey.

You can also sign in with a passkey alone, or with a code sent to your
email address.

Sign in with a passkey asks for it in the app where the phone allows that.
Everywhere else it opens your server's own sign-in page: sign in there in
any way you like, check that the page names your app and device, and select
Allow. You are back in the app, signed in. If your organisation has its own
sign-in, its button opens the same page.

In Hearth Talk, with Hearth signed in on the same phone, select Continue as
and your name on Android, or Continue with Hearth on iPhone, then Allow in
Hearth.

The app stays signed in until you sign out. It signs itself out only when
you have not used it for a long time (six months unless your
organisation chose otherwise), or when you or an administrator end all
your sessions.

## Finding your way around the app

- On a phone, the bar at the bottom has Home, Files, Notes and Library,
  each when your account has that app. Settings opens from the account
  button.
- On an iPad or an Android tablet, a sidebar holds the same places. On an
  Android tablet it has Tasks too.
- Home has quick actions (upload photos, upload files, scan, new folder)
  and your recent files.
- Office documents, PDFs and books open full screen.
- Quick capture, in the New menu and in Notes, saves text, a link, photos
  or a voice note to Quick Notes, also without a connection.
- Press and hold the app's icon for Upload files, Upload photos, Scan and
  your newest file.
- On iPhone and iPad you can add the widgets Quick actions and Recent
  files. Siri and Shortcuts have New Note, Quick Note, Search, Open Recent
  File and Scan.
- Talk is not in the Hearth app. A Talk link opens Hearth Talk, the app
  for chats and calls; without it, the app offers Get Hearth Talk.

## Working with files

Files shows My files, Recent, Favourites, Shared (with you and by you),
Links and Offline. Folders open at once from the copy kept on the phone,
also without a connection, and are then refreshed from Hearth.

Each file and folder has a menu, beside the row or by pressing and
holding it. From there you can open, share, mark as a favourite, make
available offline, download or save to the phone, rename, move and delete.

- Make available offline keeps a copy on the phone and updates it when the
  file changes on Hearth. Remove download takes the copy off the phone.
- Swipe a file to the right for Make available offline, or to the left for
  Add to favourites.
- Sort a folder by Name, Date modified, Size or Kind, with Folders first if
  you like.
- Settings > Only on Wi-Fi updates offline files on Wi-Fi only. Remove all
  downloads frees the space they use.
- Changes you make without a connection are shown at once and sent when
  the phone is online again. If a folder you made offline has the name of
  a folder made on Hearth meanwhile, the two become one folder. If a
  file has taken the name, your folder is named with a number, such as
  "Reports (2)", and what you put in it goes with it.
- While the app is open, the folder on screen and the lists in Notes
  show changes made on the web or another device without a refresh.
  After the app was closed, in the background or offline, it reads them
  again when it comes back.
- Uploads and downloads carry on when you close the app.
- Search finds names on the phone as you type, then adds Hearth's own
  results.

### Resolving a file changed in two places

If a file changed on Hearth while you were changing it on the phone, the
app overwrites neither version. The transfer is marked as a conflict, and
you choose:

- Keep both: your version is saved beside the other under a new name.
- Replace: your version replaces the one on Hearth. The one on Hearth is
  kept in the file's versions.
- Discard: your change is dropped.

### Using Hearth in the Files app and file pickers

As soon as you sign in, Hearth appears as a location in the iPhone and
iPad Files app, and on Android in the Files app and in every app's file
picker. You can open, add, edit, rename, move and delete files there.

> Note: Hearth in the Mac's Finder is not released yet.

### Sending to Hearth from other apps

From any app's share sheet, choose Hearth, then Files or Note at the top.

- Files uploads to the folder you pick, and the upload carries on after the
  sheet closes. Photos and files start here.
- Note saves words, links and pictures as a page in Quick Notes. Words and
  links start here.

## Scanning documents

Scan turns paper into a PDF with the phone's camera.

1. On Home, select Scan, or choose a scan from the New menu in Files.
2. Point the camera at the page. The edges are found automatically;
   adjust the crop if needed and add more pages.
3. Save. The pages become one PDF, or one picture per page, named after
   the date and time (for example "Scan 2026-11-30 14.05").

Scans go into the folder your last scan went to. They are queued like any
upload, so scanning works without a connection.

## Adding contacts and calendars on iPhone and iPad

The Hearth app can put your Hearth contacts, calendars and task lists into
the iPhone's own Contacts, Calendar and Reminders apps. It uses an app
password made only for this, never your account password.

1. In the Hearth app, open Settings > Contacts and Calendar. The app also
   offers this once after your first sign-in.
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
at once. Remove the profile itself in the iPhone's Settings > General >
VPN & Device Management.

### Without the Hearth app

You can download the same profile from Hearth in Safari on the iPhone or
iPad:

1. Sign in to Hearth in Safari and go to Settings > App passwords.
2. Next to Phone profile, select Download. Hearth may ask for your
   password first.
3. If you have mailboxes on your organisation's mail server, they are
   listed, all ticked. Untick any you do not want on the phone, then
   select Download.
4. Safari asks to allow the download. Allow it, then install the profile
   as in step 3 above.

The profile adds your contacts, calendars and task lists, and each
ticked mailbox as an account in the iPhone's Mail app. A profile holds at
most 20 mailboxes: if you have more, the first 20 are ticked and you can
swap others in. A mailbox somebody else gave you access to is left out once
it no longer takes the password you connected it with. The download link works once and for ten minutes.

To stop, revoke the "Contacts and calendars (iPhone)" password in
Settings > App passwords. Contacts, calendars and the profile's mail
accounts stop working at once.

## Adding contacts and calendars on Android

The Hearth app adds a Hearth account to Android, so no other app is
needed.

1. In the Hearth app, open Settings > Contacts and Calendar and select
   Add.
2. Allow access to contacts and calendars when Android asks.
3. A Hearth account appears in Android's Settings > Passwords and
   accounts.

Your contacts and calendars then show in Google Contacts, your phone's
calendar app and any other contacts or calendar app. Changes you make on
the phone are sent at once. Changes made on Hearth arrive while the
Hearth app is open, within the hour otherwise, or straight away with
Sync now.

> Note: Android has no place of its own for tasks. If you install
> OpenTasks, your Hearth task lists sync into it as well; without it,
> tasks stay on Hearth.

Selecting Remove, or signing out of the app, takes the account and the
contacts and calendars it brought off the phone.

## Mail on Android

Your Hearth Mail address can go into the Gmail app on Android, with no
other app.

1. In Hearth, go to Settings > App passwords and select Set up Android.
2. Type a Device name, such as "Pixel", and select Create. Confirm your
   password if Hearth asks.
3. Hearth shows your Email, the Server and a Password, each with a copy
   button.
4. In the Gmail app, add an account and choose Exchange and Office 365.
   Enter the email address and the password. If the app asks for a
   server, enter the one Hearth showed.

> Note: The password is shown only once. To stop the phone reading your
> mail, revoke it under Settings > App passwords.

Set up Android shows only when you have a Hearth Mail address and your
administrator has connected Hearth Mail.

## Using other apps

### Connecting a calendar or contacts app

Any app that supports CalDAV and CardDAV, such as DAVx5 or Thunderbird,
works with Hearth.

1. In Hearth, make an app password for the app in Settings > App
   passwords (see [App passwords](settings.md#app-passwords)).
2. In the app, add a CalDAV or CardDAV account with your Hearth address
   (for example `https://hearth.example.org`), your username and the app
   password.

Most apps find your calendars and address books from the address alone.
If one asks for the full address, use
`https://hearth.example.org/remote.php/dav/`.

### Connecting a phone sync app

A phone sync app that works with Hearth syncs your files.

1. In the sync app, add an account with your Hearth address.
2. The app opens a browser page titled "Connect" followed by the app's
   name. Sign in if asked, then select Grant access.
3. The page says Connected. Go back to the app.

The app gets its own app password, listed in Settings > App passwords.

## Opening Hearth links in the app

An app opens the links of the servers it was built for. The apps in the
stores are built for the Hearth of their makers: links of any other server
open in the browser. With an app your organisation built for its own
server, Hearth links you open on the phone (a public link, a folder or
file, a Talk room, Calendar) open in the app. Sign-in pages, Mail and
administration stay in the browser.

## Notifications

Once you are signed in, the Hearth app asks whether it may show
notifications. Allow it to get Hearth's notifications, the ones under
the bell, on the phone also when the app is closed. The app's bell
shows the same list as the web's: what you read or clear on one device
is read or cleared on the others.

A notification you swipe away on the phone is marked read on your other
devices and on the web. It is not deleted: you still find it under the
bell.

Hearth Talk rings for calls the same way, also when the app is closed,
with the phone's own call screen.

## Reporting a problem

Settings > Report a problem sends your administrator what you write under
What went wrong? and the app's error codes, never a file's name or content.

## Securing a lost phone

If your phone is lost or stolen, sign it out from a computer: go to
Settings > Sessions and select Sign out beside it, or Wipe all my
devices. With a wipe, the Hearth app deletes its copy of your files, keys
and cache the next time it connects. See
[Wiping a lost or stolen device](privacy.md#wiping-a-lost-or-stolen-device).
