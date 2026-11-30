//! End-to-end public links (docs/encryption.md, "Public links (end to
//! end)"): the link key from the address's fragment (and a password, if
//! the link has one), the access proof the server checks against its
//! verifier, the sealed manifest that names what the link shows and holds
//! each file's key, and the keep that lets the folder's members copy a
//! link again and seal its manifest anew.
//!
//! The fragment is 32 random bytes made on the maker's device. Nothing here
//! sends it anywhere: the server only ever sees the proof (and keeps its
//! SHA-256), the sealed manifest and the sealed keep.
//!
//! Not independently reviewed yet.

use base64::Engine;
use base64::engine::general_purpose::URL_SAFE_NO_PAD as B64URL;
use zeroize::Zeroizing;

use crate::kdf;
use crate::prim::{self, NONCE};
use crate::{Error, Key, Result};

const MANIFEST_MAGIC: &[u8; 4] = b"HRTL";
const KEEP_MAGIC: &[u8; 4] = b"HRTN";
const VERSION: u8 = 1;

const KEY_INFO: &[u8] = b"hearth link key v1";
const KEY_PASSWORD_INFO: &[u8] = b"hearth link key v1 password";
const ACCESS_INFO: &[u8] = b"hearth link access v1";
const MANIFEST_INFO: &[u8] = b"hearth link manifest v1";
const KEEP_INFO: &[u8] = b"hearth link keep v1";

/// The password's Argon2id cost, fixed by the version (the passphrase's):
/// a server cannot ask a visitor's browser for more work, or for less.
pub const PASSWORD_MEMORY_KIB: u32 = 65536;
/// Argon2id passes.
pub const PASSWORD_PASSES: u32 = 3;
/// The password salt's length.
pub const SALT_LEN: usize = 16;

/// The largest manifest opened (a folder of tens of thousands of files):
/// the server bounds what it stores the same.
pub const MAX_MANIFEST: usize = 16 << 20;

/// A new link secret: 32 random bytes, the address's fragment.
pub fn new_secret() -> Result<Key> {
    prim::random_key()
}

/// The fragment as written in the address: unpadded base64url.
pub fn fragment(secret: &[u8; 32]) -> String {
    B64URL.encode(secret)
}

/// The secret back from an address's fragment; [`Error::Invalid`] for
/// anything that is not exactly 32 bytes in unpadded base64url.
pub fn parse_fragment(text: &str) -> Result<Key> {
    let raw = Zeroizing::new(B64URL.decode(text.trim()).map_err(|_| Error::Invalid)?);
    Ok(Zeroizing::new(prim::array(&raw)?))
}

/// A new random password salt.
pub fn new_salt() -> Result<[u8; SALT_LEN]> {
    prim::random()
}

/// The link key: from the secret alone, or with a password and its salt
/// (both needed; the password is stretched with Argon2id first).
pub fn link_key(secret: &[u8; 32], password: Option<(&str, &[u8])>) -> Result<Key> {
    link_key_at(secret, password, PASSWORD_MEMORY_KIB, PASSWORD_PASSES)
}

/// [`link_key`] at a given Argon2id cost: the tests' cheaper one. Links
/// themselves always use the version's.
pub(crate) fn link_key_at(secret: &[u8; 32], password: Option<(&str, &[u8])>, memory_kib: u32, passes: u32) -> Result<Key> {
    let Some((password, salt)) = password else {
        return Ok(prim::hkdf_key(None, secret, &[KEY_INFO]));
    };
    if salt.len() != SALT_LEN {
        return Err(Error::Invalid);
    }
    let stretched = kdf::argon2id(password.as_bytes(), salt, memory_kib, passes, 1)?;
    let mut ikm = Zeroizing::new([0u8; 64]);
    ikm[..32].copy_from_slice(secret);
    ikm[32..].copy_from_slice(stretched.as_ref());
    Ok(prim::hkdf_key(Some(salt), ikm.as_ref(), &[KEY_PASSWORD_INFO]))
}

/// The access proof the visitor sends once; the server keeps only its
/// SHA-256 ([`verifier`]).
pub fn access_proof(link_key: &[u8; 32]) -> Key {
    prim::hkdf_key(None, link_key, &[ACCESS_INFO])
}

/// What the server keeps to check a proof: SHA-256 of it.
pub fn verifier(link_key: &[u8; 32]) -> [u8; 32] {
    prim::sha256(access_proof(link_key).as_ref())
}

