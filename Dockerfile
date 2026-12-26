# Hearth's image: the web app built by Node, put inside the Go binary, and
# the binary alone on a minimal image as a non-root user. Base images are
# pinned by digest, so a build never picks up something else under the
# same tag.

# Cargo's build caches (docs/decisions.md, "Rust build caches"): every
# helper's builds share them, so a crate's cached build must never stand
# in for different sources. Cargo trusts a cached crate whose files look
# no newer than its build, and another branch's build may be newer than
# this checkout's files: on 2026-11-27 an engine build reused PdfCraft
# crates compiled with another branch's unmerged patches. So each target
# folder is keyed by what the third-party code is (the lock file, and for
# the PDF engine its commit), and Hearth's own crates are cleaned
# before each build, which compiles only them again. The target folders are
# mounted sharing=locked: two builds at once take turns, because one build's
# clean of a crate would otherwise delete the binary the other was about to
# copy out ("cannot stat .../release/hearth-pdf", 2026-11-28).

# The crypto core (crypt/) compiled to WebAssembly for the browser's
# encryption worker, and beside it Passwords' second account encryption
# (crypt/vault, a module of its own that only a vault using it loads), with
# wasm-bindgen-cli at exactly the crates' version.
# scripts/build-crypt.sh runs this stage alone (crypt-pkg) for development.
FROM rust:1.100.0-trixie@sha256:223cc32ddca8f3ee90c436dbc94b6b5f052ea7f9653c5201e9612f08ad7d21b8 AS crypt
RUN rustup target add wasm32-unknown-unknown \
 && cargo install wasm-bindgen-cli --version =0.2.130 --locked
WORKDIR /src/crypt
COPY crypt/ ./
RUN --mount=type=cache,target=/usr/local/cargo/registry --mount=type=cache,id=hearth-crypt-target,target=/cache,sharing=locked \
    export CARGO_TARGET_DIR=/cache/$(sha256sum Cargo.lock | cut -c1-16) \
 && cargo clean --release --target wasm32-unknown-unknown -p hearth-crypt -p hearth-crypt-wasm -p hearth-vault-wasm \
 && cargo build --release --locked -j4 --target wasm32-unknown-unknown -p hearth-crypt-wasm -p hearth-vault-wasm \
 && for m in hearth_crypt_wasm hearth_vault_wasm; do \
      wasm-bindgen --target web --remove-name-section --remove-producers-section --out-dir /pkg \
        $CARGO_TARGET_DIR/wasm32-unknown-unknown/release/$m.wasm || exit 1; \
    done
FROM scratch AS crypt-pkg
COPY --from=crypt /pkg/ /

# The PDF engine (pdf/, docs/decisions.md "PDF engine"): hearth-pdf built
# inside the workspace of Hearth's own engine repository (projects/
# hearth-pdfcraft, which began as PdfCraft; decisions.md, 2026-11-28,
# "The PDF engine is Hearth's own code") at the commit in pdf/ENGINE_REV,
# with pdf/Cargo.lock (the engine's lock plus Hearth's crates), static
# (musl), so it runs on the distroless image. The same source builds
# hearth-pdf-text (pdf/text) to WebAssembly for the browser's in-place text
# editor ("Editing PDF text in place"), with wasm-bindgen-cli at exactly
# the lock's wasm-bindgen.
# scripts/build-pdf-engine.sh runs pdfengine-out alone, scripts/build-pdf-text.sh pdftext-pkg.
FROM rust:1.100.0-trixie@sha256:223cc32ddca8f3ee90c436dbc94b6b5f052ea7f9653c5201e9612f08ad7d21b8 AS pdfbase
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends musl-tools cmake >/dev/null \
 && rustup target add x86_64-unknown-linux-musl wasm32-unknown-unknown \
 && cargo install wasm-bindgen-cli --version =0.2.129 --locked
