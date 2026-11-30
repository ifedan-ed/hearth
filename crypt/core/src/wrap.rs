//! Wrapping a 32-byte key (a folder key) for one person with X-Wing, the
//! hybrid of ML-KEM-768 and X25519: safe while either holds. The shape is
//! HPKE's base mode (a KEM shared secret through a KDF into an AEAD key and
//! nonce), as age's post-quantum recipients use.
//!
//! Wrapped key (docs/encryption.md, "Wrapping a key for a person"), 1205
//! bytes: `HRTW`, 1, the recipient's fingerprint (32), the X-Wing
//! ciphertext (1120), the key sealed with AES-256-GCM (48). The AEAD key
//! and nonce come from HKDF over the shared secret with "hearth key wrap
//! v1" and the caller's context, and the context is also the additional
//! data, so a wrap only opens for the purpose it was made for.

use x_wing::TryDecapsulate;
use zeroize::Zeroizing;

use crate::identity::{Identity, PublicIdentity};
use crate::prim::{self, NONCE};
use crate::{Error, Key, Result};

const MAGIC: &[u8; 4] = b"HRTW";
const VERSION: u8 = 1;
const INFO: &[u8] = b"hearth key wrap v1";
/// X-Wing's ciphertext length.
const KEM_CT: usize = x_wing::CIPHERTEXT_SIZE;
/// A wrapped key's length.
pub const WRAPPED_LEN: usize = 5 + 32 + KEM_CT + 32 + 16;

/// Wraps `key` for the owner of `recipient` (a public bundle), bound to
/// `context` (for folder keys: `folder:<id>:gen:<n>`).
pub fn wrap(recipient: &[u8], key: &[u8; 32], context: &[u8]) -> Result<Vec<u8>> {
    let mut randomness = Zeroizing::new([0u8; 64]);
    prim::fill_random(randomness.as_mut())?;
    wrap_with_randomness(recipient, key, context, &randomness)
}

/// [`wrap`] with the encapsulation's 64 random bytes given: for the test
/// vectors only. Reusing randomness would be fatal, so nothing else calls it.
pub(crate) fn wrap_with_randomness(recipient: &[u8], key: &[u8; 32], context: &[u8], randomness: &[u8; 64]) -> Result<Vec<u8>> {
    let pk = PublicIdentity::parse(recipient)?;
    let (ct, ss) = pk.xwing().encapsulate_deterministic(&(*randomness).into());
    let (aead_key, nonce) = derive(ss.as_slice(), context);
    let mut out = Vec::with_capacity(WRAPPED_LEN);
    out.extend_from_slice(MAGIC);
    out.push(VERSION);
    out.extend_from_slice(&pk.fingerprint());
    out.extend_from_slice(ct.as_slice());
    out.extend_from_slice(&prim::seal(&aead_key, &nonce, context, key));
    Ok(out)
}

/// Opens a wrap made for `me`. [`Error::Invalid`] when it is malformed or
/// made for someone else (the fingerprint differs), [`Error::Auth`] when it
/// does not open (changed, or another context).
pub fn unwrap(me: &Identity, wrapped: &[u8], context: &[u8]) -> Result<Key> {
    let p = parse(wrapped)?;
    if p.fingerprint != me.fingerprint() {
        return Err(Error::Invalid);
    }
    let ct = x_wing::Ciphertext::try_from(p.kem_ct).map_err(|_| Error::Invalid)?;
    let ss = me.decapsulation_key().try_decapsulate(&ct).map_err(|_| Error::Auth)?;
    let (aead_key, nonce) = derive(ss.as_slice(), context);
    let mut k = prim::open(&aead_key, &nonce, context, p.sealed)?;
    let key = Zeroizing::new(prim::array(&k)?);
    zeroize::Zeroize::zeroize(&mut k);
    Ok(key)
}

/// A wrapped key's parts.
pub struct Parsed<'a> {
    /// Whose public key it was made for.
    pub fingerprint: [u8; 32],
    kem_ct: &'a [u8],
    sealed: &'a [u8],
}

/// Splits a wrapped key into its parts, checking only the layout.
pub fn parse(wrapped: &[u8]) -> Result<Parsed<'_>> {
    if wrapped.len() != WRAPPED_LEN || &wrapped[..4] != MAGIC || wrapped[4] != VERSION {
        return Err(Error::Invalid);
    }
    Ok(Parsed {
        fingerprint: prim::array(&wrapped[5..37])?,
        kem_ct: &wrapped[37..37 + KEM_CT],
        sealed: &wrapped[37 + KEM_CT..],
    })
}

/// The AEAD key and nonce from the shared secret and context.
fn derive(ss: &[u8], context: &[u8]) -> (Key, [u8; NONCE]) {
    let mut okm = Zeroizing::new([0u8; 32 + NONCE]);
    prim::hkdf(None, ss, &[INFO, context], okm.as_mut());
    let key = Zeroizing::new(prim::array(&okm[..32]).expect("32"));
    (key, prim::array(&okm[32..]).expect("12"))
}