fn manifest_aad(token: &str) -> Vec<u8> {
    let mut aad = Vec::with_capacity(MANIFEST_INFO.len() + 1 + token.len());
    aad.extend_from_slice(MANIFEST_INFO);
    aad.push(0);
    aad.extend_from_slice(token.as_bytes());
    aad
}

/// Seals a manifest (its JSON, which the caller writes) for the link with
/// this token.
pub fn seal_manifest(link_key: &[u8; 32], token: &str, manifest: &[u8]) -> Result<Vec<u8>> {
    if manifest.len() > MAX_MANIFEST {
        return Err(Error::Invalid);
    }
    seal_manifest_with(link_key, token, manifest, &prim::random()?)
}

fn seal_manifest_with(link_key: &[u8; 32], token: &str, manifest: &[u8], nonce: &[u8; NONCE]) -> Result<Vec<u8>> {
    let key = prim::hkdf_key(None, link_key, &[MANIFEST_INFO]);
    let mut out = Vec::with_capacity(5 + NONCE + manifest.len() + prim::TAG);
    out.extend_from_slice(MANIFEST_MAGIC);
    out.push(VERSION);
    out.extend_from_slice(nonce);
    out.extend_from_slice(&prim::seal(&key, nonce, &manifest_aad(token), manifest));
    Ok(out)
}

/// Opens a sealed manifest and checks it is JSON with version 1; the
/// JSON's bytes as sealed.
pub fn open_manifest(link_key: &[u8; 32], token: &str, sealed: &[u8]) -> Result<Vec<u8>> {
    if sealed.len() < 5 + NONCE + prim::TAG || sealed.len() > MAX_MANIFEST + 5 + NONCE + prim::TAG || &sealed[..4] != MANIFEST_MAGIC || sealed[4] != VERSION {
        return Err(Error::Invalid);
    }
    let key = prim::hkdf_key(None, link_key, &[MANIFEST_INFO]);
    let nonce: [u8; NONCE] = prim::array(&sealed[5..5 + NONCE])?;
    let plain = prim::open(&key, &nonce, &manifest_aad(token), &sealed[5 + NONCE..])?;
    let v: serde_json::Value = serde_json::from_slice(&plain).map_err(|_| Error::Invalid)?;
    if v.get("v").and_then(|x| x.as_u64()) != Some(1) || !v.get("entries").is_some_and(|e| e.is_object()) {
        return Err(Error::Invalid);
    }
    Ok(plain)
}

fn keep_aad(folder: &str, generation: u64, token: &str) -> Vec<u8> {
    let mut aad = Vec::with_capacity(KEEP_INFO.len() + folder.len() + token.len() + 11);
    aad.extend_from_slice(KEEP_INFO);
    aad.push(0);
    aad.extend_from_slice(folder.as_bytes());
    aad.push(0);
    aad.extend_from_slice(&generation.to_be_bytes());
    aad.push(0);
    aad.extend_from_slice(token.as_bytes());
    aad
}

/// Seals the link's secret and key under the folder key of the generation
/// the link is made in, for the folder's members.
pub fn seal_keep(folder_key: &[u8; 32], folder: &str, generation: u64, token: &str, secret: &[u8; 32], link_key: &[u8; 32]) -> Result<Vec<u8>> {
    seal_keep_with(folder_key, folder, generation, token, secret, link_key, &prim::random()?)
}

fn seal_keep_with(folder_key: &[u8; 32], folder: &str, generation: u64, token: &str, secret: &[u8; 32], link_key: &[u8; 32], nonce: &[u8; NONCE]) -> Result<Vec<u8>> {
    let key = prim::hkdf_key(None, folder_key, &[KEEP_INFO]);
    let mut both = Zeroizing::new([0u8; 64]);
    both[..32].copy_from_slice(secret);
    both[32..].copy_from_slice(link_key);
    let mut out = Vec::with_capacity(5 + NONCE + 64 + prim::TAG);
    out.extend_from_slice(KEEP_MAGIC);
    out.push(VERSION);
    out.extend_from_slice(nonce);
    out.extend_from_slice(&prim::seal(&key, nonce, &keep_aad(folder, generation, token), both.as_ref()));
    Ok(out)
}

