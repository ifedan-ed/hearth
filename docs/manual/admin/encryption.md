# Encryption and the master key

Hearth has two levels of file encryption, both turned on by the people
who own the files, and one key that you as the administrator must look
after: the master key.

This page covers:

- the two levels of encryption;
- what Administration shows about them;
- keeping and changing the master key;
- giving one account or team folder a new key.

> Warning: Hearth's encryption has not been independently reviewed yet.
> Treat end-to-end encryption as a preview until it has.

## Levels of encryption

Encrypted at rest: every file in the folder is stored encrypted
(AES-256-GCM in 1 MiB chunks), each file with its own key. The file keys
are wrapped by the owner's key, which the master key protects. This
protects against a stolen disk, a leaked backup or a storage provider
reading the files. Previews, search, sharing, WebDAV and the sync apps
keep working, because the server can still decrypt.

End to end: files and their names are encrypted in the browser before
upload. The server keeps random names and sealed bytes and cannot read
them, so it cannot make previews, search them, open them in Office or
pass them to the Copilot. Each person sets up their own keys in
Settings > Encryption, with a passphrase and a recovery key shown once.

> Warning: You cannot open end-to-end files, and you cannot recover them
> for someone who has lost both their passphrase and their recovery key.

People turn either level on for a folder in the folder's details, or for
their whole account in Settings > Encryption. For what people see, see
[Encrypted folders](../user/encrypted-folders.md).

## Viewing encryption in Administration

Administration > Encryption shows how many folders or accounts are
encrypted at rest, how many folders are end to end, and how many are
being converted now. Turning encryption at rest on or off for a folder
converts the files already there in the background.

When an account is deleted, its key goes too, so that its files cannot be
opened from an old backup either. Hearth first looks through every stored
file for any that left the account's encrypted folders and still needs the
key, and converts it. This runs in the background (`files.crypt_keys` in
Administration > Jobs); until it is done, the key stays.

Under Speed on this device, select Measure to time end-to-end encryption
in your browser, which tells you whether people's computers will notice
it. You can open other pages of Hearth meanwhile: the result is there
when you come back, until you reload Hearth.

![Administration, Encryption.](../images/admin-encryption.png)

Hearth never forces encryption at rest on everyone. You can, however,
make new top-level folders end to end by default, or require it, for
everyone or for some groups, in Administration > Security. See
[Security policies](security-policies.md).

## Creating the master key

The master key is the file `MASTER_KEY_FILE` points to: 32 random bytes,
written as 64 hex characters or in base64. Make it once, at install. To
create it, run:

```sh
(umask 077 && set -C && openssl rand -hex 32 > secrets/master.key)
```

It seals every secret Hearth keeps in the database:

- the keys that protect files encrypted at rest;
- two-factor secrets;
- passwords and tokens for external storage, mailboxes and backup
  targets;
- other sealed values, such as sync and link secrets.

> Warning: Without the master key none of these can be read. Files
> encrypted at rest are lost, and people must set up two-factor sign-in
> and reconnect their storage again.

### Keeping the master key safe

Keep the master key:

- readable only by the container (mode 600, owner 65532), mounted
  read-only;
- out of the backups of the data, so that a stolen backup does not
  carry its own key;
- copied somewhere safe and offline, or kept by Hearth's backup as a
  copy encrypted to an age key you hold ([Backups and
  restore](backups.md#keeping-a-copy-of-the-master-key)).

## Changing the master key

Change the master key if you think it has leaked.

`hearth crypt reseal` moves everything sealed with the master key: the
keys of files encrypted at rest, two-factor secrets, external storage,
mailbox and backup target passwords, vault keys, signing keys, single
sign-on secrets and Talk's sealed copies. What it cannot move is short
lived and made again by itself: links to set up a calendar and contacts
profile, archive jobs waiting with a password, and sync cursors (the
apps read the folder again). In mails sent after the change about
bookings made before it, the link to change or cancel does not open; the
link in the mail from before still does. Signed-in sessions and passwords are not
touched.

1. Make a new key file next to the old one, for Hearth's user:

   ```sh
   (umask 077 && set -C && openssl rand -hex 32 > secrets/master.key.new)
   sudo chown 65532:65532 secrets/master.key.new
   ```

2. Stop Hearth, and `hearth-jobs` too if you run it:

   ```sh
   docker compose stop hearth
   ```

3. Move the sealed secrets over to the new key, in a one-off container
   that is given the new key as its master key:

   ```sh
   docker compose run --rm -T -e MASTER_KEY_FILE=/run/hearth/master.key.new \
     -v "$PWD/secrets/master.key.new:/run/hearth/master.key.new:ro" \
     hearth crypt reseal --old-master-key-file /run/hearth/master.key
   ```

   It prints how many values were moved, per kind. It can be run again
   safely: values already on the new key are left as they are. If any
   value opens with neither key, it says where and exits with an error;
   the rest are moved all the same.

4. Replace the old file with the new one, and start Hearth again. Keep
   the old one until you have checked, then delete it:

   ```sh
   sudo mv secrets/master.key secrets/master.key.old
   sudo mv secrets/master.key.new secrets/master.key
   docker compose up -d --wait
   ```
5. Update the master key copy in your backups.

## Giving one account or team folder a new key

You can give one person's files, or one library that was a team folder,
a new at-rest key and re-encrypt everything under it (files, versions
and trash). Use it when you suspect one owner's key, rather than the
master key, has leaked.

To rotate the key of a user or a team folder, run:

```sh
docker compose exec -T hearth /hearth crypt rotate --owner home:<user id>
docker compose exec -T hearth /hearth crypt rotate --owner tf:<team folder id>
```

`home:` takes the user's id, `tf:` the team folder's id.
