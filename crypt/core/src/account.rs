//! A person's private keys kept on the server without the server being
//! able to read them (docs/encryption.md, "People's keys").
//!
//! As Bitwarden's user key: a random 32-byte account key seals the private
//! bundle once, and the account key is wrapped twice, by the passphrase
//! (Argon2id) and by a recovery key shown once. Changing the passphrase
//! rewraps 32 bytes and never touches the private keys; the recovery key
//! keeps working across passphrase changes.
//!
//! Every seal's additional data names its purpose and the person's
//! fingerprint, so a wrap or sealed bundle copied to another account does
//! not open there, and every unlock checks that the private keys it opened
//! really belong to the public bundle it was asked about.

use argon2::{Algorithm, Argon2, Params, Version};
use zeroize::{Zeroize, Zeroizing};

use crate::identity::Identity;
use crate::prim::{self, NONCE};
use crate::{Error, Key, Result};

const SEALED_MAGIC: &[u8; 4] = b"HRTA";
const WRAP_MAGIC: &[u8; 4] = b"HRTK";
const VERSION: u8 = 1;
const KIND_PASSPHRASE: u8 = 1;
const KIND_RECOVERY: u8 = 2;
const AAD_PRIVATE: &[u8] = b"hearth private bundle v1";
const AAD_PASSPHRASE: &[u8] = b"hearth passphrase wrap v1";
const INFO_RECOVERY: &[u8] = b"hearth recovery wrap v1";

/// Argon2id's cost: memory in KiB, passes, lanes.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Cost {
    pub memory_kib: u32,
    pub passes: u32,
    pub lanes: u32,
}

/// The cost new passphrase wraps use: 64 MiB, 3 passes, 1 lane (as
/// Bitwarden's default memory and passes; one lane because the browser runs
/// it on one thread anyway).
pub const DEFAULT_COST: Cost = Cost { memory_kib: 65536, passes: 3, lanes: 1 };

impl Cost {
    /// Refuses costs too weak to protect a passphrase or so high that a
    /// stored wrap could make a device run out of memory or time.
    fn check(self) -> Result<Self> {
        let ok = (19 * 1024..=1024 * 1024).contains(&self.memory_kib)
            && (1..=16).contains(&self.passes)
            && (1..=8).contains(&self.lanes);
        if ok { Ok(self) } else { Err(Error::Invalid) }
    }
}

/// What [`create`] gives: the public bundle and the three sealed parts the
/// server keeps, and the recovery key text to show the person once.
pub struct Created {
    pub public: Vec<u8>,
    pub fingerprint: [u8; 32],
    pub sealed_private: Vec<u8>,
    pub pass_wrap: Vec<u8>,
    pub recovery_wrap: Vec<u8>,
    pub recovery_key: Zeroizing<String>,
}

/// Makes a new identity and seals it under `passphrase` and a new recovery
/// key.
pub fn create(passphrase: &str) -> Result<Created> {
    let id = Identity::generate()?;
    let account_key = prim::random_key()?;
    let recovery = prim::random_key()?;
    create_with(
        &id,
        &account_key,
        &recovery,
        passphrase,
        DEFAULT_COST,
        &prim::random()?,
        &prim::random()?,
        &prim::random()?,
        &prim::random()?,
    )
}

/// [`create`] with every random input given: for the test vectors.
#[allow(clippy::too_many_arguments)]
pub(crate) fn create_with(
    id: &Identity,
    account_key: &[u8; 32],
    recovery: &[u8; 32],
    passphrase: &str,
    cost: Cost,
    seal_nonce: &[u8; NONCE],
    salt: &[u8; 16],
    pass_nonce: &[u8; NONCE],
    recovery_nonce: &[u8; NONCE],
) -> Result<Created> {
    let public = id.public_bundle();
    let fp = prim::sha256(&public);
    let mut sealed_private = header(SEALED_MAGIC, None);
    sealed_private.extend_from_slice(seal_nonce);
    sealed_private.extend_from_slice(&prim::seal(account_key, seal_nonce, &aad(AAD_PRIVATE, &fp), &id.private_bundle()));
    Ok(Created {
        fingerprint: fp,
        sealed_private,
        pass_wrap: pass_wrap_with(account_key, &fp, passphrase, cost, salt, pass_nonce)?,
        recovery_wrap: recovery_wrap_with(account_key, &fp, recovery, recovery_nonce),
        recovery_key: recovery_text(recovery),
        public,
    })
}

/// Opens the private keys with the passphrase. `public` is the person's
/// public bundle (from the server): the keys opened must match it.
pub fn unlock(public: &[u8], sealed_private: &[u8], pass_wrap: &[u8], passphrase: &str) -> Result<Identity> {
    let fp = prim::sha256(public);
    let ak = open_pass_wrap(pass_wrap, &fp, passphrase)?;
    open_private(&ak, public, sealed_private)
}

