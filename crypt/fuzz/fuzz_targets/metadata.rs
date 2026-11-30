//! Any text as a metadata envelope: parsing and verifying must refuse or
//! succeed, never panic.
#![no_main]
use hearth_crypt::identity::Identity;
use hearth_crypt::metadata;
use libfuzzer_sys::fuzz_target;

fuzz_target!(|data: &[u8]| {
    let text = String::from_utf8_lossy(data);
    let _ = metadata::parse(&text);
    let signer = Identity::from_seeds(&[1; 32], &[2; 32]).public_bundle();
    if let Ok(body) = metadata::open(&text, &signer, "1", 0) {
        let _ = metadata::decrypt(&body, &[3; 32]);
    }
});
