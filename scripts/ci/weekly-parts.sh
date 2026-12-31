#!/usr/bin/env bash
# scripts/ci/weekly-parts.sh - what is new, since somebody last looked,
# about the parts Hearth is built from: known holes in the Go modules, the
# Rust crates and the npm packages, in the images an installation runs, in
# the programs built into Hearth's own image, and security fixes in the
# upstreams of the code Hearth took over. It prints a list and ends with 1
# when there is anything on it; .github/workflows/weekly-parts.yml runs it
# every Monday, and GitHub mails its owner when it fails.
#
# weekly-parts.txt beside it says what was looked at already. Needs go,
# jq, git, docker and gh (GH_TOKEN); only names and versions leave the
# machine.
set -euo pipefail
cd "$(dirname "$0")/../.."
list=scripts/ci/weekly-parts.txt
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
found=$tmp/found; : >"$found"
lines() { awk -v k="$1" '$1 == k { sub(/^[^ ]+ /, ""); print }' "$list"; }
say() { echo "- $*" >>"$found"; }
get() { # URL SHA256 FILE
  curl -fsSL --retry 3 -o "$3" "$1"; echo "$2  $3" | sha256sum -c --quiet -
}

# Go: only what the code can reach (scripts/vulncheck, with its own list).
for m in . dialin; do
  (cd $m && go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 -format json ./...) >"$tmp/go.json"
  go run ./scripts/vulncheck <"$tmp/go.json" >"$tmp/go.txt" 2>&1 || say "Go ($m): $(tail -n 5 "$tmp/go.txt")"
done

# Rust and npm: every lock file. "No longer maintained" is not a hole.
get https://github.com/google/osv-scanner/releases/download/v2.8.1/osv-scanner_linux_amd64 \
  57f5f728d1d2e5fe74c38e9e900d3ce707316b206360cfc3a798eb997d183b1f "$tmp/osv"
chmod +x "$tmp/osv"
locks=(); while read -r f; do locks+=(-L "$f"); done < <(git ls-files '*Cargo.lock' '*package-lock.json')
"$tmp/osv" scan source --format json "${locks[@]}" >"$tmp/osv.json" || [ $? = 1 ]   # 1: it found some
jq -r '.results[] | (.source.path | split("/")[-2:] | join("/")) as $f | .packages[] | .package as $p | .vulnerabilities[]
  | select(any(.affected[]?; (.database_specific.informational // "") | . == "unmaintained" or . == "notice") | not)
  | "\(.id) \($p.name) \($p.version) (\($f)): \(.summary // "")"' "$tmp/osv.json" | sort -u >"$tmp/osv.txt"
while read -r id rest; do
  lines ok | grep -q "^$id " || say "$id $rest"
done <"$tmp/osv.txt"

# The images: holes the system inside has a correction for. Hearth's own
# from "high", the others (their makers release them) from "critical".
get https://github.com/aquasecurity/trivy/releases/download/v0.77.0/trivy_0.77.0_Linux-64bit.tar.gz \
  c9504e6ff8184b91e8e7266c84ad8538f76347f1e5488e07cb083855883cd9a6 "$tmp/trivy.tgz"
tar -xzf "$tmp/trivy.tgz" -C "$tmp" trivy
own=ghcr.io/ifedan-ed/hearth:latest
for image in "$own" $(grep -ohP '^\s+image: \K[^$\s]+(?=\s*$)' deploy/compose/docker-compose.yml | grep -v ':local$' | sort -u) $(lines image); do
  severity=CRITICAL; [ "$image" = "$own" ] && severity=HIGH,CRITICAL
  "$tmp/trivy" image --quiet --scanners vuln --pkg-types os --ignore-unfixed --severity $severity --format json "$image" >"$tmp/image.json"
  jq -r '[.Results[]?.Vulnerabilities[]? | "\(.PkgName) \(.InstalledVersion) -> \(.FixedVersion)"] | unique | .[]' "$tmp/image.json" >"$tmp/image.txt"
  [ ! -s "$tmp/image.txt" ] || say "$image: $(paste -sd, "$tmp/image.txt" | cut -c1-400)"
done

# Advisories of the parts that are built or shipped as they are.
while read -r repo day; do
  gh api "repos/$repo/security-advisories?sort=published&per_page=100" \
    --jq ".[] | select(.published_at > \"${day}T23:59:59Z\") | \"$repo \(.ghsa_id) (\(.severity)): \(.summary)\"" >"$tmp/adv.txt"
  while read -r line; do say "$line"; done <"$tmp/adv.txt"
done < <(lines watch)

# The upstreams of Hearth's own copies: commits whose words speak of a hole
# or of lost data.
words='secur|cve-|ghsa-|rustsec|vulnerab|overflow|out.of.bounds|travers|injection|denial of service|memory leak|data loss|crash|panic|unbounded|limit what|bypass'
while read -r name url commit; do
  git clone -q --bare --filter=tree:0 "$url" "$tmp/$name.git"
  git -C "$tmp/$name.git" log --no-merges -i -E --grep="$words" --format="$name %h %cs %s" "$commit..HEAD" >"$tmp/log.txt"
  while read -r line; do say "$line"; done <"$tmp/log.txt"
done < <(lines fork)

if [ ! -s "$found" ]; then echo "Nothing new."; exit 0; fi
echo "New since scripts/ci/weekly-parts.txt was last brought up to date:"
cat "$found"
exit 1
