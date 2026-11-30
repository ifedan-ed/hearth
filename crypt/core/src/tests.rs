//! Behaviour tests: round trips (also with proptest), and every way a
//! sealed stream, wrap, account or metadata document can be damaged or
//! misused must be refused.

use base64::Engine;
use base64::engine::general_purpose::STANDARD as B64;
use proptest::prelude::*;
use zeroize::Zeroizing;

use crate::account::{self, Cost};
use crate::identity::{Identity, PublicIdentity};
use crate::metadata::{self, Draft, Member};
use crate::prim::{self, hex};
use crate::stream::{self, Decryptor, Encryptor, Header, KeySource, StreamKey};
use crate::vectors::pattern;
use crate::{Error, wrap};

const FK: [u8; 32] = [7; 32];
const OWNER: [u8; 32] = [9; 32];

fn file_key() -> KeySource {
    KeySource::File(Zeroizing::new(FK))
}

fn sealed(n: usize, keyed: bool) -> Vec<u8> {
    let h = if keyed {
        Header::new_keyed(12, &[1; 16], &[2; 16], &OWNER, &FK, &[3; 12]).unwrap()
    } else {
        Header::new(12, &[1; 16]).unwrap()
    };
    stream::encrypt(&FK, h, &pattern(n))
}

fn source(keyed: bool) -> KeySource {
    if keyed { KeySource::Owner(Zeroizing::new(OWNER)) } else { file_key() }
}

#[test]
fn stream_round_trips_at_the_edges() {
    for keyed in [false, true] {
        for n in [0, 1, 4095, 4096, 4097, 8192, 3 * 4096 + 5] {
            let s = sealed(n, keyed);
            let hl = if keyed { 100 } else { 24 };
            assert_eq!(s.len() as u64, stream::sealed_size(n as u64, 12, hl).unwrap());
            assert_eq!(stream::plain_size(s.len() as u64, 12, hl).unwrap(), n as u64);
            assert_eq!(stream::decrypt(source(keyed), &s).unwrap(), pattern(n), "n={n} keyed={keyed}");
        }
    }
}

#[test]
fn every_flipped_byte_is_refused() {
    for keyed in [false, true] {
        let s = sealed(4097, keyed);
        for i in 0..s.len() {
            for bit in [0x01u8, 0x80] {
                let mut t = s.clone();
                t[i] ^= bit;
                assert!(stream::decrypt(source(keyed), &t).is_err(), "byte {i} bit {bit:#x} keyed={keyed}");
            }
        }
    }
}

#[test]
fn truncation_reordering_and_extension_are_refused() {
    let s = sealed(3 * 4096 + 5, false);
    let full = 4096 + 16;
    let h = 24;
    let chunk = |i: usize| &s[h + i * full..(h + (i + 1) * full).min(s.len())];
    // Drop the last chunk: the third becomes last, and was not sealed as last.
    let cut = &s[..h + 3 * full];
    assert_eq!(stream::decrypt(file_key(), cut), Err(Error::Auth));
    // Cut in the middle of a chunk, and at every length down to the header.
    for len in (h..s.len()).step_by(97) {
        assert!(stream::decrypt(file_key(), &s[..len]).is_err(), "len {len}");
    }
    // Swap two chunks.
    let swapped = [&s[..h], chunk(1), chunk(0), chunk(2), chunk(3)].concat();
    assert_eq!(stream::decrypt(file_key(), &swapped), Err(Error::Auth));
    // Append a byte, a copy of the last chunk, or a whole new stream.
    for extra in [vec![0u8], chunk(3).to_vec(), s.clone()] {
        let longer = [s.clone(), extra].concat();
        assert!(stream::decrypt(file_key(), &longer).is_err());
    }
    // The streaming decryptor, fed in odd pieces, refuses the cut stream at finish.
    let mut d = Decryptor::new(file_key());
    for piece in cut.chunks(1000) {
        d.update(piece).unwrap();
    }
    assert_eq!(d.finish(), Err(Error::Auth));
}

#[test]
fn an_empty_last_chunk_after_others_is_refused() {
    // 4096 bytes sealed by hand as a full chunk plus an empty last one: a
    // stream the encryptor never makes, so readers must refuse it.
    let h = Header::new(12, &[1; 16]).unwrap();
    let k = StreamKey::new(&FK, h.clone());
    let s = [h.as_bytes().to_vec(), k.seal_chunk(0, false, &pattern(4096)), k.seal_chunk(1, true, &[])].concat();
    assert!(stream::decrypt(file_key(), &s).is_err());
    assert!(k.open_chunk(1, true, &k.seal_chunk(1, true, &[])).is_err());
}

