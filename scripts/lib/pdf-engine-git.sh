# Sourced by scripts/build-pdf-engine.sh and scripts/build-pdf-text.sh:
# sets pdf_engine_context to the `--build-context` argument that gives the
# Dockerfile's pdfsrc stage the engine's git folder (projects/hearth-pdfcraft,
# docs/decisions.md 2026-11-28, "The PDF engine is Hearth's own code").
#
# The folder is the engine checkout's common git folder, which holds the
# commits of all its worktrees, so a Hearth worktree can build an engine
# commit before it is merged or pushed. PDF_ENGINE_CHECKOUT names the
# checkout; it defaults to the engine's main checkout on this server. The
# commit in pdf/ENGINE_REV must be in it: the build never fetches one.
checkout=${PDF_ENGINE_CHECKOUT:-/srv/hearth-pdfcraft}
rev=$(cat pdf/ENGINE_REV)
gitdir=$(git -C "$checkout" rev-parse --path-format=absolute --git-common-dir) \
  || { echo "no engine checkout at $checkout (PDF_ENGINE_CHECKOUT)" >&2; exit 1; }
git --git-dir="$gitdir" cat-file -e "$rev^{commit}" 2>/dev/null \
  || { echo "$checkout has no commit $rev (pdf/ENGINE_REV); commit it there, or fetch it from projects/hearth-pdfcraft" >&2; exit 1; }
pdf_engine_context="pdfcraft-git=$gitdir"
