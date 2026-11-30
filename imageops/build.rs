//! libde265 (inside libheif, linked statically through libheif-sys)
//! picks its SIMD code at run time with GCC's CPU detection, which lives
//! in libgcc's static archive; Rust's musl link does not add that archive
//! by itself.
fn main() {
    println!("cargo:rustc-link-arg=-lgcc");
}
