# Suggesting an ArchiveBox

People can connect their own ArchiveBox and read its saved web pages in
Files; see [Saved pages](../user/saved-pages.md). This is per person: each
one enters an address and their own key, and nobody sees an ArchiveBox
they have not connected themselves, administrators included. It works
without any setting of yours.

You can suggest an address, which is then filled in for people who
connect. They can type another.

![Administration, Saved pages.](../images/admin-saved-pages.png)

## Setting the suggested address

1. Go to Administration > Saved pages.
2. Under Suggested address, enter the address people open ArchiveBox at,
   such as `https://archive.example.org`.
3. Click Save.

Only the addresses you enter here may be on a private network or start
with `http://`. An address a person types themselves must be on the open
internet and start with `https://`, so that nobody can read their key on
the way.

## When Hearth cannot use the ordinary address

Leave Address for Hearth's server empty unless Test connection fails in
one of these cases:

- Hearth's server cannot reach the ordinary address, for example because
  both run at home behind a router that does not lead back to itself.
- A sign-in page of your own stands in front of ArchiveBox. Hearth cannot
  sign in there.

Then enter another address of the same ArchiveBox that Hearth's server can
reach. Hearth still asks for ArchiveBox by its ordinary name, because
ArchiveBox accepts new pages only under that name.

> Note: When you change Address for Hearth's server, people who connected
> before are asked to connect again. Their keys are never sent to a place
> they were not given for.

To go around a sign-in page, make an address for `/api/` and `/snapshot/`
that only Hearth's server can reach, and have it remove any header that
names a signed-in user.

For example, with Nginx on the machine that runs both, where
`172.20.0.1` is that machine's address on Hearth's Docker network and
ArchiveBox listens on `127.0.0.1:8000`:

```
server {
    listen 172.20.0.1:5798;
    allow 172.20.0.0/16;
    deny all;
    access_log off;
    proxy_set_header Host archive.example.org;
    proxy_set_header Remote-User "";
    location /api/v1/ { proxy_pass http://127.0.0.1:8000; }
    location /snapshot/ { proxy_pass http://127.0.0.1:8000; }
}
```

Address for Hearth's server is then `http://172.20.0.1:5798`. Do not put
ArchiveBox on Hearth's Docker network instead: it opens strangers' pages
in a browser, which could then reach Hearth's services.

> Warning: If ArchiveBox stands on the open internet without a sign-in page
> in front, empty its `REVERSE_PROXY_WHITELIST` setting. With an address in
> it, ArchiveBox believes a `Remote-User` header that comes through your
> proxy, and a visitor could name an administrator there.
> Limit how often its sign-in form can be tried, too: that form is then
> the only door.

> Warning: An ArchiveBox key belongs to one of its administrators and can
> do anything there, also outside Hearth. Hearth itself only reads and
> adds pages. Give keys to people you would let run the archive.

## When it does not work

Test connection, in a person's Settings > Saved pages, says what is wrong:

| Answer | What to do |
| --- | --- |
| The key has expired | Make a new key in ArchiveBox and connect again. |
| The key is wrong or has expired | Check the key and its expiry in ArchiveBox. |
| The key works only when its owner is an ArchiveBox administrator | Make a key owned by a superuser. |
| The pages are listed, but their files do not open | Let Hearth reach `/snapshot/` as well as `/api/`. |
| That address is not an ArchiveBox Hearth can read | Check that the address is ArchiveBox's own and not a sign-in page. |
| The archive could not be reached at that address | Check the address and that ArchiveBox is running. |

When ArchiveBox does not answer, only Saved pages is affected.

Hearth is tested with ArchiveBox 0.9.72.
