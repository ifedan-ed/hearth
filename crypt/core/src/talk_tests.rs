//! Talk's behaviour tests: round trips, and every way a sealed identity,
//! unlock wrap, room key or message can be damaged, moved or misattributed
//! must be refused (docs/talk-format.md, "What a reader checks").

use proptest::prelude::*;
use zeroize::Zeroizing;

use crate::identity::Identity;
use crate::talk::{self, Head, Keyring, kind};
use crate::{Error, prim};

fn person(n: u8) -> Identity {
    Identity::from_seeds(&[n; 32], &[n + 100; 32])
}

fn head(room: u64, generation: u32, sender: u64) -> Head {
    Head { kind: kind::MESSAGE, room, generation, sender, sender_pgen: 1, reference: 0, client: [7; 16] }
}

#[test]
fn identity_opens_only_for_its_account_and_generation() {
    let id = person(1);
    let unlock = [9u8; 32];
    let sealed = talk::seal_identity(&unlock, &id, 42, 1).unwrap();
    assert_eq!(sealed.len(), talk::SEALED_IDENTITY_LEN);
    let pubb = id.public_bundle();
    assert_eq!(talk::open_identity(&unlock, &sealed, &pubb, 42, 1).unwrap().public_bundle(), pubb);
    assert_eq!(talk::open_identity(&[8; 32], &sealed, &pubb, 42, 1).err(), Some(Error::Auth));
    assert_eq!(talk::open_identity(&unlock, &sealed, &pubb, 43, 1).err(), Some(Error::Auth));
    assert!(talk::open_identity(&unlock, &sealed, &pubb, 42, 2).is_err());
    // Another person's public bundle: the opened keys do not match it.
    assert!(talk::open_identity(&unlock, &sealed, &person(2).public_bundle(), 42, 1).is_err());
    for i in 0..sealed.len() {
        let mut t = sealed.clone();
        t[i] ^= 1;
        assert!(talk::open_identity(&unlock, &t, &pubb, 42, 1).is_err(), "byte {i}");
    }
}

#[test]
fn prf_wrap_opens_only_with_its_output_and_account() {
    let unlock = [5u8; 32];
    let out = [3u8; 32];
    let w = talk::prf_wrap(&out, &unlock, 7, &[1; 32]).unwrap();
    assert_eq!(w.len(), talk::UNLOCK_WRAP_LEN);
    assert_eq!(*talk::prf_unwrap(&out, &w, 7).unwrap(), unlock);
    assert_eq!(talk::prf_unwrap(&[4; 32], &w, 7).err(), Some(Error::Auth));
    assert_eq!(talk::prf_unwrap(&out, &w, 8).err(), Some(Error::Auth));
    // A wrap claiming another credential no longer opens.
    let mut t = w.clone();
    t[6] ^= 1;
    assert_eq!(talk::prf_unwrap(&out, &t, 7).err(), Some(Error::Auth));
    // A PRF output that is not 32 bytes is refused, never stretched.
    assert_eq!(talk::prf_unwrap(&[3; 31], &w, 7).err(), Some(Error::Invalid));
    assert_eq!(talk::prf_input(), prim::sha256(b"hearth talk unlock v1"));
}

#[test]
fn room_keys_open_only_for_their_generation_and_commitment() {
    let alice = person(1);
    let bob = person(2);
    let g = talk::new_generation(&alice, 10, 1, 1, 1).unwrap();
    talk::verify_generation(&alice.public_bundle(), 10, 1, 1, 1, &g.commitment, &g.signature).unwrap();
    // Signed by someone else, or for another room or generation: refused.
    assert!(talk::verify_generation(&bob.public_bundle(), 10, 1, 1, 1, &g.commitment, &g.signature).is_err());
    assert!(talk::verify_generation(&alice.public_bundle(), 11, 1, 1, 1, &g.commitment, &g.signature).is_err());
    let w = talk::wrap_room_key(&bob.public_bundle(), &g.key, 10, 1).unwrap();
    assert_eq!(*talk::unwrap_room_key(&bob, &w, 10, 1, &g.commitment).unwrap(), *g.key);
    assert!(talk::unwrap_room_key(&bob, &w, 10, 2, &g.commitment).is_err());
    assert!(talk::unwrap_room_key(&bob, &w, 11, 1, &g.commitment).is_err());
    // A wrap of some other key (a server making its own) fails the
    // commitment.
    let other = talk::wrap_room_key(&bob.public_bundle(), &[1; 32], 10, 1).unwrap();
    assert_eq!(talk::unwrap_room_key(&bob, &other, 10, 1, &g.commitment).err(), Some(Error::Auth));
}