# The engine's git folder. The scripts and the deploy give it from the
# engine's checkout (`--build-context pdfcraft-git=<checkout>/.git`, which
# also holds its worktrees' commits, and is in the backup, so a restore
# builds without Forgejo); a plain `docker build` fetches the pinned commit
# over SSH with the key it is given (--ssh default=<key>). Forgejo's host
# keys are pinned here, never taken on first sight.
FROM pdfbase AS pdfcraft-fetch
COPY pdf/ENGINE_REV /tmp/ENGINE_REV
RUN --mount=type=ssh mkdir -p -m 700 /root/.ssh \
 && printf '%s\n' \
    '[git.example]:2222 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMsJ1gUADRzDeJ2bCKnP6qZ8LVUDunZmZEahBFYf2BKM' \
    '[git.example]:2222 ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBHtp5mhKC9n3UnuM5TnVXn4bh13BlmAVKjMecVyYLtbtI0GJ2hnBRCQAOaFjjey2HRW30Z9N3Xkvfg1G0DJbXhw=' \
    > /root/.ssh/known_hosts \
 && git init -q --bare /engine.git \
 && git -C /engine.git fetch -q --depth 1 ssh://git@git.example:2222/projects/hearth-pdfcraft.git "$(cat /tmp/ENGINE_REV)"
FROM scratch AS pdfcraft-git
COPY --from=pdfcraft-fetch /engine.git /
FROM pdfbase AS pdfsrc
COPY pdf/ENGINE_REV /tmp/ENGINE_REV
RUN --mount=type=bind,from=pdfcraft-git,target=/engine.git \
    rev=$(cat /tmp/ENGINE_REV) \
 && git config --global --add safe.directory '*' \
 && { git --git-dir=/engine.git cat-file -e "$rev^{commit}" 2>/dev/null \
      || { echo "the engine's git folder has no commit $rev (pdf/ENGINE_REV): commit it in the engine's checkout or push it to projects/hearth-pdfcraft" >&2; exit 1; }; } \
 && git init -q /src/pdfcraft && git -C /src/pdfcraft fetch -q --depth 1 /engine.git "$rev" \
 && git -C /src/pdfcraft checkout -q FETCH_HEAD
WORKDIR /src/pdfcraft
COPY pdf/ apps/hearth-pdf/
# The key of this source's target folder: the engine's commit and the lock
# file (Rust build caches, above).
RUN cp apps/hearth-pdf/Cargo.lock Cargo.lock \
 && mv apps/hearth-pdf/text apps/hearth-pdf-text \
 && cat apps/hearth-pdf/ENGINE_REV Cargo.lock | sha256sum | cut -c1-16 > /src/pdfcraft-key
FROM pdfsrc AS pdfengine
RUN --mount=type=cache,target=/usr/local/cargo/registry --mount=type=cache,target=/usr/local/cargo/git --mount=type=cache,id=hearth-pdfcraft-target,target=/cache,sharing=locked \
    export CARGO_TARGET_DIR=/cache/$(cat /src/pdfcraft-key) \
 && cargo clean --release --target x86_64-unknown-linux-musl -p hearth-pdf \
 && cargo build --release --locked -j6 -p hearth-pdf --target x86_64-unknown-linux-musl \
 && install -D $CARGO_TARGET_DIR/x86_64-unknown-linux-musl/release/hearth-pdf /out/hearth-pdf
FROM pdfsrc AS pdftext
RUN --mount=type=cache,target=/usr/local/cargo/registry --mount=type=cache,target=/usr/local/cargo/git --mount=type=cache,id=hearth-pdfcraft-target,target=/cache,sharing=locked \
    export CARGO_TARGET_DIR=/cache/$(cat /src/pdfcraft-key) \
 && cargo clean --release --target wasm32-unknown-unknown -p hearth-pdf-text \
 && cargo build --release --locked -j6 -p hearth-pdf-text --target wasm32-unknown-unknown \
 && wasm-bindgen --target web --remove-name-section --remove-producers-section --out-dir /pkg \
    $CARGO_TARGET_DIR/wasm32-unknown-unknown/release/hearth_pdf_text.wasm
FROM scratch AS pdftext-pkg
COPY --from=pdftext /pkg/ /
FROM scratch AS pdfengine-out
COPY --from=pdfengine /out/ /

