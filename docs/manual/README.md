# The manual

The user manual (`user/`) and the administration manual (`admin/`),
written for the people who use and run Hearth. The same Markdown is
shown in Hearth under Help (`/help`, packed by
`web/scripts/help-docs.mjs`) and built as a static site (`npm run
docs:site` in `web/`).

The site has a third manual, the technical reference, which is not in
Help: its introduction and own pages are in `reference/`, and its other
pages are made from the technical files in docs/ (the sync API, the Talk
formats, the sign-up hooks, protocols.md, parts of development.md and
design.md). The list of its pages and what each is made of is
`reference` in `web/scripts/manual.mjs`. Those files are published, so
they are written for an outside reader: no references to plans,
decisions, step numbers or other working notes. ops-ansible's docs part
also gives the site the OpenAPI document of the running release
(`hearth openapi`), drawn as the API operations page and offered as
openapi.json, and the release's name as the version.

## Layout

- `user/index.md` and `admin/index.md` are each guide's introduction
  (its opening words and notes, no list of pages). `user/pages.txt` and
  `admin/pages.txt` list the part's pages in order, one file name per
  line: that order is the navigation in Help and on the site.
- Each page starts with `# Title`. Links between pages are relative
  (`files.md#versions`, `../admin/storage.md`).
- Pictures are in `images/`, referenced as `../images/<name>.png`. They
  are taken by `web/e2e/docs-shots.spec.ts` from sample data and copied
  here with `node scripts/docs-images.mjs` (in `web/`).
- `privacy.md` is the apps' privacy page, published on the site at
  `/privacy/` only (the app stores link to it).
- `admin/configuration.md` has one `### NAME` entry for every setting in
  `internal/config/config.go`. Its first line is `Default: ...` or
  `Required ...`.

## Style

The manual's way of writing (Maintainer, 2026-12-01), with no bold:

- Each page opens with one or two sentences on what the feature is, then
  the main screenshot.
- Sections are tasks, in sentence case: "Uploading files", "Sharing a
  folder", "Configuring OpenID Connect".
- One action is one plain sentence; three or more in a row are a
  numbered list. Paths use " > ": Administration > Security.
- Screen names exactly as Hearth shows them, in plain text: no bold, no
  italics, quotes only where a name would otherwise be unclear.
- Notes and warnings are quotes that start with their label:
  `> Note: ...` for a condition or a tip, `> Warning: ...` for a
  consequence. Help and the site draw them as boxes.
- Commands follow a one-line lead-in ending in a colon; placeholders in
  angle brackets.
- Second person, neutral and direct; no marketing words, no "in this
  section", no closing summaries, no names of assistants or models.
- Only what Hearth does today; anything not released is said so in one
  plain sentence. Example hosts and sample data only
  (`hearth.example.org`, Contoso).

## The check

`npm run docs:check` (part of `npm run lint` and CI) fails when a setting
in the code is missing from the configuration reference or the other way
round, when a default differs, when a link or an anchor does not resolve,
when a picture is missing or unused, when a page is not in its part's pages.txt, or
on bold text and the words the style rules out. The technical
reference's own pages are held to the same rules.

`node web/scripts/docs-check.mjs --against origin/main` (the merge gate)
fails when the branch adds or removes an API operation (as
web/src/api/schema.d.ts lists them) without changing the administration
manual or the technical reference, a sync API operation without
changing docs/sync-api.md, or a setting or its default without changing
admin/configuration.md.