#[test]
fn messages_round_trip_and_refuse_tampering() {
    let alice = person(1);
    let key = [4u8; 32];
    let h = head(10, 1, 1);
    let m = talk::seal_message(&alice, &key, &h, b"hello").unwrap();
    let (got, p) = talk::open_message(&key, &alice.public_bundle(), &m).unwrap();
    assert_eq!((got, p.as_slice()), (h, &b"hello"[..]));
    // Every flipped byte (header, body, signature) is refused.
    for i in 0..m.len() {
        let mut t = m.clone();
        t[i] ^= 0x40;
        assert!(talk::open_message(&key, &alice.public_bundle(), &t).is_err(), "byte {i}");
    }
    // Another sender's key, another room key: refused.
    assert!(talk::open_message(&key, &person(2).public_bundle(), &m).is_err());
    assert!(talk::open_message(&[5; 32], &alice.public_bundle(), &m).is_err());
}

#[test]
fn a_message_moved_or_reattributed_does_not_open() {
    let alice = person(1);
    let mallory = person(3);
    let key = [4u8; 32];
    let m = talk::seal_message(&alice, &key, &head(10, 1, 1), b"pay bob").unwrap();
    // Replayed into another room with the same key (a member of both who
    // rewrites the header): the signature and the seal both break.
    let mut moved = m.clone();
    moved[6..14].copy_from_slice(&11u64.to_be_bytes());
    assert!(talk::open_message(&key, &alice.public_bundle(), &moved).is_err());
    // Re-signed by Mallory under Alice's name: the signature is Mallory's,
    // so with Alice's key it fails; with Mallory's it opens as sender 1 only
    // if Mallory also holds sender 1's key, which the keyring refuses below.
    let mut forged = m[..m.len() - talk::SIG_LEN].to_vec();
    let sig = mallory.sign(&[b"hearth talk message v1\0".as_slice(), &forged].concat());
    forged.extend_from_slice(&sig);
    assert!(talk::open_message(&key, &alice.public_bundle(), &forged).is_err());
    let mut ring = Keyring::new(2);
    ring.add_person(1, 1, &alice.public_bundle()).unwrap();
    ring.add_room_key(10, 1, Zeroizing::new(key));
    assert!(ring.open(&forged).is_err());
    assert!(ring.open(&m).is_ok());
}

#[test]
fn padding_hides_lengths_within_a_block() {
    let alice = person(1);
    let key = [4u8; 32];
    let short = talk::seal_message(&alice, &key, &head(1, 1, 1), b"a").unwrap();
    let longer = talk::seal_message(&alice, &key, &head(1, 1, 1), &[b'a'; 31]).unwrap();
    assert_eq!(short.len(), longer.len());
    let next = talk::seal_message(&alice, &key, &head(1, 1, 1), &[b'a'; 32]).unwrap();
    assert_eq!(next.len(), short.len() + talk::PAD);
    assert!(talk::seal_message(&alice, &key, &head(1, 1, 1), &vec![0; talk::MAX_PAYLOAD + 1]).is_err());
}

#[test]
fn keyring_seals_and_opens_across_people() {
    let (alice, bob) = (person(1), person(2));
    let mut a = Keyring::new(1);
    a.add_identity(1, person(1));
    a.add_person(2, 1, &bob.public_bundle()).unwrap();
    let g = a.new_generation(10, 1).unwrap();
    let w = talk::wrap_room_key(&bob.public_bundle(), &g.key, 10, 1).unwrap();
    let mut b = Keyring::new(2);
    b.add_identity(1, person(2));
    b.add_person(1, 1, &alice.public_bundle()).unwrap();
    b.open_room_key(&w, 10, 1, &g.commitment).unwrap();
    let m = a.seal(kind::MESSAGE, 10, 1, 0, [1; 16], b"hi bob").unwrap();
    assert_eq!(b.open(&m).unwrap().1, b"hi bob");
    // Unknown sender or missing room key: refused, never a panic.
    assert!(Keyring::new(3).open(&m).is_err());
}