#[test]
fn unknown_header_fields_are_refused() {
    let s = sealed(10, false);
    for (at, v) in [(0, b'X'), (4, 2), (5, 2), (6, 11), (6, 25), (7, 2), (7, 0x81)] {
        let mut t = s.clone();
        t[at] = v;
        assert_eq!(Header::parse(&t).err(), Some(Error::Invalid), "byte {at} = {v}");
        assert!(stream::decrypt(file_key(), &t).is_err());
    }
    assert_eq!(Header::parse(&s[..23]).err(), Some(Error::Invalid));
    let k = sealed(10, true);
    assert_eq!(Header::parse(&k[..99]).err(), Some(Error::Invalid));
}

#[test]
fn a_wrong_key_is_refused() {
    assert_eq!(stream::decrypt(KeySource::File(Zeroizing::new([8; 32])), &sealed(5000, false)), Err(Error::Auth));
    assert_eq!(stream::decrypt(KeySource::Owner(Zeroizing::new([8; 32])), &sealed(5000, true)), Err(Error::Auth));
    // A keyed header asked for its key block without one.
    assert_eq!(Header::new(12, &[0; 16]).unwrap().unwrap_file_key(&OWNER).err(), Some(Error::Invalid));
}

#[test]
fn sizes_no_plaintext_gives_are_refused() {
    // Header only; a lone tag after full chunks; a fragment shorter than a tag.
    for bad in [23u64, 24 + 15, 24 + 4112 + 16, 24 + 4112 + 5, 24 + 2 * 4112 + 16] {
        assert_eq!(stream::plain_size(bad, 12, 24), Err(Error::Invalid), "{bad}");
    }
    assert_eq!(stream::plain_size(40, 11, 24), Err(Error::Invalid));
    assert_eq!(stream::plain_size(40, 12, 25), Err(Error::Invalid));
    assert_eq!(stream::sealed_size(u64::MAX - 10, 12, 24), Err(Error::Invalid));
}

#[test]
fn spans_open_exactly_the_range() {
    let n = 3 * 4096 + 5;
    let s = sealed(n, true);
    let h = Header::parse(&s).unwrap();
    let key = StreamKey::new(&h.unwrap_file_key(&OWNER).unwrap(), h);
    let plain = pattern(n);
    for (off, len) in [(0, 1), (0, n), (4095, 2), (4096, 4096), (8000, 10_000), (n - 1, 5), (n, 3), (n + 9, 3), (5, 0)] {
        let sp = stream::span(n as u64, off as u64, len as u64, 12, 100).unwrap();
        let bytes = &s[sp.sealed_offset as usize..(sp.sealed_offset + sp.sealed_len) as usize];
        let got = key.open_span(&sp, bytes).unwrap();
        let end = (off + len).min(n);
        assert_eq!(got, plain[off.min(n)..end.max(off.min(n))].to_vec(), "{off}+{len}");
    }
}

#[test]
fn streaming_in_odd_pieces_matches_whole_buffers() {
    let data = pattern(5 * 4096 + 77);
    let h = Header::new(12, &[4; 16]).unwrap();
    let whole = stream::encrypt(&FK, h.clone(), &data);
    let mut e = Encryptor::new(&FK, h);
    let mut pieced = Vec::new();
    for p in data.chunks(333) {
        pieced.extend(e.update(p));
    }
    pieced.extend(e.finish());
    assert_eq!(pieced, whole);
    let mut d = Decryptor::new(file_key());
    let mut out = Vec::new();
    for p in whole.chunks(1001) {
        out.extend(d.update(p).unwrap());
    }
    out.extend(d.finish().unwrap());
    assert_eq!(out, data);
}

#[test]
fn chunk_nonces_follow_age() {
    assert_eq!(stream::chunk_nonce(0, false), [0; 12]);
    assert_eq!(stream::chunk_nonce(1, true), [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 1]);
    assert_eq!(stream::chunk_nonce(u64::MAX, false)[3..11], [0xff; 8]);
}

proptest! {
    #![proptest_config(ProptestConfig::with_cases(64))]
    #[test]
    fn any_plaintext_round_trips(data in proptest::collection::vec(any::<u8>(), 0..20_000), exp in 12u8..=13, piece in 1usize..5000) {
        let h = Header::new(exp, &[5; 16]).unwrap();
        let s = stream::encrypt(&FK, h, &data);
        prop_assert_eq!(stream::plain_size(s.len() as u64, exp, 24).unwrap(), data.len() as u64);
        let mut d = Decryptor::new(file_key());
        let mut out = Vec::new();
        for p in s.chunks(piece) { out.extend(d.update(p).unwrap()); }
        out.extend(d.finish().unwrap());
        prop_assert_eq!(out, data);
    }

    #[test]
    fn any_range_reads_right(n in 0u64..40_000, off in 0u64..41_000, len in 0u64..20_000) {
        let s = sealed(n as usize, false);
        let h = Header::parse(&s).unwrap();
        let key = StreamKey::new(&FK, h);
        let sp = stream::span(n, off, len, 12, 24).unwrap();
        let got = key.open_span(&sp, &s[sp.sealed_offset as usize..(sp.sealed_offset + sp.sealed_len) as usize]).unwrap();
        let p = pattern(n as usize);
        let start = off.min(n) as usize;
        let end = (off.saturating_add(len)).min(n) as usize;
        prop_assert_eq!(got, p[start..end.max(start)].to_vec());
    }

    #[test]
    fn decrypting_garbage_never_panics(data in proptest::collection::vec(any::<u8>(), 0..300)) {
        let _ = stream::decrypt(file_key(), &data);
        let _ = Header::parse(&data);
        let _ = metadata::parse(&String::from_utf8_lossy(&data));
        let _ = wrap::parse(&data);
    }
}

