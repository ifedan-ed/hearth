#!/usr/bin/env bash
# Publishes the manual (docs/manual) and the technical reference as the
# public documentation site (docs.hearthsuite.cloud): builds it with
# web/scripts/docs-site.mjs into a new folder beside the target, checks
# every file of it with the public word scan (scripts/export/public-scan.py,
# the list the public copies use), then swaps the two, so visitors never
# see a half-written site and nothing private is ever served: a finding
# stops here and the old site stays. ops-ansible runs it from Hearth's main
# after each docs merge and with every server deploy (deploy.yml -e
# apps=hearth -e parts=docs).
#
#   scripts/docs-publish.sh /srv/www/docs.hearthsuite.cloud
#   scripts/docs-publish.sh --built DIR /srv/www/docs.hearthsuite.cloud
#
# The first form needs Node and web/node_modules (marked) as well as
# Python 3; --built takes a site docs-site.mjs already wrote into DIR
# (ops-ansible builds in a Node container, the server has no Node) and
# needs Python 3 only. DIR is moved into place, never copied.
set -euo pipefail
cd "$(dirname "$0")/.."
built=
if [ "${1:-}" = --built ]; then built=${2:?--built needs the built folder}; shift 2; fi
target=${1:?the folder the web server serves}
case $target in /*) ;; *) echo "docs-publish: an absolute path" >&2; exit 2 ;; esac
new="$target.new.$$"
old="$target.old.$$"
trap 'rm -rf "$new" "$old"' EXIT
if [ -n "$built" ]; then
  [ -f "$built/index.html" ] || { echo "docs-publish: no site in $built" >&2; exit 2; }
  mv "$built" "$new"
else
  (cd web && node scripts/docs-site.mjs "$new" >/dev/null)
fi
# The public word scan over the built pages, the search index and the
# pictures' names: exit 1 is a finding, 2 a check that could not run;
# either stops the publish.
python3 -I scripts/export/public-scan.py --deny scripts/export/public-deny.txt \
  --allow scripts/export/public-allow.txt tree:"$new" >&2 \
  || { echo "docs-publish: the public word scan refused the site; the old site stays" >&2; exit 3; }
chmod -R a+rX "$new"
if [ -d "$target" ]; then mv "$target" "$old"; fi
mv "$new" "$target"
echo "docs-publish: $(find "$target" -name '*.html' | wc -l) pages in $target, scan clean"