#[test]
fn a_removed_member_reads_the_past_but_not_the_next_generation() {
    let (alice, bob) = (person(1), person(2));
    let mut a = Keyring::new(1);
    a.add_identity(1, person(1));
    let g1 = a.new_generation(10, 1).unwrap();
    let mut b = Keyring::new(2);
    b.add_identity(1, person(2));
    b.add_person(1, 1, &alice.public_bundle()).unwrap();
    b.open_room_key(&talk::wrap_room_key(&bob.public_bundle(), &g1.key, 10, 1).unwrap(), 10, 1, &g1.commitment).unwrap();
    let before = a.seal(kind::MESSAGE, 10, 1, 0, [1; 16], b"before").unwrap();
    // Bob is removed: the next sender makes generation 2, wrapped only for
    // those who stay. Bob holds every key he ever had and still cannot.
    let _g2 = a.new_generation(10, 2).unwrap();
    let after = a.seal(kind::MESSAGE, 10, 2, 0, [2; 16], b"after").unwrap();
    assert_eq!(b.open(&before).unwrap().1, b"before");
    assert!(b.open(&after).is_err());
}

#[test]
fn a_whole_room_key_is_taken_only_with_its_record() {
    // A joiner of an open room is given generation 1's key whole (the
    // room's sealed copy): taken only when the creator signed that
    // generation and the key matches its commitment.
    let alice = person(1);
    let mut a = Keyring::new(1);
    a.add_identity(1, person(1));
    let g = a.new_generation(10, 1).unwrap();
    let mut b = Keyring::new(2);
    b.add_identity(1, person(2));
    b.add_person(1, 1, &alice.public_bundle()).unwrap();
    let key = a.export_room_key(10, 1).unwrap();
    assert_eq!(*key, *g.key);
    // Another key, another room or generation, a signature over another
    // commitment, an unknown creator, a short key: refused.
    let other = [9u8; 32];
    assert!(b.accept_generation(&other, 10, 1, 1, 1, &g.commitment, &g.signature).is_err());
    assert!(b.accept_generation(&*key, 11, 1, 1, 1, &g.commitment, &g.signature).is_err());
    assert!(b.accept_generation(&*key, 10, 2, 1, 1, &g.commitment, &g.signature).is_err());
    let made_up = talk::commitment(&other, 10, 1);
    assert!(b.accept_generation(&other, 10, 1, 1, 1, &made_up, &g.signature).is_err());
    assert!(b.accept_generation(&*key, 10, 1, 3, 1, &g.commitment, &g.signature).is_err());
    assert!(b.accept_generation(&key[..31], 10, 1, 1, 1, &g.commitment, &g.signature).is_err());
    assert!(Keyring::new(2).export_room_key(10, 1).is_err());
    // The real one is kept and opens the room's messages.
    b.accept_generation(&*key, 10, 1, 1, 1, &g.commitment, &g.signature).unwrap();
    let m = a.seal(kind::MESSAGE, 10, 1, 0, [1; 16], b"welcome").unwrap();
    assert_eq!(b.open(&m).unwrap().1, b"welcome");
}

proptest! {
    #![proptest_config(ProptestConfig::with_cases(64))]
    #[test]
    fn any_payload_round_trips(p in proptest::collection::vec(any::<u8>(), 0..300), client in any::<[u8; 16]>()) {
        let alice = person(1);
        let mut h = head(3, 2, 1);
        h.client = client;
        let m = talk::seal_message(&alice, &[6; 32], &h, &p).unwrap();
        prop_assert_eq!(talk::open_message(&[6; 32], &alice.public_bundle(), &m).unwrap().1, p);
    }

    #[test]
    fn any_bytes_never_panic(b in proptest::collection::vec(any::<u8>(), 0..400)) {
        let _ = talk::parse_message(&b);
        let _ = Keyring::new(1).open(&b);
        let _ = talk::prf_unwrap(&[1; 32], &b, 1);
        let _ = talk::open_identity(&[1; 32], &b, &person(1).public_bundle(), 1, 1);
    }
}