/// Opens a keep: the link's secret and key.
pub fn open_keep(folder_key: &[u8; 32], folder: &str, generation: u64, token: &str, sealed: &[u8]) -> Result<(Key, Key)> {
    if sealed.len() != 5 + NONCE + 64 + prim::TAG || &sealed[..4] != KEEP_MAGIC || sealed[4] != VERSION {
        return Err(Error::Invalid);
    }
    let key = prim::hkdf_key(None, folder_key, &[KEEP_INFO]);
    let nonce: [u8; NONCE] = prim::array(&sealed[5..5 + NONCE])?;
    let both = Zeroizing::new(prim::open(&key, &nonce, &keep_aad(folder, generation, token), &sealed[5 + NONCE..])?);
    Ok((Zeroizing::new(prim::array(&both[..32])?), Zeroizing::new(prim::array(&both[32..])?)))
}

#[cfg(test)]
mod tests {
    use super::*;

    const SECRET: [u8; 32] = [5; 32];
    const SALT: [u8; 16] = [6; 16];
    const TOKEN: &str = "AbCdEfGhJkMnPqRsTuVwXy";
    // The tests' Argon2id cost (the kdf's floor): the version's own is
    // exercised once, in the_versions_cost_is_used.
    const MEM: u32 = 16 * 1024;

    fn manifest() -> Vec<u8> {
        br#"{"v":1,"dir":false,"name":"a.txt","entries":{"00112233445566778899aabbccddeeff":{"name":"a.txt","parent":"","dir":false,"key":"AAAA","size":1,"mime":"text/plain","mtime":1}}}"#.to_vec()
    }

    #[test]
    fn fragment_round_trips_and_refuses_other_lengths() {
        let f = fragment(&SECRET);
        assert_eq!(f.len(), 43);
        assert!(!f.contains('=') && !f.contains('+') && !f.contains('/'));
        assert_eq!(*parse_fragment(&f).unwrap(), SECRET);
        assert_eq!(parse_fragment(&f[..42]), Err(Error::Invalid));
        assert_eq!(parse_fragment(&(f.clone() + "A")), Err(Error::Invalid));
        assert_eq!(parse_fragment("not base64 at all!"), Err(Error::Invalid));
    }

    #[test]
    fn the_key_needs_both_secret_and_password() {
        let plain = link_key_at(&SECRET, None, MEM, 1).unwrap();
        let with = link_key_at(&SECRET, Some(("hunter2", &SALT)), MEM, 1).unwrap();
        let other_pw = link_key_at(&SECRET, Some(("hunter3", &SALT)), MEM, 1).unwrap();
        let other_salt = link_key_at(&SECRET, Some(("hunter2", &[7; 16])), MEM, 1).unwrap();
        let other_secret = link_key_at(&[8; 32], Some(("hunter2", &SALT)), MEM, 1).unwrap();
        for k in [&with, &other_pw, &other_salt, &other_secret] {
            assert_ne!(*plain, **k);
        }
        assert_ne!(*with, *other_pw);
        assert_ne!(*with, *other_salt);
        assert_ne!(*with, *other_secret);
        // The same inputs give the same key (a visitor's browser agrees
        // with the maker's).
        assert_eq!(*with, *link_key_at(&SECRET, Some(("hunter2", &SALT)), MEM, 1).unwrap());
        assert_eq!(link_key_at(&SECRET, Some(("x", &SALT[..8])), MEM, 1), Err(Error::Invalid));
    }

    #[test]
    fn the_versions_cost_is_used() {
        let a = link_key(&SECRET, Some(("pw", &SALT))).unwrap();
        assert_ne!(*a, *link_key_at(&SECRET, Some(("pw", &SALT)), MEM, 1).unwrap());
        assert_eq!(*a, *link_key_at(&SECRET, Some(("pw", &SALT)), PASSWORD_MEMORY_KIB, PASSWORD_PASSES).unwrap());
    }

    #[test]
    fn proof_and_verifier() {
        let k = link_key(&SECRET, None).unwrap();
        let p = access_proof(&k);
        assert_ne!(*p, *k);
        assert_eq!(verifier(&k), prim::sha256(p.as_ref()));
        assert_ne!(verifier(&k), verifier(&link_key(&[1; 32], None).unwrap()));
    }