fn person(n: u8) -> Identity {
    Identity::from_seeds(&[n; 32], &[n + 100; 32])
}

#[test]
fn identity_bundles_round_trip() {
    let id = person(1);
    let back = Identity::from_private_bundle(&id.private_bundle()).unwrap();
    assert_eq!(back.public_bundle(), id.public_bundle());
    let p = PublicIdentity::parse(&id.public_bundle()).unwrap();
    assert_eq!(p.fingerprint(), id.fingerprint());
    let mut bad = id.public_bundle();
    bad[0] = b'X';
    assert!(PublicIdentity::parse(&bad).is_err());
    assert!(Identity::from_private_bundle(&id.private_bundle()[..68]).is_err());
    assert_eq!(crate::identity::fingerprint_display(&[0xab; 32]).len(), 64 + 15);
}

#[test]
fn wraps_open_only_for_their_person_and_context() {
    let alice = person(1);
    let bob = person(2);
    let w = wrap::wrap(&alice.public_bundle(), &FK, b"folder:1:gen:1").unwrap();
    assert_eq!(w.len(), wrap::WRAPPED_LEN);
    assert_eq!(*wrap::unwrap(&alice, &w, b"folder:1:gen:1").unwrap(), FK);
    assert_eq!(wrap::unwrap(&alice, &w, b"folder:1:gen:2").err(), Some(Error::Auth));
    assert_eq!(wrap::unwrap(&bob, &w, b"folder:1:gen:1").err(), Some(Error::Invalid));
    // Two wraps of the same key differ (fresh encapsulation each time).
    assert_ne!(w, wrap::wrap(&alice.public_bundle(), &FK, b"folder:1:gen:1").unwrap());
    for i in [0, 5, 40, 37 + 1119, w.len() - 1] {
        let mut t = w.clone();
        t[i] ^= 1;
        assert!(wrap::unwrap(&alice, &t, b"folder:1:gen:1").is_err(), "byte {i}");
    }
}

const CHEAP: Cost = Cost { memory_kib: 19 * 1024, passes: 1, lanes: 1 };

fn account_of(id: &Identity, pass: &str) -> account::Created {
    account::create_with(id, &[11; 32], &[12; 32], pass, CHEAP, &[1; 12], &[2; 16], &[3; 12], &[4; 12]).unwrap()
}

#[test]
fn accounts_unlock_with_passphrase_or_recovery_only() {
    let id = person(3);
    let c = account_of(&id, "pass one");
    let fp = id.fingerprint();
    let un = account::unlock(&c.public, &c.sealed_private, &c.pass_wrap, "pass one").unwrap();
    assert_eq!(un.fingerprint(), fp);
    assert_eq!(account::unlock(&c.public, &c.sealed_private, &c.pass_wrap, "pass two").err(), Some(Error::Auth));
    let text = c.recovery_key.to_string();
    assert_eq!(text.len(), 52 + 12);
    let lower = text.to_lowercase().replace('-', " ");
    assert_eq!(account::unlock_recovery(&c.public, &c.sealed_private, &c.recovery_wrap, &lower).unwrap().fingerprint(), fp);
    let mut wrong = text.clone().into_bytes();
    wrong[0] = if wrong[0] == b'A' { b'B' } else { b'A' };
    assert!(account::unlock_recovery(&c.public, &c.sealed_private, &c.recovery_wrap, std::str::from_utf8(&wrong).unwrap()).is_err());
    // Another person's public bundle: the wrap's additional data differs.
    let other = person(4).public_bundle();
    assert!(account::unlock(&other, &c.sealed_private, &c.pass_wrap, "pass one").is_err());
}

