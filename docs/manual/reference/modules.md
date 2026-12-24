# Adding a module

A module is one part of Hearth, such as Files, Calendar, Mail or Help.
In the web app a module is one registration in `web/src/modules`. On
the server it is a package under `internal/` and one file of API
routes. Adding a module touches no other module.

[Your first app](first-app.md) builds a small one from an empty branch
to a page in the launcher. This page is the full list of what a module
can have. How to propose one is in CONTRIBUTING.md, at the top of the
repository.

## In the web app

1. Write `web/src/modules/<name>.ts` exporting a `HearthModule`
   (web/src/shell/modules.ts has the type, each field commented):
   - `id`, `name`, `icon` (a name from ui/icons.tsx), `order` (its place
     among the apps: the launcher's grid follows it, and its "All apps"
     view keeps it inside each group).
   - `group`: `communicate`, `organise`, `work`, `media` or `tools`,
     the launcher's group. Every app but the dashboard has one; a
     `part` has none.
   - Icons the header, the launcher, a panel button or a
     first step on Home draw must be in the first page's set (the `core`
     list in ui/icons.tsx); the others (scripts/icons.mjs) arrive with
     the first app screen, and an icon drawn before that shows as an
     empty square. A test holds every registration to this
     (modules/registry.test.ts).
   - `kind`: `app` (in the launcher), `page` (reached from the
     account card, as Settings), or `part` (no screen; only settings
     sections, Home's sections and the rest, as Theming).
   - `reach`: addresses of an app that open for a person whose launcher
     does not list it (a space everyone may read).
   - `route` and `screen`: the path it owns (and everything under it) and
     its screen, as `lazyScreen(() => import('../screens/<name>/Screen'))`,
     so its code loads when the route is first opened. lazyScreen draws
     a spinner itself rather than suspending: React holds content that
     replaces a Suspense fallback back by up to 300 ms, which made every
     first screen behind React.lazy that much later.
   - `nav`: the fixed entries of its left navigation.
   - `hosted`, on a `part` that lives inside another app (Signing in PDF,
     the Library in Files): the `host` module's id, a `caption`, the
     `path` under the host's route that it owns, its `nav` entries and
     its `view`. The host lists the entries after its own
     (`<HostedNav host="pdf" path={path} />`, shell/HostedNav.tsx) and
     draws the view in its frame when `registry.hostedFor(host, path)`
     names one; it never names its guests.
   - `moved`: the addresses it had before (`{ from, to, exact? }`). The
     shell opens the new place, query kept, without a step in the
     history, so old links keep working. Add one whenever a path moves,
     with its line in modules/registry.test.ts.
   - `available(boot)`: on a `part` with a screen, whether it is there
     for the person at all (the Copilot: Boot.copilot).
   - `settings` and `admin`: sections for Settings and Administration
     (`id`, `title`, `icon`, `order`, a lazy `component`, `visible`).
   - `sections`: what the module shows on Home (`id`, `title`, `icon`
     and `views`: per layout the slot, its place there and the name of
     its component, written with `inFiles`, `inOverview` or `inToday`
     from web/src/home/views.ts, which the type check holds to the
     layout's exports). The component lives in that layout's folder
     (web/src/home/<layout>/sections.tsx) and is exported by the
     layout's chunk (home-<layout>.ts): add it beside the others and its
     name there. It is given the layout's data (`SectionProps`); its own
     part of it is read on the server under the section's id
     (internal/httpapi/home.go: a case in `homeData` and the id in
     `homeSections` for each layout that shows it), so the page asks
     once for everything, or not at all when the data came with the
     page. Only a section that waits on something slow (mail servers)
     asks on its own, and only when the page already knows there is
     something to ask for. A section with nothing to show draws nothing
     or says it is empty; it never offers to make something. A module
     the person does not have or has hidden contributes none.
   - `firstSteps`: a line among a new account's first steps on Home
     (`label`, `icon` from the first page's set, `href` into its app or
     `upload`, and `done`, read from the server's `started` answer).
   - `search`: providers for the header's search (a `local` one answers
     while typing; a `remote` one is asked after a pause). Its results are
     listed under its name, or under the kind each names itself (`in`);
     `key` is the thing itself, so one found twice is listed once.
   - `fileActions`: entries in Files' New menu (each runs at once, or
     opens its own `dialog`, which `?new=<entry id>` on a Files address
     opens too; `visible(boot)` hides it when the person cannot use
     it), actions on a selection
     (`selection`: a dialog given the selected items, shown in the
     selection bar when `accepts` says so), what opens a file
     (`openWith`, the first that accepts it by order: Notes' pages 40,
     Office 50, PDF and the reader 60, Markdown files 90, pictures 95,
     the viewer 100,
     which takes every file), and sections of a file's details pane
     (`details`: id, label, order, `accepts`, an optional `count` read
     from the item, and a lazy component).
   - Text written by people (space pages, the wiki, the Copilot's answers,
     Markdown files) is drawn by the one renderer, web/src/ui/markdown:
     `Markdown` for short texts, `MarkdownDocument` for files read in
     slices; never as HTML strings.
   - `panels`: a side panel opened from a header button beside any app
     (the Copilot's), its component lazy and given the open path.
   - `describe`: what one of its addresses shows in words ("Files,
     folder /Projects"), which a panel reads to know what "this" means.
2. Add it to the list in `web/src/modules/index.ts`.
3. Build the screen from the shared frame (web/src/ui/layout.tsx):
   `AppFrame` with an `AppNavigation` of `NavItem`s and `NavCaption`s, a
   `NavToggle` first in the content's top row, and `AppSidebar` for an
   item's details. Use the tokens in styles.css, never colours of its own.
4. A field people write in gets Dictate with one element beside it:
   `<DictateButton target={ref} />` (web/src/ui/dictate), where ref points
   at the textarea, input or contenteditable editor (`small` for a
   label row; `onEnd` for a field that saves on blur).

## On the server

1. A package under `internal/<name>` with the module's rules, its SQL in
   `internal/db/queries/<name>.sql` and a migration in
   `internal/db/migrations`.
2. The service made in `internal/app/app.go` and handed to the API
   (`Deps` in internal/httpapi/server.go).
3. `internal/httpapi/<name>.go` with a `register<Name>()` that registers
   each operation with its access rule (the access check is one
   middleware; handlers never check by hand), called from `New` in
   server.go. `npm run gen:api` in `web/` then writes the web app's
   types from the routes. The API's names for types are shared by all
   modules: one that is taken gets the module's name in front
   (`schemaName` in server.go).
4. If people see it in the header, an entry in `apps()` in
   internal/httpapi/auth.go. That list is per person: a module shown only
   to some people (guests have no Mail; Spaces will show only to people in
   a team with a space) is left out of the others' lists there, and the web
   app needs nothing more. The list says only which apps a person has;
   their order and groups are the registrations'. A new app needs no
   change to anyone's stored order: it appears after its neighbour in
   the registry. What lives inside another app is not listed.

## Its links

Add the module's addresses to `web/src/modules/links.cases.json`, each
with the line someone it is not for reads there, or `null` when it opens
for everyone. `npm test` fails for a module that is missing from the file.
A screen that cannot load what its address names shows the shared
`NoAccess` page (`web/src/shell/noaccess.ts`).

## Example: the Help module

Help is a small module: a page reached from the account menu, with a
screen and no part on the server. Its whole registration is
`web/src/modules/help.ts`:
