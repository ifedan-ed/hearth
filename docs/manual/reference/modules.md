# Adding a module

A module is one part of Hearth, such as Files, Calendar, Mail or Help.
In the web app a module is one registration in `web/src/modules`. On
the server it is a package under `internal/` and one file of API
routes. Adding a module touches no other module.

## Example: the Help module

Help is a small module: a page reached from the account menu, with a
screen and no part on the server. Its whole registration is
`web/src/modules/help.ts`:

## Its links

Add the module's addresses to `web/src/modules/links.cases.json`, each
with the line someone it is not for reads there, or `null` when it opens
for everyone. `npm test` fails for a module that is missing from the file.
A screen that cannot load what its address names shows the shared
`NoAccess` page (`web/src/shell/noaccess.ts`).
