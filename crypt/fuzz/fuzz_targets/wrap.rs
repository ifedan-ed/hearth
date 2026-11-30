//! Any bytes as a wrapped key or public bundle: parsing and unwrapping
//! must refuse or open, never panic.
#![no_main]
use hearth_crypt::identity::{Identity, PublicIdentity};
use hearth_crypt::wrap;
use libfuzzer_sys::fuzz_target;

fuzz_target!(|data: &[u8]| {
    let me = Identity::from_seeds(&[1; 32], &[2; 32]);
    let _ = wrap::parse(data);
    let _ = PublicIdentity::parse(data);
    let _ = Identity::from_private_bundle(data);
    // Wraps made for `me` with a fuzzed body: put my fingerprint in place so
    // decapsulation and opening are reached, not just the fingerprint check.
    let mut w = data.to_vec();
    w.resize(wrap::WRAPPED_LEN, 0);
    w[..5].copy_from_slice(b"HRTW\x01");
    w[5..37].copy_from_slice(&me.fingerprint());
    let _ = wrap::unwrap(&me, &w, b"ctx");
});
