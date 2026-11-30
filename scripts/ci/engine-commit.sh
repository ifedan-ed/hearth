#!/usr/bin/env bash
# scripts/ci/engine-commit.sh REPO TREE - print the PDF engine's commit in
# the build copy, made (if not there yet) in the git folder of REPO from
# TREE, the engine's tree (in the copy: HEAD:.engine/pdfcraft).
#
# Why: the build copy on GitHub holds the engine's files under
# .engine/pdfcraft, not the engine's own history (its commits name this
# server; the export leaves its working rules out). The Dockerfile builds
# the engine from a git folder holding the commit in pdf/ENGINE_REV, so the
# export writes into the copy's pdf/ENGINE_REV the commit this script makes
# from the engine's tree, and the workflow makes the same commit again from
# the checkout. Everything in the commit is fixed (identity, date,
# message), so the same tree always gives the same commit, here and on
# GitHub: the export and the workflow never disagree, and nothing extra is
# pushed (the commit is reachable from no branch).
#
# Used by scripts/export/public-mirror.sh and .github/workflows/tests.yml.
set -euo pipefail
repo=${1:?repository} tree=${2:?tree}
# A name such as HEAD:.engine/pdfcraft first, then peeled to its tree
# ("HEAD:path^{tree}" would read ^{tree} as part of the path).
tree_id=$(git -C "$repo" rev-parse --verify "$tree")
tree_id=$(git -C "$repo" rev-parse --verify "$tree_id^{tree}")
GIT_AUTHOR_NAME="Hearth CI" GIT_AUTHOR_EMAIL="ci@hearth.example" GIT_AUTHOR_DATE="2000-01-01T00:00:00Z" \
GIT_COMMITTER_NAME="Hearth CI" GIT_COMMITTER_EMAIL="ci@hearth.example" GIT_COMMITTER_DATE="2000-01-01T00:00:00Z" \
  git -C "$repo" commit-tree "$tree_id" -m "The PDF engine of this build copy" </dev/null
