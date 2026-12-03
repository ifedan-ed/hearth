# Typst

Typst documents (.typ files) are set as pages on the server by the Typst
engine. The engine is set with
[TYPST_ENGINE](configuration.md#typst_engine) and
[TYPST_FONTS](configuration.md#typst_fonts); the other `TYPST_` settings
in the configuration reference limit what one document may use.

People write Typst documents from Files; see
[Writing Typst documents](../user/office.md#writing-typst-documents).

## Turning on packages

Documents can import packages from Typst Universe
(`#import "@preview/..."`) only when Hearth keeps its own mirror of the
package registry. Set both:

- [TYPST_PACKAGES](configuration.md#typst_packages): the folder of the
  mirror.
- [TYPST_PACKAGES_URL](configuration.md#typst_packages_url):
  `https://packages.typst.org`.

Hearth fetches the package list once a day. Each package version is
fetched the first time a document imports it and kept unchanged after
that.

## Managing the mirror

Open Administration > Typst packages:

- Package list shows how many packages and versions the registry has and
  when the list was fetched. Fetch the package list fetches it now.
- Mirrored lists the versions kept on the server, with their size and
  when they were last used. Type in Find to narrow the list. Removing a
  version frees its space; it is fetched again the next time a document
  needs it.

When packages are off, the section says "Packages are off on this
server."

## Adding fonts for everyone

Fonts added under Fonts for everyone can be used in every Typst
document on the server, besides the fonts Hearth brings.

1. Open Administration > Typst packages.
2. Under Fonts for everyone, click Add fonts.
3. Pick .ttf, .otf, .ttc or .otc files.

Click the bin next to a font to remove it. The fonts are kept in the
folder set with [TYPST_SHARED_FONTS](configuration.md#typst_shared_fonts).

> Note: People can also use a font in one document by putting the font
> file in that document's folder.