    #[test]
    fn manifest_round_trips_and_is_bound_to_key_and_token() {
        let k = link_key(&SECRET, None).unwrap();
        let sealed = seal_manifest(&k, TOKEN, &manifest()).unwrap();
        assert_eq!(&sealed[..5], b"HRTL\x01");
        assert_eq!(open_manifest(&k, TOKEN, &sealed).unwrap(), manifest());
        // Another token (a swapped manifest), another key, a changed byte.
        assert_eq!(open_manifest(&k, "AbCdEfGhJkMnPqRsTuVwXz", &sealed), Err(Error::Auth));
        assert_eq!(open_manifest(&link_key(&[1; 32], None).unwrap(), TOKEN, &sealed), Err(Error::Auth));
        for i in [5, 17, sealed.len() - 1] {
            let mut bad = sealed.clone();
            bad[i] ^= 1;
            assert_eq!(open_manifest(&k, TOKEN, &bad), Err(Error::Auth), "byte {i}");
        }
        // Cut short, another magic or version.
        assert_eq!(open_manifest(&k, TOKEN, &sealed[..20]), Err(Error::Invalid));
        let mut v2 = sealed.clone();
        v2[4] = 2;
        assert_eq!(open_manifest(&k, TOKEN, &v2), Err(Error::Invalid));
        // Two seals of one manifest differ (a fresh nonce each).
        assert_ne!(sealed, seal_manifest(&k, TOKEN, &manifest()).unwrap());
    }

    #[test]
    fn a_manifest_that_is_not_version_1_json_is_refused() {
        let k = link_key(&SECRET, None).unwrap();
        for bad in [&b"not json"[..], br#"{"v":2,"entries":{}}"#, br#"{"v":1}"#, br#"{"v":1,"entries":[]}"#] {
            let sealed = seal_manifest(&k, TOKEN, bad).unwrap();
            assert_eq!(open_manifest(&k, TOKEN, &sealed), Err(Error::Invalid));
        }
    }

    #[test]
    fn keep_round_trips_and_is_bound_to_folder_generation_and_token() {
        let fk = [3u8; 32];
        let k = link_key(&SECRET, None).unwrap();
        let sealed = seal_keep(&fk, "42", 2, TOKEN, &SECRET, &k).unwrap();
        assert_eq!(sealed.len(), 5 + 12 + 64 + 16);
        let (s, k2) = open_keep(&fk, "42", 2, TOKEN, &sealed).unwrap();
        assert_eq!(*s, SECRET);
        assert_eq!(*k2, *k);
        assert_eq!(open_keep(&fk, "43", 2, TOKEN, &sealed).err(), Some(Error::Auth));
        assert_eq!(open_keep(&fk, "42", 3, TOKEN, &sealed).err(), Some(Error::Auth));
        assert_eq!(open_keep(&fk, "42", 2, "AbCdEfGhJkMnPqRsTuVwXz", &sealed).err(), Some(Error::Auth));
        assert_eq!(open_keep(&[4; 32], "42", 2, TOKEN, &sealed).err(), Some(Error::Auth));
        assert_eq!(open_keep(&fk, "42", 2, TOKEN, &sealed[1..]).err(), Some(Error::Invalid));
    }

    /// Known answers, the same as internal/elinks format_test.go makes
    /// from the format's description with Go's own primitives: two
    /// implementations that agree. Fixed secret, password, salt, token
    /// and nonces.
    #[test]
    fn known_answers() {
        let k = link_key(&SECRET, None).unwrap();
        assert_eq!(prim::hex(k.as_ref()), KNOWN_KEY);
        assert_eq!(prim::hex(&verifier(&k)), KNOWN_VERIFIER);
        let kp = link_key(&SECRET, Some(("correct horse", &SALT))).unwrap();
        assert_eq!(prim::hex(kp.as_ref()), KNOWN_KEY_PASSWORD);
        let sealed = seal_manifest_with(&k, TOKEN, &manifest(), &[9; 12]).unwrap();
        assert_eq!(prim::hex(&prim::sha256(&sealed)), KNOWN_MANIFEST_SHA256);
        let keep = seal_keep_with(&[3; 32], "42", 2, TOKEN, &SECRET, &k, &[9; 12]).unwrap();
        assert_eq!(prim::hex(&prim::sha256(&keep)), KNOWN_KEEP_SHA256);
    }

    const KNOWN_KEY: &str = "48f7e9d60fa4408a1a51ce860c70299c09baa7645969e6f198ce5d8e90b8b4e3";
    const KNOWN_VERIFIER: &str = "d65fee9d5cab94d67f140b0695fe1cd524ed80749a14b0df1fcd68ed47b3bddc";
    const KNOWN_KEY_PASSWORD: &str = "f996c26301666eb390350cfd32d8d2ceca7025b49e2a94ee87862157cdb27a47";
    const KNOWN_MANIFEST_SHA256: &str = "87ead1e6a0c8d332b384e8bb7d8da5c6a8f993c0ae64d17c89384d40ac3d0365";
    const KNOWN_KEEP_SHA256: &str = "ff28c3b90755ca96c27074a6a6556c0ca242b5a3770a0cf10c4d52353f94208d";
}