#[test]
fn passphrases_change_and_reset() {
    let id = person(5);
    let c = account_of(&id, "old");
    assert!(account::change_passphrase(&c.public, &c.sealed_private, &c.pass_wrap, "wrong", "new").is_err());
    let w = account::change_passphrase(&c.public, &c.sealed_private, &c.pass_wrap, "old", "new").unwrap();
    assert!(account::unlock(&c.public, &c.sealed_private, &w, "new").is_ok());
    let w2 = account::reset_passphrase(&c.public, &c.sealed_private, &c.recovery_wrap, &c.recovery_key, "newer").unwrap();
    assert!(account::unlock(&c.public, &c.sealed_private, &w2, "newer").is_ok());
    let (rw, text) = account::new_recovery(&c.public, &c.sealed_private, &w2, "newer").unwrap();
    assert!(account::unlock_recovery(&c.public, &c.sealed_private, &rw, &text).is_ok());
    assert!(account::unlock_recovery(&c.public, &c.sealed_private, &rw, &c.recovery_key).is_err());
}

#[test]
fn weak_or_huge_costs_are_refused() {
    let id = person(6);
    let c = account_of(&id, "p");
    for (at, v) in [(6usize, 1u32), (6, 2 * 1024 * 1024), (10, 0), (10, 17), (14, 0), (14, 9)] {
        let mut w = c.pass_wrap.clone();
        w[at..at + 4].copy_from_slice(&v.to_be_bytes());
        assert_eq!(account::unlock(&c.public, &c.sealed_private, &w, "p").err(), Some(Error::Invalid));
    }
}

#[test]
fn recovery_text_round_trips() {
    for k in [[0u8; 32], [0xff; 32], prim::random().unwrap()] {
        let t = account::recovery_text(&k);
        assert_eq!(*account::parse_recovery(&t).unwrap(), k);
    }
    assert!(account::parse_recovery("ABCD").is_err());
    assert!(account::parse_recovery(&"U".repeat(52)).is_err());
    // Non-zero padding bits in the last character.
    let mut t = account::recovery_text(&[0; 32]).to_string();
    t.pop();
    t.push('1');
    assert!(account::parse_recovery(&t).is_err());
}

fn draft(alice: &Identity, bob: &Identity, key: &[u8; 32], counter: u64, bob_writes: bool) -> Draft {
    let ctx = metadata::wrap_context("42", 1);
    let m = |user: &str, id: &Identity, write| Member {
        user: user.into(),
        fp: hex(&id.fingerprint()),
        write,
        key: B64.encode(wrap::wrap(&id.public_bundle(), key, &ctx).unwrap()),
    };
    Draft { folder: "42".into(), counter, generation: 1, members: vec![m("alice", alice, true), m("bob", bob, bob_writes)] }
}

const ENTRIES: &str = r#"{"entries":{}}"#;

#[test]
fn metadata_round_trips_and_binds_everything() {
    let (alice, bob) = (person(7), person(8));
    let key = [21u8; 32];
    let env = metadata::seal(&draft(&alice, &bob, &key, 5, false), ENTRIES, &key, &alice).unwrap();
    let body = metadata::open(&env, &alice.public_bundle(), "42", 5).unwrap();
    let w = B64.decode(&body.members[1].key).unwrap();
    let fk = wrap::unwrap(&bob, &w, &metadata::wrap_context("42", body.generation)).unwrap();
    assert_eq!(metadata::decrypt(&body, &fk).unwrap(), ENTRIES);
    // Replay of an older counter, another folder, the wrong signer key.
    assert_eq!(metadata::open(&env, &alice.public_bundle(), "42", 6).err(), Some(Error::Auth));
    assert_eq!(metadata::open(&env, &alice.public_bundle(), "43", 0).err(), Some(Error::Auth));
    assert_eq!(metadata::open(&env, &bob.public_bundle(), "42", 0).err(), Some(Error::Auth));
    // A reader (not a writer) cannot sign.
    assert_eq!(metadata::seal(&draft(&alice, &bob, &key, 5, false), ENTRIES, &key, &bob).err(), Some(Error::Invalid));
    // A changed body, signature or data does not verify or open.
    let mut v: serde_json::Value = serde_json::from_str(&env).unwrap();
    let mut b = B64.decode(v["body"].as_str().unwrap()).unwrap();
    let at = b.len() / 2;
    b[at] ^= 1;
    v["body"] = B64.encode(&b).into();
    assert!(metadata::open(&v.to_string(), &alice.public_bundle(), "42", 0).is_err());
    let mut wrong = body.clone();
    wrong.counter += 1;
    assert_eq!(metadata::decrypt(&wrong, &fk).err(), Some(Error::Auth));
    // Not entries JSON.
    assert_eq!(metadata::seal(&draft(&alice, &bob, &key, 5, false), "[]", &key, &alice).err(), Some(Error::Invalid));
    // Unknown envelope fields or version.
    assert!(metadata::parse(r#"{"v":2,"body":"","signer":"","sig":""}"#).is_err());
}
