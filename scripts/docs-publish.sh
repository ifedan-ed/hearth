#!/usr/bin/env bash
# Publishes the manual (docs/manual) as the public documentation site:
# builds it with web/scripts/docs-site.mjs into a new folder beside the
# target, then swaps the two, so visitors never see a half-written site.
# ops-ansible runs it from Hearth's main checkout after each docs merge
# (deploy.yml -e apps=hearth -e parts=docs).
#
#   scripts/docs-publish.sh /srv/www/docs.hearthsuite.cloud
#
# It needs Node and web/node_modules (marked); nothing else.
set -euo pipefail
cd "$(dirname "$0")/.."
target=${1:?the folder the web server serves}
case $target in /*) ;; *) echo "docs-publish: an absolute path" >&2; exit 2 ;; esac
new="$target.new.$$"
old="$target.old.$$"
trap 'rm -rf "$new" "$old"' EXIT
(cd web && node scripts/docs-site.mjs "$new" >/dev/null)
chmod -R a+rX "$new"
if [ -d "$target" ]; then mv "$target" "$old"; fi
mv "$new" "$target"
echo "docs-publish: $(find "$target" -name '*.html' | wc -l) pages in $target"
