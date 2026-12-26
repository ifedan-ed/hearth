//! The V2 formats against Bitwarden's own test values
//! (crypt/vectors/bitwarden.json says where they are from), and what
//! must be refused.

use super::format::*;
use base64::Engine;
use base64::engine::general_purpose::STANDARD as B64;
use serde_json::{Value, json};

fn vectors() -> Value {
    serde_json::from_str(include_str!("../../vectors/bitwarden.json")).unwrap()
}

fn bytes(v: &Value) -> Vec<u8> {
    B64.decode(v.as_str().unwrap()).unwrap()
}

fn key(v: &Value) -> Key {
    Key::parse(&bytes(v)).unwrap()
}

fn text<'a>(v: &'a Value, k: &str) -> &'a str {
    v[k].as_str().unwrap()
}

fn account(a: &Value) -> Result<Account, Error> {
    open_account(&key(&a["userKey"]), text(a, "privateKey"), text(a, "signingKey"), text(a, "signedPublicKey"), text(a, "securityState"))
}

#[test]
fn a_v2_account_opens_and_its_signatures_hold() {
    let v = vectors();
    let a = &v["account"];
    let k = key(&a["userKey"]);
    assert_eq!(k.id_hex(), text(a, "userKeyId"));
    assert_eq!(k.stored().to_vec(), bytes(&a["userKey"]));
    let got = account(a).unwrap();
    assert_eq!(got.private_key.unwrap().to_vec(), bytes(&a["rawPrivateKey"]));
    assert_eq!(got.public_key, bytes(&a["publicKey"]));
    assert_eq!(got.version, a["securityVersion"].as_u64().unwrap());
}

#[test]
fn a_changed_or_swapped_statement_is_refused() {
    let a = vectors()["account"].clone();
    // One statement passed off as the other (the namespace says which).
    let mut swapped = a.clone();
    swapped["securityState"] = a["signedPublicKey"].clone();
    assert_eq!(account(&swapped).err(), Some(Error::Refused));
    // Any changed byte in either.
    for name in ["securityState", "signedPublicKey"] {
        let mut raw = bytes(&a[name]);
        for at in [raw.len() / 2, raw.len() - 1] {
            raw[at] ^= 1;
            let mut bad = a.clone();
            bad[name] = B64.encode(&raw).into();
            assert!(account(&bad).is_err(), "{name} byte {at}");
            raw[at] ^= 1;
        }
    }
    // Another key, and a V1 key.
    let mut other = a.clone();
    other["userKey"] = B64.encode([7u8; 64]).into();
    assert_eq!(account(&other).err(), Some(Error::Refused));
}

#[test]
fn bitwardens_strings_items_and_files_open() {
    let v = vectors();
    let user = key(&v["account"]["userKey"]);
    let (name, content) = open(&user, text(&v["folder"], "name")).unwrap();
    assert_eq!((name.as_slice(), content), (text(&v["folder"], "plain").as_bytes(), Content::Text));
    for it in v["items"].as_array().unwrap() {
        let k = open_key(&user, text(it, "key")).unwrap();
        assert_eq!(k.stored().to_vec(), bytes(&it["itemKey"]));
        let (c, exact) = open_blob(&k, text(it, "data")).unwrap();
        assert!(exact);
        assert_eq!((&c["name"], &c["typeData"]["password"], &c["notes"]), (&it["name"], &it["password"], &it["notes"]));
        // Another item's key does not open it.
        assert!(open_blob(&user, text(it, "data")).is_err());
    }
    // V1 keys inside V2's envelope ("7." under a 64-byte key).
    let old = &v["v1Aead"];
    assert_eq!(open(&key(&old["key"]), text(old, "text")).unwrap().0.as_slice(), text(old, "plain").as_bytes());
    assert_eq!(open_key(&key(&old["key"]), text(old, "wrapped")).unwrap().stored().to_vec(), bytes(&old["inner"]));
}

#[test]
fn every_kind_of_sealed_item_comes_back_the_same() {
    let v = vectors();
    let item_key = Key::parse(&[9; 64]).unwrap();
    for kind in v["kinds"].as_array().unwrap() {
        let cek = key(&kind["cek"]);
        let data = json!({"format_version": 1, "wrapped_cek": seal_key(&item_key, &cek).unwrap(), "envelope": kind["envelope"]}).to_string();
        let (c, exact) = open_blob(&item_key, &data).unwrap();
        assert!(exact, "{}", kind["type"]);
        assert!(c["name"].as_str().unwrap().starts_with("Test "), "{c}");
        let again = open_blob(&item_key, &seal_blob(&item_key, &c).unwrap()).unwrap();
        assert_eq!(again, (c, true));
    }
}

