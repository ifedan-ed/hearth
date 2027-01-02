# Encrypted folders

Hearth can encrypt a folder in two ways:

- Encrypted at rest: the files are stored encrypted on the server, each
  with its own key, and Hearth holds the keys. This protects against
  stolen disks, leaked backups and storage providers. Previews, search,
  sharing, Office and the sync apps all keep working.
- End to end: files and their names are encrypted in your browser before
  they are uploaded. Only you and the people you share the folder with
  hold the keys. Hearth stores only scrambled data and cannot open it,
  and neither can your administrator.

> Note: End-to-end encryption has not been independently reviewed yet.

## Encrypting a folder at rest

1. Open the folder's details (Folder details, or Details from its menu).
2. Open the Encryption section.
3. Click Encrypt at rest.

The files already in the folder are encrypted in the background. The
section shows how many are done.

To undo it, click Turn off. The files are then decrypted on the server in
the background.

To encrypt all your files at rest, go to Settings > Encryption and use
All my files, at rest.

## Setting up your keys

End-to-end folders need your own keys. You set them up once.

1. Go to Settings > Encryption.
2. Under End-to-end encryption keys, type a passphrase of at least ten
   characters twice, then click Set up keys.
3. Hearth shows your recovery key once. Write it down or store it in a
   password manager, tick I have kept my recovery key, and click Done.

Your passphrase unlocks your keys on this device. Hearth never receives
it and cannot reset it.

> Warning: If you forget the passphrase, only the recovery key opens your
> encrypted files. If you lose both, nobody can open them.

The settings also show your key's Fingerprint. People you share with can
compare it with what their screen shows for you.

### Unlocking your keys

Your keys are unlocked for one browser tab at a time. When you open an
end-to-end folder in a new tab, Hearth asks for your Encryption
passphrase; click Unlock. If you forgot it, click Use the recovery key
and type that instead.

### Changing the passphrase

In Settings > Encryption, click Change passphrase. Type the current
passphrase (or click Forgot it: use the recovery key) and the new one,
then click Save passphrase.

### Replacing your keys

Make new keys replaces your keys entirely.

> Warning: New keys cannot open what the old ones encrypted. Folders
> shared with you must be shared again, and your own end-to-end folders
> become unreadable. Use it only if your keys were exposed.

## Creating an end-to-end folder

A folder can only be made end to end while it is empty.

1. Make a new folder (New > New folder).
2. Open its details and the Encryption section.
3. Click Encrypt end to end, unlock your keys if asked, then click Turn
   on end-to-end encryption.

If your organisation's policy suggests or requires encryption, the New
folder dialog has an End-to-end encrypted switch instead, and the folder
is encrypted from the start.

Inside the folder, use Upload to add files and New folder for folders
within it. Each file is encrypted on your device as it goes up. Rename,
Delete and Download are in each row's menu.

### Opening files

Click a file to open it. It is decrypted in your browser and shown there;
nothing readable is sent to Hearth. These open in place:

- pictures, with Previous and Next through the folder's pictures;
- PDFs;
- text, code and Markdown, up to 10 MB;
- sound and video.

Clicking any other file, such as a Word document, decrypts it and
downloads it.

To change a text or Markdown file, open it, click Edit, make your changes
and click Save. The file is encrypted again on your device before it is
saved. If someone else saved it meanwhile, Hearth asks which text to keep.

Sound and video play as they download, at any size. Pictures and PDFs open
up to 100 MB; download larger ones to see them.

> Note: In a private window, and in some apps' built-in browsers, sound
> and video must be decrypted whole before they play, so the 100 MB limit
> applies to them too.

If Hearth says that a file does not open because it was changed or
damaged, or the key is wrong, its content is not what was encrypted. Look
in your own copies for it.

### Sending a file to a chat

Choose Send to a chat from the file's menu and pick a chat. A copy goes
into the chat, encrypted, up to 25 MB; the file itself stays as it is, and
nobody gets access to the folder. Only Encrypted chats are listed.

### What does not work in end-to-end folders

Because the server cannot read the files, these are not available there:

- server previews and thumbnails: the list shows icons only;
- search and the Copilot;
- opening or editing in Office: Word, Excel and PowerPoint files are
  downloaded;
- editing and signing PDFs, and Export PDF and dictation for Markdown;
- pictures and links to other files written in a Markdown file;
- web pages (HTML) working: their text is shown;
- compressing and extracting archives;
- the desktop and phone sync apps;
- moving the folder into a space's library, unless the library was once a
  team folder;
- adding files by WebDAV or any program without your keys: Hearth refuses
  a file there that is not encrypted.

## Sharing an end-to-end folder

End-to-end folders are shared with people only, not with groups, teams
or plain links. The person must have set up their own keys.

1. In the folder that holds it, click Share on the folder's row (or open
   its details and the Sharing section). Unlock your keys if asked, then
   pick the person in Share with.
2. Hearth shows their key fingerprint and asks whether to share. If you
   can, check the fingerprint with them by another channel, such as a
   call.
3. Click Share.

When you remove someone, the folder gets a new key for everything added
after that.

> Note: Someone you removed may still have copies of what they could open
> before.

## Creating links to end-to-end files

You can make a public link to a file or folder in an end-to-end folder.
The key is in the part of the link after the `#`, which browsers never
send to the server, so the server still cannot read anything.

1. Choose Share link from a row's menu, or click the link button at the
   top of the folder to share the folder itself.
2. Set a Password if you want one (the person then needs both the link
   and the password), an end date in Ends, and whether to Allow
   download.
3. Click Create link and copy the Link address.

People who open the link see pictures, PDFs, text, code, sound and video
in their browser and the names in a folder, and can download when you allowed
it.

To copy the address of an older link again, open the links and click
Copy on it; Hearth rebuilds the address from the folder's keys.

Revoke link (the bin on the link) ends it at once. Removing someone from the folder ends
the links into it.

> Note: Your organisation's link rules (required password, end dates,
> links off) apply here too.
