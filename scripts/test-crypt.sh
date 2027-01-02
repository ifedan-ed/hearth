#!/usr/bin/env bash
# Test the crypto core (crypt/): clippy with warnings as errors, every Rust
# test (known-answer vectors, tamper, truncation, reordering, proptest),
# the UniFFI bindings generating for Kotlin and Swift, then the
# WebAssembly build checked from Node against the same vectors and
# WebCrypto (node 22+ on the host). Runs in the pinned Rust image through
# loadwait, four build jobs; cargo's downloads are kept in CRYPT_CACHE.
#
#   scripts/test-crypt.sh            everything
#   scripts/test-crypt.sh --fuzz 300 also fuzz each parser for 300 s
#                                    (nightly, cargo-fuzz)
set -euo pipefail
. "$(dirname "$0")/lib/not-here.sh"
cd "$(dirname "$0")/.."
cache=${CRYPT_CACHE:-/var/tmp/hearth-crypt-cache}
image=rust:1.100.0-trixie@sha256:223cc32ddca8f3ee90c436dbc94b6b5f052ea7f9653c5201e9612f08ad7d21b8
fuzz=0
[ "${1:-}" = --fuzz ] && fuzz=${2:?seconds}
mkdir -p "$cache/registry" "$cache/target"

run() {
  scripts/lib/loadwait docker run --rm -v "$PWD/crypt:/src/crypt" \
    -v "$cache/registry:/usr/local/cargo/registry" -v "$cache/target:/target" \
    -e CARGO_TARGET_DIR=/target -e CARGO_BUILD_JOBS=4 -w /src/crypt "$image" bash -euc "$1"
}

run '
  rustup component add clippy >/dev/null 2>&1
  cargo clippy --locked --workspace --all-targets -- -D warnings
  cargo test --locked --workspace
  cargo build --locked --release -p hearth-crypt-ffi
  out=$(mktemp -d)
  for lang in kotlin swift; do
    cargo run -q --locked --release -p hearth-crypt-ffi --bin uniffi-bindgen -- \
      generate --no-format --library /target/release/libhearth_crypt_ffi.so --language $lang --out-dir $out/$lang
  done
  find $out -type f -name "*.kt" -o -type f -name "*.swift" | sed "s#^$out/#bindings: #"
  test -n "$(find $out -name "*.kt")" && test -n "$(find $out -name "*.swift")"
'

if [ "$fuzz" != 0 ]; then
  run "
    rustup toolchain install nightly --profile minimal >/dev/null 2>&1
    cargo +nightly install -q cargo-fuzz --locked
    cd fuzz
    for t in stream metadata wrap account talk; do
      cargo +nightly fuzz run -j1 \$t -- -max_total_time=$fuzz -rss_limit_mb=2048 2>&1 | tee /tmp/fuzz.log | grep -E '^Done|stat::number_of_executed_units|SUMMARY|crash' || true
      test -z \"\$(ls artifacts/\$t 2>/dev/null)\" || { echo \"fuzz \$t found a crash: crypt/fuzz/artifacts/\$t\"; exit 1; }
      grep -q '^Done' /tmp/fuzz.log || { echo \"fuzz \$t did not run to its end:\"; tail -20 /tmp/fuzz.log; exit 1; }
    done
  "
fi

scripts/build-crypt.sh >/dev/null
node crypt/wasm/tests/node.mjs
