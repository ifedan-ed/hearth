//! Any bytes as a Talk message, sealed identity or unlock wrap: parsing
//! and opening must refuse or open, never panic.
#![no_main]
use hearth_crypt::identity::Identity;
use hearth_crypt::talk::{self, Keyring};
use libfuzzer_sys::fuzz_target;
use zeroize::Zeroizing;

fuzz_target!(|data: &[u8]| {
    let me = Identity::from_seeds(&[1; 32], &[2; 32]);
    let _ = talk::parse_message(data);
    let _ = talk::verify_message(&me.public_bundle(), data);
    let _ = talk::prf_unwrap(&[3; 32], data, 1);
    let _ = talk::open_identity(&[4; 32], data, &me.public_bundle(), 1, 1);
    // A message whose header names a known sender and room, so the
    // signature check and the seal are reached, not just the layout.
    let mut ring = Keyring::new(9);
    let _ = ring.add_person(1, 1, &me.public_bundle());
    ring.add_room_key(5, 1, Zeroizing::new([6; 32]));
    let mut m = data.to_vec();
    if m.len() >= talk::HEAD_LEN {
        m[..6].copy_from_slice(b"HRTM\x01\x01");
        m[6..14].copy_from_slice(&5u64.to_be_bytes());
        m[14..18].copy_from_slice(&1u32.to_be_bytes());
        m[18..26].copy_from_slice(&1u64.to_be_bytes());
        m[26..30].copy_from_slice(&1u32.to_be_bytes());
    }
    let _ = ring.open(&m);
});