/// Opens the private keys with the recovery key text (spaces, dashes and
/// case do not matter).
pub fn unlock_recovery(public: &[u8], sealed_private: &[u8], recovery_wrap: &[u8], recovery_key: &str) -> Result<Identity> {
    let fp = prim::sha256(public);
    let ak = open_recovery_wrap(recovery_wrap, &fp, recovery_key)?;
    open_private(&ak, public, sealed_private)
}

/// A new passphrase wrap, proving first that `old_wrap` and `old` open the
/// account (so a mistyped old passphrase changes nothing).
pub fn change_passphrase(public: &[u8], sealed_private: &[u8], old_wrap: &[u8], old: &str, new: &str) -> Result<Vec<u8>> {
    let fp = prim::sha256(public);
    let ak = open_pass_wrap(old_wrap, &fp, old)?;
    open_private(&ak, public, sealed_private)?;
    pass_wrap_with(&ak, &fp, new, DEFAULT_COST, &prim::random()?, &prim::random()?)
}

/// A new passphrase wrap from the recovery key, for a forgotten passphrase.
pub fn reset_passphrase(public: &[u8], sealed_private: &[u8], recovery_wrap: &[u8], recovery_key: &str, new: &str) -> Result<Vec<u8>> {
    let fp = prim::sha256(public);
    let ak = open_recovery_wrap(recovery_wrap, &fp, recovery_key)?;
    open_private(&ak, public, sealed_private)?;
    pass_wrap_with(&ak, &fp, new, DEFAULT_COST, &prim::random()?, &prim::random()?)
}

/// A new recovery key (the old one stops working once the server keeps
/// the new wrap), proven by the passphrase. Gives the wrap and the text.
pub fn new_recovery(public: &[u8], sealed_private: &[u8], pass_wrap: &[u8], passphrase: &str) -> Result<(Vec<u8>, Zeroizing<String>)> {
    let fp = prim::sha256(public);
    let ak = open_pass_wrap(pass_wrap, &fp, passphrase)?;
    open_private(&ak, public, sealed_private)?;
    let recovery = prim::random_key()?;
    Ok((recovery_wrap_with(&ak, &fp, &recovery, &prim::random()?), recovery_text(&recovery)))
}

fn header(magic: &[u8; 4], kind: Option<u8>) -> Vec<u8> {
    let mut h = magic.to_vec();
    h.push(VERSION);
    h.extend(kind);
    h
}

fn aad(label: &[u8], fp: &[u8; 32]) -> Vec<u8> {
    [label, fp].concat()
}

fn open_private(account_key: &[u8; 32], public: &[u8], sealed: &[u8]) -> Result<Identity> {
    if sealed.len() < 5 + NONCE + 16 || &sealed[..4] != SEALED_MAGIC || sealed[4] != VERSION {
        return Err(Error::Invalid);
    }
    let fp = prim::sha256(public);
    let nonce: [u8; NONCE] = prim::array(&sealed[5..5 + NONCE])?;
    let bundle = Zeroizing::new(prim::open(account_key, &nonce, &aad(AAD_PRIVATE, &fp), &sealed[5 + NONCE..])?);
    let id = Identity::from_private_bundle(&bundle)?;
    // The opened keys must be the ones the public bundle names.
    if id.public_bundle() != public {
        return Err(Error::Auth);
    }
    Ok(id)
}

/// The Argon2id key from a passphrase.
fn passphrase_key(passphrase: &str, salt: &[u8], cost: Cost) -> Result<Key> {
    let params = Params::new(cost.memory_kib, cost.passes, cost.lanes, Some(32)).map_err(|_| Error::Invalid)?;
    let mut k = Zeroizing::new([0u8; 32]);
    Argon2::new(Algorithm::Argon2id, Version::V0x13, params)
        .hash_password_into(passphrase.as_bytes(), salt, k.as_mut())
        .map_err(|_| Error::Invalid)?;
    Ok(k)
}

fn pass_wrap_with(ak: &[u8; 32], fp: &[u8; 32], passphrase: &str, cost: Cost, salt: &[u8; 16], nonce: &[u8; NONCE]) -> Result<Vec<u8>> {
    let cost = cost.check()?;
    let kek = passphrase_key(passphrase, salt, cost)?;
    let mut w = header(WRAP_MAGIC, Some(KIND_PASSPHRASE));
    for v in [cost.memory_kib, cost.passes, cost.lanes] {
        w.extend_from_slice(&v.to_be_bytes());
    }
    w.extend_from_slice(salt);
    w.extend_from_slice(nonce);
    w.extend_from_slice(&prim::seal(&kek, nonce, &aad(AAD_PASSPHRASE, fp), ak));
    Ok(w)
}