#[test]
fn an_item_json_cannot_hold_is_shown_and_marked() {
    use ciborium::Value as C;
    let item_key = Key::parse(&[9; 64]).unwrap();
    let sealed = |more: C| {
        let v = C::Map(vec![("version".into(), "1".into()), ("content".into(), C::Map(vec![("name".into(), "x".into()), ("more".into(), more)]))]);
        seal_blob_cbor(&item_key, &v).unwrap()
    };
    for odd in [C::Bytes(vec![1]), C::Float(1.0), C::from(1u64 << 60), C::Tag(1, Box::new(C::Null)), C::Map(vec![(C::from(1), C::Null)]),
        C::Map(vec![("a".into(), C::Null), ("a".into(), C::Null)])] {
        let (c, exact) = open_blob(&item_key, &sealed(odd.clone())).unwrap();
        assert_eq!((&c["name"], exact), (&json!("x"), false), "{odd:?}");
    }
    assert!(open_blob(&item_key, &sealed(C::from(-5))).unwrap().1);
    // Later versions of the outside and of the content are not guessed at.
    let later = sealed(C::Null).replace("\"format_version\":1", "\"format_version\":2");
    assert_eq!(open_blob(&item_key, &later).err(), Some(Error::Unsupported));
    let v2 = seal_blob_cbor(&item_key, &C::Map(vec![("version".into(), "2".into()), ("content".into(), C::Null)])).unwrap();
    assert_eq!(open_blob(&item_key, &v2).err(), Some(Error::Unsupported));
}

#[test]
fn both_v2_algorithms_seal_and_open() {
    let v = vectors();
    let xaes = bytes(&v["account"]["userKey"]);
    // The same key under XChaCha20-Poly1305's number (-70000 is 3a0001116f,
    // -70010 is 3a00011179), which the first V2 accounts have.
    let at = xaes.windows(5).position(|w| w == [0x3a, 0, 1, 0x11, 0x79]).unwrap();
    let mut xchacha = xaes.clone();
    xchacha[at + 4] = 0x6f;
    for raw in [xaes, xchacha] {
        let k = Key::parse(&raw).unwrap();
        for n in [0usize, 1, 31, 32, 33, 300] {
            let data = vec![b'a'; n];
            let s = seal(&k, &data, Content::Text).unwrap();
            assert!(s.starts_with("7."));
            assert_eq!(open(&k, &s).unwrap().0.to_vec(), data);
        }
        // Lengths show in steps of 32 only.
        assert_eq!(seal(&k, b"a", Content::Text).unwrap().len(), seal(&k, &[b'a'; 31], Content::Text).unwrap().len());
        // A text is no key, and a changed byte opens nothing.
        let s = seal(&k, &[1; 64], Content::Text).unwrap();
        assert_eq!(open_key(&k, &s).err(), Some(Error::Refused));
        let mut raw = B64.decode(&s[2..]).unwrap();
        *raw.last_mut().unwrap() ^= 1;
        assert!(open(&k, &format!("7.{}", B64.encode(raw))).is_err());
        // A V2 key wrapped by a V1 one and by itself.
        for outer in [Key::parse(&[9; 64]).unwrap(), Key::parse(&bytes(&v["account"]["userKey"])).unwrap()] {
            assert_eq!(open_key(&outer, &seal_key(&outer, &k).unwrap()).unwrap().stored(), k.stored());
        }
    }
}

#[test]
fn an_upgrade_needs_both_halves() {
    let v = vectors();
    let new = key(&v["account"]["userKey"]);
    let (old, other) = (Key::parse(&[5; 64]).unwrap(), Key::parse(&[6; 64]).unwrap());
    let (a, b) = (seal_key(&new, &old).unwrap(), seal_key(&old, &new).unwrap());
    assert_eq!(upgrade(&old, &a, &b).unwrap().stored(), new.stored());
    assert_eq!(upgrade(&other, &a, &b).err(), Some(Error::Refused));
    // The new key opens some other old key: a made-up pair.
    assert_eq!(upgrade(&old, &seal_key(&new, &other).unwrap(), &b).err(), Some(Error::Refused));
    // A "new" key of the old kind.
    assert_eq!(upgrade(&old, &a, &seal_key(&old, &other).unwrap()).err(), Some(Error::Refused));
}

#[test]
fn nonsense_is_refused_without_a_panic() {
    let k = Key::parse(&[9; 64]).unwrap();
    for s in ["", "7", "7.", "7.AAAA", "2.", "2.a|b", "2.AAAA|AAAA|AAAA", "9.AAAA", "x.y"] {
        assert!(open(&k, s).is_err(), "{s}");
    }
    for len in [0, 1, 32, 63, 65, 66, 128, 400] {
        assert!(Key::parse(&vec![1; len]).is_err(), "{len}");
    }
    assert!(open_file(&k, &[]).is_err() && open_file(&k, &[7]).is_err() && open_file(&k, &[2, 0]).is_err());
}