# The OneNote reader (onenote/, docs/decisions.md "OneNote's own files"):
# hearth-onenote over msiemens' onenote.rs at the revision Cargo.toml pins,
# built to WebAssembly (wasm32-wasip1) for wazero inside the Go binary.
# The cargo caches keep a rebuild to the crate itself.
# scripts/build-onenote.sh runs this stage alone (onenote-out).
FROM rust:1.100.0-trixie@sha256:223cc32ddca8f3ee90c436dbc94b6b5f052ea7f9653c5201e9612f08ad7d21b8 AS onenote
RUN rustup target add wasm32-wasip1
WORKDIR /src/onenote
COPY onenote/ ./
RUN --mount=type=cache,target=/usr/local/cargo/registry --mount=type=cache,target=/usr/local/cargo/git --mount=type=cache,id=hearth-onenote-target,target=/cache,sharing=locked \
    export CARGO_TARGET_DIR=/cache/$(sha256sum Cargo.lock | cut -c1-16) \
 && cargo clean --release --target wasm32-wasip1 -p hearth-onenote \
 && cargo build --release --locked -j4 --target wasm32-wasip1 \
 && install -D -m 644 $CARGO_TARGET_DIR/wasm32-wasip1/release/hearth-onenote.wasm /out/hearth-onenote.wasm
FROM scratch AS onenote-out
COPY --from=onenote /out/ /

# The picture engine (imageops/, docs/decisions.md "Pictures in Files"):
# hearth-image, static (musl, built on Alpine so the C++ of libheif links
# in too), with libheif, libde265, dav1d and ThorVG (the Lottie renderer
# for Talk's animated stickers) compiled from sources pinned by
# version and checksum (imageops/native.sh). The native step is its own
# layer, so a change to the Rust crate rebuilds only the crate.
# scripts/build-image-engine.sh runs this stage alone (imageops-out).
FROM rust:1.100.0-alpine3.22@sha256:f8ddfd4b265d9a9e7fd7c36821af4a55771aee2ac3894294687a66c709319be9 AS imageops
RUN apk add --no-cache build-base cmake ninja meson nasm pkgconf perl linux-headers >/dev/null
COPY imageops/native.sh /tmp/native.sh
RUN JOBS=4 /tmp/native.sh
WORKDIR /src/imageops
COPY imageops/ ./
RUN --mount=type=cache,target=/usr/local/cargo/registry --mount=type=cache,id=hearth-imageops-target,target=/cache,sharing=locked \
    export CARGO_TARGET_DIR=/cache/$(cat Cargo.lock /tmp/native.sh | sha256sum | cut -c1-16) SYSTEM_DEPS_LINK=static PKG_CONFIG_PATH=/opt/native/lib/pkgconfig PKG_CONFIG_ALL_STATIC=1 \
 && cargo clean --release -p hearth-image \
 && cargo build --release --locked -j4 \
 && install -D $CARGO_TARGET_DIR/release/hearth-image /out/hearth-image
FROM scratch AS imageops-out
COPY --from=imageops /out/ /
# The engine's own tests (scripts/test-image-engine.sh runs this stage
# alone; nothing else builds it): the same toolchain and native libraries
# as the release build, the quick profile, a target folder of its own.
FROM imageops AS imageops-test
RUN --mount=type=cache,target=/usr/local/cargo/registry --mount=type=cache,id=hearth-imageops-target,target=/cache \
    export CARGO_TARGET_DIR=/cache/test-$(cat Cargo.lock /tmp/native.sh | sha256sum | cut -c1-16) SYSTEM_DEPS_LINK=static PKG_CONFIG_PATH=/opt/native/lib/pkgconfig PKG_CONFIG_ALL_STATIC=1 \
 && cargo test --profile quick --locked -j4 -- --test-threads 4

