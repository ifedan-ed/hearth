//! Any bytes as sealed account parts and recovery text: refuse or open,
//! never panic, and never run Argon2id at a cost outside the allowed
//! bounds (a stored wrap must not exhaust a device).
#![no_main]
use hearth_crypt::account;
use hearth_crypt::identity::Identity;
use libfuzzer_sys::fuzz_target;

fuzz_target!(|data: &[u8]| {
    let public = Identity::from_seeds(&[1; 32], &[2; 32]).public_bundle();
    let text = String::from_utf8_lossy(data);
    let _ = account::parse_recovery(&text);
    let _ = account::unlock_recovery(&public, data, data, &text);
    // Passphrase wraps only when their cost field is the cheapest allowed,
    // so the fuzzer spends its time on parsing, not Argon2id.
    if data.len() == 94 && data[6..18] == [0, 0, 0x4c, 0, 0, 0, 0, 1, 0, 0, 0, 1] {
        let _ = account::unlock(&public, data, data, "p");
    }
});
