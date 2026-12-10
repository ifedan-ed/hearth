#!/bin/sh
# Builds the C and C++ decoders hearth-image links statically, into
# /opt/native: dav1d (AV1, for AVIF), libde265 (HEVC, for HEIC), libheif
# (the HEIF container over both) and ThorVG (the Lottie renderer for
# animated stickers). Run inside the Alpine Rust image (the
# Dockerfile's imageops stage, and scripts/build-image-engine.sh through
# it), so everything is built for musl and linked into one static program.
#
# Each source is pinned by version and checksum. Only decoders are built:
# Hearth reads HEIC and AVIF but never writes HEIC (AVIF is written by the
# pure-Rust encoder in the crate), so no HEVC encoder is shipped.
set -eu
PREFIX=/opt/native
DAV1D=1.5.4 DAV1D_SHA=686616b7c69eb88d44459391ab25cac13b6647a3b288835c5784e71c1514a5c5
DE265=1.1.3 DE265_SHA=554228bd17788c99a7e63b37ab5634722190e6e2bf60c1dcb01cef328e133905
HEIF=1.23.7 HEIF_SHA=f7483e818503ea6224c8863e4a56ac02c7089021a98472c811c12aa19faf2475
TVG=1.1.4 TVG_SHA=efd8162187992d2ab33851a6da1668f05e2b5e725b307b344d2c1bdff44d7b0d
JOBS=${JOBS:-4}

fetch() { # url sha file
  wget -q -O "$3" "$1"
  echo "$2  $3" | sha256sum -c -
}

mkdir -p /tmp/native && cd /tmp/native
fetch "https://downloads.videolan.org/pub/videolan/dav1d/$DAV1D/dav1d-$DAV1D.tar.xz" "$DAV1D_SHA" dav1d.tar.xz
fetch "https://github.com/strukturag/libde265/releases/download/v$DE265/libde265-$DE265.tar.gz" "$DE265_SHA" de265.tar.gz
fetch "https://github.com/strukturag/libheif/releases/download/v$HEIF/libheif-$HEIF.tar.gz" "$HEIF_SHA" heif.tar.gz
fetch "https://github.com/thorvg/thorvg/archive/refs/tags/v$TVG.tar.gz" "$TVG_SHA" thorvg.tar.gz
tar xf dav1d.tar.xz && tar xf de265.tar.gz && tar xf heif.tar.gz && tar xf thorvg.tar.gz

# dav1d: the decoder only (no tools, no tests), with its assembly.
meson setup "dav1d-$DAV1D/build" "dav1d-$DAV1D" --prefix=$PREFIX --libdir=lib \
  --buildtype=release --default-library=static -Denable_tools=false -Denable_tests=false -Denable_examples=false
ninja -C "dav1d-$DAV1D/build" -j "$JOBS" install

# libde265: the decoder library only.
cmake -S "libde265-$DE265" -B de265-build -G Ninja -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX=$PREFIX \
  -DBUILD_SHARED_LIBS=OFF -DENABLE_SDL=OFF -DENABLE_DECODER=OFF -DENABLE_ENCODER=OFF
ninja -C de265-build -j "$JOBS" install

# libheif: decoding through libde265 and dav1d, built in (no plugin
# loading, so nothing is read from the disk at run time); every encoder
# and optional codec off.
PKG_CONFIG_PATH=$PREFIX/lib/pkgconfig cmake -S "libheif-$HEIF" -B heif-build -G Ninja -DCMAKE_BUILD_TYPE=Release \
  -DCMAKE_INSTALL_PREFIX=$PREFIX -DCMAKE_PREFIX_PATH=$PREFIX -DBUILD_SHARED_LIBS=OFF -DENABLE_PLUGIN_LOADING=OFF \
  -DWITH_LIBDE265=ON -DWITH_DAV1D=ON -DWITH_X265=OFF -DWITH_AOM_DECODER=OFF -DWITH_AOM_ENCODER=OFF \
  -DWITH_RAV1E=OFF -DWITH_SvtEnc=OFF -DWITH_KVAZAAR=OFF -DWITH_UVG266=OFF -DWITH_VVDEC=OFF -DWITH_VVENC=OFF \
  -DWITH_JPEG_DECODER=OFF -DWITH_JPEG_ENCODER=OFF -DWITH_OpenJPEG_DECODER=OFF -DWITH_OpenJPEG_ENCODER=OFF \
  -DWITH_OPENJPH_ENCODER=OFF -DWITH_OPENJPH_DECODER=OFF -DWITH_FFMPEG_DECODER=OFF -DWITH_LIBSHARPYUV=OFF \
  -DWITH_GDK_PIXBUF=OFF -DWITH_EXAMPLES=OFF -DWITH_EXAMPLE_HEIF_VIEW=OFF -DBUILD_TESTING=OFF -DWITH_FUZZERS=OFF \
  -DWITH_HEADER_COMPRESSION=OFF -DWITH_UNCOMPRESSED_CODEC=OFF
ninja -C heif-build -j "$JOBS" install

# ThorVG: the software renderer, the Lottie reader and the C API, nothing
# else. Off on purpose: every other reader and writer; file access (an
# animation can then name nothing on the disk); Lottie expressions (a
# JavaScript interpreter) and OpenMP (extra); threads (one small picture
# a job); AVX (simd: the build would require it of every processor).
meson setup "thorvg-$TVG/build" "thorvg-$TVG" --prefix=$PREFIX --libdir=lib \
  --buildtype=release --default-library=static -Dengines=cpu -Dloaders=lottie -Dsavers= -Dtools= -Dbindings=capi \
  -Dextra= -Dthreads=false -Dsimd=false -Dfile=false -Dstatic=true -Dlog=false -Dtests=false
ninja -C "thorvg-$TVG/build" -j "$JOBS" install
test -f $PREFIX/lib/libthorvg-1.a
rm -rf /tmp/native