# Text recognition (ocr/, docs/decisions.md "Text recognition on
# PP-OCR"): hearth-ocr over oar-ocr with ONNX Runtime linked in
# statically (ort-sys fetches Microsoft's build at the version the lock
# pins and checks it against the SHA-256 in its own list). ONNX Runtime
# is C++ built for glibc, so this one program is not static: it needs
# glibc and libstdc++, which is why the image's base is distroless/cc
# (below) and not distroless/static. PaddleOCR's PP-OCRv6 small and tiny
# models (Apache-2.0), pinned by the model repositories' commits and by
# checksum; each model's character list is taken from its inference.yml
# here, once. scripts/build-ocr-helper.sh runs ocr-out alone.
FROM rust:1.100.0-trixie@sha256:223cc32ddca8f3ee90c436dbc94b6b5f052ea7f9653c5201e9612f08ad7d21b8 AS ocr
WORKDIR /src/ocr
COPY ocr/ ./
RUN --mount=type=cache,target=/usr/local/cargo/registry --mount=type=cache,id=hearth-ocr-ort,target=/root/.cache/ort.pyke.io \
    --mount=type=cache,id=hearth-ocr-target,target=/cache,sharing=locked \
    export CARGO_TARGET_DIR=/cache/$(sha256sum Cargo.lock | cut -c1-16) \
 && cargo clean --release -p hearth-ocr \
 && cargo test --release --locked -j4 \
 && cargo build --release --locked -j4 \
 && install -D $CARGO_TARGET_DIR/release/hearth-ocr /out/hearth-ocr \
 && /out/hearth-ocr version | grep -q "hearth-ocr/1$"
