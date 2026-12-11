//! libde265 (inside libheif, linked statically through libheif-sys)
//! picks its SIMD code at run time with GCC's CPU detection, which lives
//! in libgcc's static archive; Rust's musl link does not add that archive
//! by itself.
//!
//! ThorVG (lottie.rs draws animated stickers with it) is built by
//! native.sh into /opt/native as a static C++ library with a C API; it
//! has no crate, so it is named here, with the C++ runtime after it (a
//! static link resolves a library's needs from those named later).
fn main() {
    println!("cargo:rustc-link-search=native=/opt/native/lib");
    println!("cargo:rustc-link-lib=static=thorvg-1");
    println!("cargo:rustc-link-lib=static=stdc++");
    println!("cargo:rustc-link-arg=-lgcc");
}