/// A passphrase wrap: 6 header bytes, cost (12), salt (16), nonce (12),
/// the sealed account key (48).
const PASS_WRAP_LEN: usize = 6 + 12 + 16 + NONCE + 48;

fn open_pass_wrap(w: &[u8], fp: &[u8; 32], passphrase: &str) -> Result<Key> {
    if w.len() != PASS_WRAP_LEN || w[..6] != header(WRAP_MAGIC, Some(KIND_PASSPHRASE))[..] {
        return Err(Error::Invalid);
    }
    let u = |i: usize| u32::from_be_bytes(prim::array(&w[i..i + 4]).expect("4"));
    let cost = Cost { memory_kib: u(6), passes: u(10), lanes: u(14) }.check()?;
    let kek = passphrase_key(passphrase, &w[18..34], cost)?;
    let nonce: [u8; NONCE] = prim::array(&w[34..46])?;
    let mut ak = prim::open(&kek, &nonce, &aad(AAD_PASSPHRASE, fp), &w[46..])?;
    let key = Zeroizing::new(prim::array(&ak)?);
    ak.zeroize();
    Ok(key)
}

fn recovery_wrap_with(ak: &[u8; 32], fp: &[u8; 32], recovery: &[u8; 32], nonce: &[u8; NONCE]) -> Vec<u8> {
    let kek = prim::hkdf_key(None, recovery, &[INFO_RECOVERY]);
    let mut w = header(WRAP_MAGIC, Some(KIND_RECOVERY));
    w.extend_from_slice(nonce);
    w.extend_from_slice(&prim::seal(&kek, nonce, &aad(INFO_RECOVERY, fp), ak));
    w
}

fn open_recovery_wrap(w: &[u8], fp: &[u8; 32], text: &str) -> Result<Key> {
    if w.len() != 6 + NONCE + 48 || w[..6] != header(WRAP_MAGIC, Some(KIND_RECOVERY))[..] {
        return Err(Error::Invalid);
    }
    let recovery = parse_recovery(text)?;
    let kek = prim::hkdf_key(None, recovery.as_ref(), &[INFO_RECOVERY]);
    let nonce: [u8; NONCE] = prim::array(&w[6..18])?;
    let mut ak = prim::open(&kek, &nonce, &aad(INFO_RECOVERY, fp), &w[18..])?;
    let key = Zeroizing::new(prim::array(&ak)?);
    ak.zeroize();
    Ok(key)
}

/// Crockford's base32 alphabet (no I, L, O, U: nothing to misread).
const CROCKFORD: &[u8; 32] = b"0123456789ABCDEFGHJKMNPQRSTVWXYZ";

/// A recovery key as text: 52 Crockford base32 characters in groups of
/// four ("ABCD-EFGH-..."). 260 bits carry the key's 256; the last four are
/// zero.
pub fn recovery_text(key: &[u8; 32]) -> Zeroizing<String> {
    let mut s = Zeroizing::new(String::with_capacity(64));
    let (mut acc, mut bits, mut n) = (0u32, 0u32, 0);
    let mut push = |v: u32, s: &mut String| {
        if n > 0 && n % 4 == 0 {
            s.push('-');
        }
        s.push(CROCKFORD[v as usize] as char);
        n += 1;
    };
    for &b in key {
        acc = (acc << 8) | b as u32;
        bits += 8;
        while bits >= 5 {
            bits -= 5;
            push((acc >> bits) & 31, &mut s);
        }
    }
    push((acc << (5 - bits)) & 31, &mut s);
    acc.zeroize();
    s
}

/// Reads recovery key text: case, spaces and dashes do not matter, and I,
/// L and O read as 1, 1 and 0 as Crockford allows. Anything else, or
/// non-zero padding bits, is [`Error::Invalid`].
pub fn parse_recovery(text: &str) -> Result<Key> {
    let mut out = Zeroizing::new([0u8; 32]);
    let (mut acc, mut bits, mut at, mut chars) = (0u32, 0u32, 0usize, 0usize);
    for c in text.chars() {
        let c = c.to_ascii_uppercase();
        let v = match c {
            ' ' | '-' => continue,
            'I' | 'L' => 1,
            'O' => 0,
            _ => CROCKFORD.iter().position(|&x| x as char == c).ok_or(Error::Invalid)? as u32,
        };
        chars += 1;
        if chars > 52 {
            return Err(Error::Invalid);
        }
        acc = (acc << 5) | v;
        bits += 5;
        if bits >= 8 {
            bits -= 8;
            if at < 32 {
                out[at] = (acc >> bits) as u8;
            }
            at += 1;
            acc &= (1 << bits) - 1;
        }
    }
    if chars != 52 || at != 32 || acc != 0 {
        return Err(Error::Invalid);
    }
    Ok(out)
}