ARG HF=https://huggingface.co/PaddlePaddle
ADD --checksum=sha256:d73e0058b7a8086bbd57f3d10b8bcd4ff95363f67e06e2762b5e814fe9c9410e ${HF}/PP-OCRv6_small_det_onnx/resolve/28fe5895c24fd108c19eb3e8479f4ab385fbfc62/inference.onnx /out/models/small/det.onnx
ADD --checksum=sha256:5435fd747c9e0efe15a96d0b378d5bd157e9492ed8fd80edf08f30d02fa24634 ${HF}/PP-OCRv6_small_rec_onnx/resolve/b8f84f0b80c529de40b4fbb3544b84fa7233a513/inference.onnx /out/models/small/rec.onnx
ADD --checksum=sha256:ab078671bb49f06228eadccd34f1bb501e157f7a047095ffb943ba81512c77d1 ${HF}/PP-OCRv6_small_rec_onnx/resolve/b8f84f0b80c529de40b4fbb3544b84fa7233a513/inference.yml /tmp/small.yml
ADD --checksum=sha256:193bab7a04fca699a6c82e6abb5b81bdb28177f0abd4062552b04908dafb19f8 ${HF}/PP-OCRv6_tiny_det_onnx/resolve/2ba1506c0380b8f0b03dd142459aac66d4421f6c/inference.onnx /out/models/tiny/det.onnx
ADD --checksum=sha256:9ef676d6ed3c88256a2d92c640c44f25b0c40947e111b14b8be8f594091563e6 ${HF}/PP-OCRv6_tiny_rec_onnx/resolve/2612ab37152ae0a677521bae4e1e3d4fb4cf7c30/inference.onnx /out/models/tiny/rec.onnx
ADD --checksum=sha256:66170210bad538e83fff3c4a3867e547d6bf20b50d64b20347c4b913f3034ea1 ${HF}/PP-OCRv6_tiny_rec_onnx/resolve/2612ab37152ae0a677521bae4e1e3d4fb4cf7c30/inference.yml /tmp/tiny.yml
COPY ocr/LICENSE-MODELS /out/models/LICENSE
COPY ocr/NOTICE /out/NOTICE
RUN for m in small tiny; do /out/hearth-ocr dict /tmp/$m.yml > /out/models/$m/dict.txt; done \
 && chmod 644 /out/models/*/* \
 && test "$(wc -l < /out/models/small/dict.txt)" -gt 10000 && test "$(wc -l < /out/models/tiny/dict.txt)" -gt 5000
FROM scratch AS ocr-out
COPY --from=ocr /out/ /

# Typst (docs/decisions.md, "Typst documents"): the compiler's own
# release binary (static, musl), pinned by version and checksum. The
# browser's preview runs the same version (web/package.json's
# @myriaddreamin/typst-ts-web-compiler, built from typst 0.14.2) with the
# same fonts (typst/fonts). scripts/fetch-typst.sh reads these two lines
# to fetch the same binary for the tests.
# (On the rust image, already pulled for the engines, which has xz.)
FROM rust:1.100.0-trixie@sha256:223cc32ddca8f3ee90c436dbc94b6b5f052ea7f9653c5201e9612f08ad7d21b8 AS typst
ARG TYPST_VERSION=0.14.2
ARG TYPST_SHA256=a6044cbad2a954deb921167e257e120ac0a16b20339ec01121194ff9d394996d
ADD --checksum=sha256:${TYPST_SHA256} https://github.com/typst/typst/releases/download/v${TYPST_VERSION}/typst-x86_64-unknown-linux-musl.tar.xz /tmp/typst.tar.xz
RUN tar -xJf /tmp/typst.tar.xz -C /tmp && install -D -m 755 /tmp/typst-x86_64-unknown-linux-musl/typst /out/typst \
 && install -D -m 644 /tmp/typst-x86_64-unknown-linux-musl/LICENSE /out/LICENSE \
 && /out/typst --version | grep -q "^typst ${TYPST_VERSION} "

# restic (docs/decisions.md, "Backups"): the server's backup program, its
# own static release binary, pinned by version and checksum.
# scripts/fetch-restic.sh reads these two lines to fetch the same binary
# for the tests.
FROM rust:1.100.0-trixie@sha256:223cc32ddca8f3ee90c436dbc94b6b5f052ea7f9653c5201e9612f08ad7d21b8 AS restic
ARG RESTIC_VERSION=0.19.1
ARG RESTIC_SHA256=f415415624dcc452f2a02b8c33641791a8c6d6d3b65bbb3543fcf9a25151585c
ADD --checksum=sha256:${RESTIC_SHA256} https://github.com/restic/restic/releases/download/v${RESTIC_VERSION}/restic_${RESTIC_VERSION}_linux_amd64.bz2 /tmp/restic.bz2
RUN bunzip2 /tmp/restic.bz2 && install -D -m 755 /tmp/restic /out/restic \
 && /out/restic version | grep -q "^restic ${RESTIC_VERSION} " && mkdir -p /out/work

# The web app (web/), built into internal/web/dist, then held to its size
# ceilings (web/size-budget.json): a build over one fails here, so a
# deploy cannot ship a first page that grew past them (2026-11-25: main
# had, through merges made where nothing ran the check).
FROM node:22.22.2-bookworm-slim@sha256:9f6d5975c7dca860947d3915877f85607946403fc55349f39b4bc3688448bb6e AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
# The Typst preview's fonts and the new document's templates.
COPY typst/fonts/ ../typst/fonts/
COPY typst/templates/ ../typst/templates/
# The letters the picture editor's Text tool shows: the picture engine's
# own, so the preview is what is saved.
COPY imageops/fonts/ ../imageops/fonts/
# The manual, which the build packs into Help (scripts/help-docs.mjs).
COPY docs/manual/ ../docs/manual/
COPY --from=crypt /pkg/ src/crypt/pkg/
COPY --from=pdftext /pkg/ src/screens/pdf/textedit/pkg/
RUN mkdir -p ../internal/web/dist && npm run build && npm run size -- --check >/dev/null

# The binary: static (no C library at run time), with the web app embedded.
FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY --from=web /src/internal/web/dist/ internal/web/dist/
COPY --from=onenote /out/hearth-onenote.wasm internal/notes/importer/onenote/wasm/
ARG REVISION=""
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X hearth/internal/observe.Revision=${REVISION}" -o /hearth ./cmd/hearth
# The jail every Typst compile runs in, and that sets every engine's
# limits before it starts (internal/confined, cmd/hearth-jail): a small
# static program beside /hearth, where the server looks for it
# and refuses to start without it. Checked here to run (it answers its
# usage when given nothing to do).
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /hearth-jail ./cmd/hearth-jail \
 && /hearth-jail 2>&1 | grep -q "^hearth-jail: usage"
# The Typst package mirror's folder (internal/typstpkg, TYPST_PACKAGES),
# empty and owned by the image's user, so the named volume mounted on it
# starts owned by that user too (distroless has no shell to make it).
RUN install -d -o 65532 -g 65532 /typst-packages
# The large temporary files' folders (SCRATCH_DIR, internal/scratch):
# one per role in the compose file's volume scratch, which starts from
# these, so they are owned by the image's user with no step on the host.
RUN install -d -o 65532 -g 65532 /scratch /scratch/web /scratch/jobs

# ffmpeg, built static (no C library at run time), for video poster frames
# (internal/preview) and Talk's video stickers (internal/stickers); FFMPEG_PATH.
# 9.0.2, pinned by digest. 7.1.1 refused every video whose colour matrix
# is marked "reserved" ("Invalid color space", 16 phone videos on live
# with no poster frame, 2026-12-14); 9.0 reads it as unspecified.
FROM mwader/static-ffmpeg:9.0.2@sha256:7d9bdaaf887f7e6ce6151f67325c344074b5ff1fb75316011c3376503e449a7b AS ffmpeg
# The same program for the tests (scripts/build-image-engine.sh takes this
# stage alone and puts it beside hearth-image): Talk's video stickers are
# converted by ffmpeg inside the jail, which runs a static program only
# (internal/stickers), so a test machine's own ffmpeg will not do.
FROM scratch AS ffmpeg-out
COPY --from=ffmpeg /ffmpeg /ffmpeg

# Run: the binary on distroless (no shell, no package manager). Its own
# health check is `hearth healthcheck`. distroless/cc rather than
# /static: the same image with glibc and libstdc++ added, which the text
# recognition helper needs (ONNX Runtime); every other program here is
# static and runs on either. Debian 13, the release the Rust stages build
# on, so the helper finds the glibc it was linked against.
FROM gcr.io/distroless/cc-debian13:nonroot@sha256:29ee70762214fe8190cea04ef1c0a84a8365879e047ce8f911ae5a5ab2355fa2
COPY --from=ffmpeg /ffmpeg /usr/local/bin/ffmpeg
COPY --from=pdfengine /out/hearth-pdf /usr/local/bin/hearth-pdf
COPY --from=imageops /out/hearth-image /usr/local/bin/hearth-image
COPY --from=ocr /out/hearth-ocr /usr/local/bin/hearth-ocr
COPY --from=ocr /out/models/ /usr/local/share/hearth-ocr/models/
COPY --from=ocr /out/NOTICE /usr/local/share/hearth-ocr/NOTICE
COPY --from=typst /out/typst /usr/local/bin/typst
COPY --from=typst /out/LICENSE /usr/local/share/typst/LICENSE
COPY --from=restic /out/restic /usr/local/bin/restic
# The backup's work folder, empty and owned by nonroot, so the volume
# mounted there (deploy/docker-compose.yml) starts owned by it too.
COPY --from=restic --chown=65532:65532 /out/work/ /data/backup-work/
COPY typst/fonts/ /usr/local/share/typst/fonts/
COPY --from=build /hearth /hearth
COPY --from=build /hearth-jail /hearth-jail
COPY --from=build --chown=65532:65532 /typst-packages /data/typst-packages
# The Immich picker's picture cache (IMMICH_CACHE_DIR): a named volume
# started from this empty folder, so owned by 65532.
COPY --from=build --chown=65532:65532 /typst-packages /data/immich-cache
COPY --from=build --chown=65532:65532 /scratch /data/scratch
# The web app's files kept from one release to the next (WEB_ASSETS_DIR):
# a named volume started from this empty folder, so owned by 65532.
COPY --from=build --chown=65532:65532 /typst-packages /data/web-assets
# The bridge's temporary files (deploy/docker-compose.yml, hearth-bridge):
# a volume of its own, started from these folders (it uses web/).
COPY --from=build --chown=65532:65532 /scratch /data/scratch-bridge
EXPOSE 8080 9090
ENTRYPOINT ["/hearth"]
CMD ["serve"]
