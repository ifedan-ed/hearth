# Storage

Hearth keeps files in one primary store, either a folder on the server
or an S3 bucket. The database holds only what Hearth knows about each
file (its id, size, versions and shares); the bytes stay in the store.
Folders from other systems can be mounted beside it as external storage.

This page covers:

- choosing and configuring the primary store;
- setting quotas;
- trash and versions;
- limits on uploads from links and on archives;
- adding external storage.

## Choosing the primary store

You choose the kind of store when you install Hearth.

> Warning: Hearth cannot move an existing installation from one kind of
> store to the other. Choose before people start uploading files.

### Configuring a folder on the server

To keep files in a folder, set:

```yaml
STORAGE: local
STORAGE_DIR: /data/files
```

The folder must belong to the user the container runs as (65532). Hearth
keeps a small file named `.hearth-store` at its top. Do not delete it: it
is how Hearth tells its store from an empty folder. If the disk that
holds the folder is not mounted when Hearth starts, Hearth finds no such
file, does not start, and says so in its log, instead of recording every
file as deleted. Mount the disk and start it again. (Only if the files
are truly gone and you want to go on without them: create an empty file
of that name in the folder.) A bucket carries the same file.

The disk must tell capital and small letters apart in file names, as the
usual Linux disks do. The usual disk of a Mac does not: for it `a.txt`
and `A.txt` are one file, while Hearth treats them as two. Do not keep
Hearth's files on such a disk.

Files are kept as plain files and folders under it:

```
users/<id>/files/...         a person's files
teamfolders/<id>/files/...   a library that was a team folder
sites/libraries/<id>/files/  a space's document library
versions/<file id>/<version>   older contents
trash/<trash id>             deleted items
uploads/<id>/...             uploads in progress
previews/<file id>/...       thumbnails
```

Hearth compares the files with its records every `FILES_SCAN_MINUTES`
(15 by default), so a file placed or changed under a person's folder by
other means shows up within that time.

> Note: Prefer uploading through Hearth. Changes made directly on disk
> skip the virus scan and the activity feed.

### Configuring an S3 bucket

To keep files in an S3 bucket, set:

```yaml
STORAGE: s3
S3_ENDPOINT: s3.example.org
S3_BUCKET: hearth
S3_ACCESS_KEY: hearth
S3_SECRET_KEY_FILE: /run/hearth/s3-secret
# optional
S3_REGION: eu-central-1
S3_PREFIX: production
S3_USE_SSL: "true"
S3_PATH_STYLE: "true"
```

Any S3-compatible service works: MinIO, Ceph, Backblaze B2, Scaleway or
AWS. `S3_PATH_STYLE` is on by default; turn it off for services that
only accept bucket names in the host name.

Use S3 when you run several Hearth servers behind a load balancer, as on
Kubernetes, since every server must see the same files.

> Note: Hearth's own backup and `hearth backup restore-server` restore
> the file store into `STORAGE_DIR` only. With S3, back the bucket up
> with your storage provider's tools ([Backups and restore](backups.md)).

## Setting quotas

A quota limits how much a person's files may take. A person's quota is
their own if they have one, else the largest quota of their groups, else
the default quota; with none of these, there is no limit.

- The default quota: Administration > Users, Default quota.
- A group's quota: Administration > Groups, open the group, Quota (GB).
- A person's own quota, or their own No limit: Administration > Users,
  open the person, Quota.

