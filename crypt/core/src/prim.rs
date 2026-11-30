//! Thin, single-purpose wrappers over the RustCrypto primitives, so every
//! module seals, opens and derives the same way and no module touches the
//! crates' generic types. Nothing here is a primitive of its own.

use aes_gcm::aead::{Aead, AeadInOut, KeyInit, Payload};
use aes_gcm::Aes256Gcm;
use hkdf::Hkdf;
use sha2::{Digest, Sha256};
use zeroize::Zeroizing;

use crate::{Error, Key, Result};

/// AES-GCM's tag length.
pub const TAG: usize = 16;
/// AES-GCM's nonce length.
pub const NONCE: usize = 12;

/// An AES-256-GCM cipher for one key.
pub fn cipher(key: &[u8; 32]) -> Aes256Gcm {
    Aes256Gcm::new(key.into())
}

/// Seals `plaintext` with `aad`; ciphertext and tag.
pub fn seal(key: &[u8; 32], nonce: &[u8; NONCE], aad: &[u8], plaintext: &[u8]) -> Vec<u8> {
    seal_with(&cipher(key), nonce, aad, plaintext)
}

/// [`seal`] with a cipher made once (the stream seals many chunks).
pub fn seal_with(c: &Aes256Gcm, nonce: &[u8; NONCE], aad: &[u8], plaintext: &[u8]) -> Vec<u8> {
    // Only fails on lengths far beyond anything this crate passes (2^36
    // bytes per message), so a failure here is a bug, not an input error.
    c.encrypt(nonce.into(), Payload { msg: plaintext, aad })
        .expect("AES-GCM message within limits")
}

/// Opens what [`seal`] made; [`Error::Auth`] on any mismatch.
pub fn open(key: &[u8; 32], nonce: &[u8; NONCE], aad: &[u8], sealed: &[u8]) -> Result<Vec<u8>> {
    open_with(&cipher(key), nonce, aad, sealed)
}

/// [`open`] with a cipher made once.
pub fn open_with(c: &Aes256Gcm, nonce: &[u8; NONCE], aad: &[u8], sealed: &[u8]) -> Result<Vec<u8>> {
    if sealed.len() < TAG {
        return Err(Error::Auth);
    }
    c.decrypt(nonce.into(), Payload { msg: sealed, aad }).map_err(|_| Error::Auth)
}

/// Opens in place: `buf` holds ciphertext and tag and ends up holding the
/// plaintext. Saves a copy per chunk in the stream's hot path.
pub fn open_in_place(c: &Aes256Gcm, nonce: &[u8; NONCE], aad: &[u8], buf: &mut Vec<u8>) -> Result<()> {
    if buf.len() < TAG {
        return Err(Error::Auth);
    }
    c.decrypt_in_place(nonce.into(), aad, buf).map_err(|_| Error::Auth)
}

/// Opens `buf` in place given its tag separately: the whole-buffer
/// decrypt writes each chunk straight into its output with no extra copy.
pub fn open_detached(c: &Aes256Gcm, nonce: &[u8; NONCE], aad: &[u8], buf: &mut [u8], tag: &[u8]) -> Result<()> {
    let tag: &[u8; TAG] = tag.try_into().map_err(|_| Error::Auth)?;
    c.decrypt_inout_detached(nonce.into(), aad, buf.into(), tag.into()).map_err(|_| Error::Auth)
}

/// Seals in place: `buf` holds plaintext and ends up holding ciphertext
/// and tag.
pub fn seal_in_place(c: &Aes256Gcm, nonce: &[u8; NONCE], aad: &[u8], buf: &mut Vec<u8>) {
    c.encrypt_in_place(nonce.into(), aad, buf).expect("AES-GCM message within limits");
}

/// HKDF-SHA-256 into `out` (at most 255 x 32 bytes, far more than used).
pub fn hkdf(salt: Option<&[u8]>, ikm: &[u8], info: &[&[u8]], out: &mut [u8]) {
    Hkdf::<Sha256>::new(salt, ikm)
        .expand_multi_info(info, out)
        .expect("HKDF output length within limits");
}

/// HKDF to a 32-byte key.
pub fn hkdf_key(salt: Option<&[u8]>, ikm: &[u8], info: &[&[u8]]) -> Key {
    let mut k = Zeroizing::new([0u8; 32]);
    hkdf(salt, ikm, info, k.as_mut());
    k
}

/// SHA-256.
pub fn sha256(data: &[u8]) -> [u8; 32] {
    Sha256::digest(data).into()
}

/// Fills `buf` from the system's random source (the browser's
/// crypto.getRandomValues in WebAssembly).
pub fn fill_random(buf: &mut [u8]) -> Result<()> {
    getrandom::fill(buf).map_err(|_| Error::Random)
}

/// N random bytes.
pub fn random<const N: usize>() -> Result<[u8; N]> {
    let mut b = [0u8; N];
    fill_random(&mut b)?;
    Ok(b)
}

/// A fresh random 32-byte key (a file key, a folder key).
pub fn random_key() -> Result<Key> {
    let mut k = Zeroizing::new([0u8; 32]);
    fill_random(k.as_mut())?;
    Ok(k)
}

/// Copies a slice of known length into an array; [`Error::Invalid`] when
/// the length is wrong.
pub fn array<const N: usize>(b: &[u8]) -> Result<[u8; N]> {
    b.try_into().map_err(|_| Error::Invalid)
}

/// Lower-case hex.
pub fn hex(b: &[u8]) -> String {
    const D: &[u8; 16] = b"0123456789abcdef";
    let mut s = String::with_capacity(b.len() * 2);
    for &x in b {
        s.push(D[(x >> 4) as usize] as char);
        s.push(D[(x & 15) as usize] as char);
    }
    s
}

/// Parses lower-case hex only (one spelling per value, so a fingerprint
/// compares as text too).
pub fn unhex(s: &str) -> Result<Vec<u8>> {
    if !s.len().is_multiple_of(2) {
        return Err(Error::Invalid);
    }
    let v = |c: u8| match c {
        b'0'..=b'9' => Ok(c - b'0'),
        b'a'..=b'f' => Ok(c - b'a' + 10),
        _ => Err(Error::Invalid),
    };
    s.as_bytes().chunks(2).map(|p| Ok(v(p[0])? << 4 | v(p[1])?)).collect()
}
