#!/usr/bin/env bash
# Hearth's signatures checked by validators that are not Hearth's
# (docs/signing-legal.md, "The validators' verdicts"):
#
#  1. a throwaway Hearth makes the documents (TestSigningLegalArtefacts,
#     through scripts/test.sh: its own Postgres, Valkey and S3): one
#     signer and two in order, every identity check, at B-T, B-LT and
#     B-LTA, an archive timestamp renewed, each with its signing
#     certificate, and the two trust anchors (the throwaway Hearth's
#     authority and the throwaway timestamp authority's root);
#  2. pyHanko (scripts/pyhanko) validates each under its PAdES profile;
#  3. the EU's DSS (scripts/dss) validates each with the default policy,
#     trusting exactly those two anchors, offline;
#  4. scripts/signing-legal/verify_trail.py checks every signing
#     certificate's attached audit trail, and that it names the document.
#
# Everything runs in containers without network. Reports go to
# docs/signing-legal-reports/ (kept as the test's artefacts; the detailed
# DSS reports stay in the work folder). Exits non-zero if any check
# fails. Heavy: run through loadwait.
#
#   /usr/local/bin/loadwait scripts/test-signing-legal.sh
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
root=$PWD
work=$(mktemp -d "$root/.signing-legal.XXXXXX")
trap 'rm -rf "$work"' EXIT
reports=$root/docs/signing-legal-reports
mkdir -p "$reports"

docker image inspect hearth-pyhanko-test >/dev/null 2>&1 || scripts/pyhanko/build.sh
docker image inspect hearth-dss-test >/dev/null 2>&1 || scripts/dss/build.sh
[ -x pdf/bin/hearth-pdf ] || { echo "build the PDF engine first: scripts/build-pdf-engine.sh" >&2; exit 2; }

mkdir -p "$work/art"
SIGNING_LEGAL_OUT=$work/art NO_MAIL_SERVER=1 scripts/test.sh -run 'TestSigningLegalArtefacts$' >"$work/go.log" 2>&1 ||
  { tail -40 "$work/go.log" >&2; exit 1; }

anchors=("$work/art/anchor-hearth.pem" "$work/art/anchor-tsa.pem")
fail=0
summary=$reports/summary.txt
{
  echo "Hearth signatures checked by pyHanko and DSS ($(date -u +%Y-%m-%dT%H:%MZ))"
  echo "Trust anchors: the test Hearth's signing authority and the test timestamp authority's root only."
  echo
} >"$summary"
for pdf in "$work"/art/*.pdf; do
  name=$(basename "$pdf" .pdf)
  out=$reports/$name
  mkdir -p "$out"
  # pyHanko, PAdES long-term profile.
  args=(run --rm --network none -v "$work/art:/w:ro" -w /w hearth-pyhanko-test sign validate --pretty-print --trust-replace)
  for a in "${anchors[@]}"; do args+=(--trust "$(basename "$a")"); done
  # A document part-way through (B-T: signed, no validation data yet) is
  # checked as a plain signature; the others under the long-term profile.
  ltv=(--ltv-profile pades)
  case $name in *-bt) ltv=() ;; esac
  if docker "${args[@]}" "${ltv[@]}" "$name.pdf" >"$out/pyhanko.txt" 2>&1; then
    ph=VALID
  elif [[ $name == *-bt ]] && grep -q "no revocation information could be found" "$out/pyhanko.txt"; then
    # Offline, with no validation data in the file yet, pyHanko cannot
    # check revocation (DSS says INDETERMINATE for the same reason).
    ph="NOT-VALID (expected: no revocation data yet, none fetched offline)"
  else
    ph=NOT-VALID
    fail=1
  fi
  # DSS, offline, the two anchors.
  scripts/dss/validate.sh "$pdf" "${anchors[@]}" "$work/dss-$name" >/dev/null 2>"$work/dss-$name.err" || true
  cp "$work/dss-$name/simple-report.xml" "$work/dss-$name/summary.json" "$out/"
  # Offline, DSS cannot fetch revocation data a B-T document does not
  # carry yet: INDETERMINATE is the right answer there, not a failure, and
  # the only one besides TOTAL_PASSED.
  if ! dss=$(python3 -I scripts/signing-legal/dss_line.py "$work/dss-$name/summary.json"); then
    if [[ $name == *-bt && $dss == *INDETERMINATE* && $dss != *FAILED* ]]; then
      dss+=" (expected: no validation data yet, and none fetched offline)"
    else
      fail=1
    fi
  fi
  line="$name: pyHanko $ph; DSS $dss"
  # The trail attached to each signing certificate, by the outside checker.
  case $name in
    *-record)
      doc=${name%-record}
      if docker run --rm --network none -v "$root/scripts/signing-legal:/s:ro" -v "$work/art:/a:ro" --entrypoint python3 \
        hearth-pyhanko-test -I /s/verify_trail.py "/a/$name.pdf" "/a/$doc.pdf" >"$out/trail.txt" 2>&1; then
        line+="; trail intact, names $doc.pdf"
      else
        line+="; TRAIL CHECK FAILED"
        fail=1
      fi
      ;;
  esac
  echo "$line" | tee -a "$summary"
done
cp "${anchors[@]}" "$reports/"
exit $fail
