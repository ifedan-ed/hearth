# Passwords

Passwords is a password manager inside Hearth. It is a Bitwarden client
in front of Vaultwarden, a Bitwarden-compatible server you run next to
Hearth. The same vaults also open in Bitwarden's own apps and browser
extensions.

Hearth makes each person's vault account for them, and disables or
deletes it with their Hearth account. Nobody signs up on Vaultwarden
directly.

This page covers:

- installing the Vaultwarden container;
- creating the admin token and connecting Hearth;
- configuring the proxy;
- what the server can see, and backups.

## Installing the Vaultwarden container

Vaultwarden runs from a small image you build, which takes a few
seconds. Get its files into the deployment folder, with your Hearth
release in the first line:

```sh
release=v1.1.1
curl -fsSL https://github.com/ifedan-ed/hearth/archive/refs/tags/$release.tar.gz |
  tar -xz --strip-components=2 --wildcards '*/deploy/vaultwarden'
```

Then add Vaultwarden to the compose file. Do not start it yet: it needs
the token file of the next section first.

```yaml
  hearth-vaultwarden:
    image: hearth-vaultwarden:local
    build:
      context: ./vaultwarden
      args:
        HEARTH_URL: https://hearth.example.org
    restart: unless-stopped
    environment:
      DOMAIN: https://vault.example.org
      SIGNUPS_ALLOWED: "false"
      INVITATIONS_ALLOWED: "false"
      SENDS_ALLOWED: "false"
      EMERGENCY_ACCESS_ALLOWED: "false"
      PASSWORD_HINTS_ALLOWED: "false"
      SHOW_PASSWORD_HINT: "false"
      WEB_VAULT_ENABLED: "true"
      WEB_VAULT_FOLDER: /vault-pages
      ADMIN_TOKEN_FILE: /run/secrets/vaultwarden-admin-token-hash
      IP_HEADER: X-Forwarded-For
      LOG_LEVEL: warn
    volumes:
      - ./data/vaultwarden:/data
      - ./secrets/vaultwarden-admin-token-hash:/run/secrets/vaultwarden-admin-token-hash:ro
    ports:
      - 127.0.0.1:8086:80
    mem_limit: 256m
```

The image builds on the official Vaultwarden image and
replaces Vaultwarden's own web vault with two sets of pages: the
connector pages Bitwarden's apps use for security keys, and Hearth's
page for adding a security key. `HEARTH_URL` is Hearth's https address,
without a trailing slash.

> Note: Sign-ups, invitations, mail and Sends are off on purpose: Hearth
> makes the accounts, and Vaultwarden's mail would stop Hearth from
> making them.

## Creating the admin token

Hearth uses Vaultwarden's admin interface to make and remove accounts.

1. Make a random token that Hearth's user (65532) can read, and show it:

   ```sh
   (umask 077 && openssl rand -hex 32 > secrets/vaultwarden-admin-token)
   cat secrets/vaultwarden-admin-token
   sudo chown 65532:65532 secrets/vaultwarden-admin-token
   ```

2. Build the image and make the token's Argon2 hash. Vaultwarden keeps
   only the hash:

   ```sh
   docker compose build hearth-vaultwarden
   docker run --rm -it hearth-vaultwarden:local /vaultwarden hash
   ```

   Paste the token twice when asked. It prints
   `ADMIN_TOKEN='$argon2id$...'`.

3. Save what stands between the quotes, from `$argon2id$` on, as
   `secrets/vaultwarden-admin-token-hash`.

4. Give Hearth the plain token and the addresses, as described next.

> Note: If Vaultwarden was started before the hash file was there,
> Docker made a folder in its place. Stop the container, remove the empty
> folder (`rmdir secrets/vaultwarden-admin-token-hash`) and save the file.

## Connecting Hearth to Vaultwarden

On the Hearth containers, set:

```yaml
VAULTWARDEN_URL: http://hearth-vaultwarden
VAULTWARDEN_ADMIN_TOKEN_FILE: /run/hearth/vaultwarden-admin-token
VAULTWARDEN_EMAIL_DOMAIN: vault.example.org
VAULTWARDEN_PUBLIC_URL: https://vault.example.org
```

Mount the token beside the master key, then start both:

```yaml
    volumes:
      - ./secrets/vaultwarden-admin-token:/run/hearth/vaultwarden-admin-token:ro
```

```sh
docker compose up -d --wait
```

| Setting | Meaning |
| --- | --- |
| `VAULTWARDEN_URL` | Vaultwarden as Hearth reaches it, on the private network |
| `VAULTWARDEN_ADMIN_TOKEN_FILE` | the plain admin token |
| `VAULTWARDEN_EMAIL_DOMAIN` | vault sign-in names are `<username>@<this domain>`; no mail is sent to them, so it need not receive mail |
| `VAULTWARDEN_PUBLIC_URL` | where Bitwarden's apps reach the same server (https); shown in people's Passwords settings. Empty: Passwords works only inside Hearth |

> Note: The first three settings go together; Passwords is off without
> them.

## Configuring the proxy

Only Bitwarden's apps need Vaultwarden's own address. Refuse its admin
page from outside, since only Hearth uses it. Add these sites to the
[Hearth Caddyfile](install.md#configuring-caddy), keeping its log
filter.

```
http://vault.example.org {
	redir https://vault.example.org/ 303
}

vault.example.org {
	encode zstd gzip
	@admin path /admin /admin/*
	respond @admin 404
	reverse_proxy 127.0.0.1:8086
}
```

The proxy must set `X-Forwarded-For` from the real client, because
Vaultwarden limits sign-in attempts by address.

## What the server can see

Vaults are encrypted and decrypted in the browser, with Bitwarden's own
scheme. Hearth's server passes encrypted values between the browser and
Vaultwarden and never sees an item in the clear.

People can choose Unlock with Hearth's sign-in (on by default), which
keeps their vault key sealed with Hearth's master key.

> Warning: Whoever controls the server and the master key could open
> the vaults of people who use Unlock with Hearth's sign-in. People who
> turn it off rely on their vault password alone, and a forgotten vault
> password then means a lost vault.

## Backing up the vaults

Vaultwarden keeps every vault in its data folder (SQLite). Mount that
folder read-only into the Hearth containers:

```yaml
      BACKUP_VAULTWARDEN_DIR: /data/vaultwarden
    volumes:
      - ./data/vaultwarden:/data/vaultwarden:ro
```

Hearth's backup then copies it consistently while it runs ([Backups and
restore](backups.md)).