[Users and groups](users.md#setting-a-quota) has the steps.

When a person reaches the quota, uploads and saves are refused with
"Not enough storage space" until they make room. This holds everywhere
files are written: the web, the sync apps, WebDAV, Photos and mail
attachments saved to files. What others save into a folder the person
shared counts against the person's quota.

Libraries of spaces have quotas of their own, set in Administration >
Spaces.

## Managing trash and versions

Two settings apply to everyone:

| Setting | Default | Meaning |
| --- | --- | --- |
| `TRASH_DAYS` | 30 | Deleted items are kept this many days, then removed for good |
| `MAX_VERSIONS` | 50 | Versions kept per file, after thinning |

Versions saved close together are thinned: one every
2 seconds for the first 10 seconds, one every 10 seconds for the first
minute, one a minute for the last hour, one an hour for the last day, one
a day for the last month and one a week after that, up to
`MAX_VERSIONS`. A
version someone has named is never thinned.

> Note: A retention policy or a legal hold can keep trash and versions
> longer than these settings for some people ([Retention and legal
> hold](retention.md)).

## Limiting uploads from links and archives

People can ask the server to download a file from a link (New > From a
link… in Files), and can extract archives. Two sections in
Administration (Files, and Archives) limit how much one of these may bring in. A person's
quota applies under both.

To change the largest download from a link:

1. Open Administration > Files.
2. Under Uploads from links, type the Largest download in GB (5 GB by default).
3. Click Save.

To change the limits on extracting an archive, open Administration >
Archives, change any of these, and click Save:

- Largest extraction: all the files of one archive together, in GB
  (10 GB by default).
- Most files: how many files and folders one archive may make (100,000
  by default).
- Largest growth: how many times larger than the archive its contents
  may be (200 by default; judged past the first 10 MB). This stops
  archives built to fill the disk.

Save appears once you change a value.

Links to addresses on your own network are refused unless
[FILES_LINK_ALLOW_PRIVATE](configuration.md#files_link_allow_private) is
on.

## Adding external storage

External storage shows a folder from another system inside Hearth's
Files, next to a person's own files. The files stay where they are;
Hearth reads and writes them on each request.

External storage can be added in two places:

- Administration > External storage: for everyone, or only for chosen
  groups (Only for groups).
- Settings > External storage: each person adds their own. People
  cannot add a server folder.

Storage on your own network (a NAS, a file server) can only be added in
Administration. What a person adds for themselves must be on the
internet: Hearth refuses to connect their mount to a private or local
address, so nobody can use a mount to read services inside your network.
The same holds for the targets of people's own backups.

![Adding a mount in Administration, External storage.](../images/admin-external-storage.png)

To add a mount:

1. Click Add storage.
2. Type the Folder name it will have in Files.
3. Choose the Kind and fill in its fields.
4. Turn on Read-only if people should not change anything there.
5. Click Save. For Google Drive, OneDrive and Dropbox, click Save and
   connect and sign in to the account at the provider.
6. Click Check to test the connection.

Passwords, keys and tokens are stored sealed with the master key.

### Kinds of external storage

| Kind | Fields |
| --- | --- |
| Server folder | Folder on the server: an absolute path inside one of `EXTERNAL_LOCAL_ROOTS` (admins only) |
| Amazon S3 or compatible | Endpoint, Bucket, Access key, Secret key; Region, Folder in the bucket, HTTPS and Path-style addresses as needed |
| SMB / Windows share | Host, Share, Username; Port, Folder in the share, Domain and Password as needed |
| SFTP | Host, Username, a Password or a Private key (with its Key passphrase), and the Host key fingerprint (SHA256) |
| FTP / FTPS | Host, Username, Password; TLS (FTPS) for an encrypted connection |
| WebDAV | Address; Username and Password if the server asks |
| Hearth or compatible server | Server address, Username, App password; Folder for a part of the account |
| Google Drive, OneDrive, Dropbox | Client ID and Client secret of an OAuth client you register with the provider, then the connection |

For the OAuth providers, register a client in the provider's developer
console with this redirect address:

```
https://hearth.example.org/api/v1/mounts/oauth/callback
```

> Warning: Accept any host key (SFTP) and Accept any certificate (FTP,
> WebDAV, Hearth or compatible server) turn off the checks that protect the connection.
> Use them only for a test server on your own network.

Names that SMB and OneDrive refuse (with `: * ? " < > |`) are stored
the way macOS stores them and shown as typed.

### Mounting server folders

An admin can mount a folder that is on the Hearth server itself, for
example a share of old project files. First list the folders that may be
mounted:

```yaml
EXTERNAL_LOCAL_ROOTS: /srv/archive,/srv/media
```

Mount them into the container at the same paths, and give the container
user read access (and write access unless the mount is read-only). An
admin can then mount those folders or any folder inside them. Nothing
outside the listed roots can be mounted.

### Limits of external storage

- Files on external storage are not encrypted by Hearth and are not in
  Hearth's backup.
- Personal backups leave them out.
- Changes made on the other system appear when someone opens the
  folder, or at the next scan.
- Entries whose names Hearth cannot use are not shown: `..`, and names
  with a slash, a backslash or control characters.
- Mounting a Hearth (this one or another) shows that account's own
  files, shares and libraries, never its external storage or folders
  shared from other servers, so a mount can never lead back into a
  mount.
- A WebDAV folder, or one on a Hearth or compatible server, whose listing is larger than 32 MB (about
  80,000 entries) or takes more than two minutes cannot be opened.
