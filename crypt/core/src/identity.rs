//! A person's keys for end-to-end folders: an X-Wing key pair (ML-KEM-768
//! plus X25519) that others wrap folder keys for, and an Ed25519 key pair
//! that signs folder metadata. Both are kept as 32-byte seeds, so the
//! private bundle is small and the public keys are always recomputed from
//! it rather than trusted.
//!
//! Bundles (docs/encryption.md, "People's keys"):
//! - public, 1253 bytes: `HRTP`, 1, X-Wing public key, Ed25519 public key;
//! - private, 69 bytes: `HRTS`, 1, X-Wing seed, Ed25519 seed;
//! - fingerprint: SHA-256 of the public bundle.

use ed25519_dalek::{Signature, Signer, SigningKey, VerifyingKey};
use x_wing::{Decapsulator, DecapsulationKeyRejectNonContrib, EncapsulationKey, KeyExport};
use zeroize::Zeroizing;

use crate::prim;
use crate::{Error, Result};

const PUBLIC_MAGIC: &[u8; 4] = b"HRTP";
const PRIVATE_MAGIC: &[u8; 4] = b"HRTS";
const VERSION: u8 = 1;
/// X-Wing's public key length.
pub const XWING_PUBLIC_LEN: usize = x_wing::ENCAPSULATION_KEY_SIZE;
/// The public bundle's length.
pub const PUBLIC_LEN: usize = 5 + XWING_PUBLIC_LEN + 32;
/// The private bundle's length.
pub const PRIVATE_LEN: usize = 5 + 32 + 32;

/// A person's private keys (the seeds), wiped when dropped.
pub struct Identity {
    xwing_seed: Zeroizing<[u8; 32]>,
    ed_seed: Zeroizing<[u8; 32]>,
}

impl Identity {
    /// New random keys.
    pub fn generate() -> Result<Identity> {
        Ok(Identity::from_seeds(&prim::random()?, &prim::random()?))
    }

    /// Keys from two seeds (the private bundle's contents; the test
    /// vectors use fixed ones).
    pub fn from_seeds(xwing_seed: &[u8; 32], ed_seed: &[u8; 32]) -> Identity {
        Identity { xwing_seed: Zeroizing::new(*xwing_seed), ed_seed: Zeroizing::new(*ed_seed) }
    }

    /// Reads a private bundle.
    pub fn from_private_bundle(b: &[u8]) -> Result<Identity> {
        if b.len() != PRIVATE_LEN || &b[..4] != PRIVATE_MAGIC || b[4] != VERSION {
            return Err(Error::Invalid);
        }
        Ok(Identity::from_seeds(&prim::array(&b[5..37])?, &prim::array(&b[37..69])?))
    }

    /// The private bundle (secret: seal it before it leaves the device).
    pub fn private_bundle(&self) -> Zeroizing<Vec<u8>> {
        let mut b = Zeroizing::new(Vec::with_capacity(PRIVATE_LEN));
        b.extend_from_slice(PRIVATE_MAGIC);
        b.push(VERSION);
        b.extend_from_slice(self.xwing_seed.as_ref());
        b.extend_from_slice(self.ed_seed.as_ref());
        b
    }

    /// The public bundle, computed from the seeds.
    pub fn public_bundle(&self) -> Vec<u8> {
        let mut b = Vec::with_capacity(PUBLIC_LEN);
        b.extend_from_slice(PUBLIC_MAGIC);
        b.push(VERSION);
        b.extend_from_slice(&self.decapsulation_key().encapsulation_key().to_bytes());
        b.extend_from_slice(self.signing_key().verifying_key().as_bytes());
        b
    }

    /// The fingerprint of the public bundle.
    pub fn fingerprint(&self) -> [u8; 32] {
        prim::sha256(&self.public_bundle())
    }

    /// The X-Wing decapsulation key. It refuses X25519 shares that do not
    /// contribute (RFC 7748's optional check): an honest sender never makes
    /// them, so refusing costs nothing and matches the coming standard.
    pub(crate) fn decapsulation_key(&self) -> DecapsulationKeyRejectNonContrib {
        DecapsulationKeyRejectNonContrib::from(*self.xwing_seed)
    }

    /// Signs `msg` with Ed25519.
    pub(crate) fn sign(&self, msg: &[u8]) -> [u8; 64] {
        self.signing_key().sign(msg).to_bytes()
    }

    fn signing_key(&self) -> SigningKey {
        SigningKey::from_bytes(&self.ed_seed)
    }
}

/// Someone's public keys, parsed and checked.
pub struct PublicIdentity {
    bytes: Vec<u8>,
    xwing: EncapsulationKey,
    ed: VerifyingKey,
}

impl PublicIdentity {
    /// Reads a public bundle; refuses keys that are not valid points or
    /// encodings.
    pub fn parse(b: &[u8]) -> Result<PublicIdentity> {
        if b.len() != PUBLIC_LEN || &b[..4] != PUBLIC_MAGIC || b[4] != VERSION {
            return Err(Error::Invalid);
        }
        let xwing = EncapsulationKey::try_from(&b[5..5 + XWING_PUBLIC_LEN]).map_err(|_| Error::Invalid)?;
        let ed = VerifyingKey::from_bytes(&prim::array(&b[5 + XWING_PUBLIC_LEN..])?).map_err(|_| Error::Invalid)?;
        Ok(PublicIdentity { bytes: b.to_vec(), xwing, ed })
    }

    /// The bundle's bytes.
    pub fn as_bytes(&self) -> &[u8] {
        &self.bytes
    }

    /// Its fingerprint.
    pub fn fingerprint(&self) -> [u8; 32] {
        prim::sha256(&self.bytes)
    }

    pub(crate) fn xwing(&self) -> &EncapsulationKey {
        &self.xwing
    }

    /// The Ed25519 key alone, for checking many signatures without keeping
    /// the X-Wing key (Talk's keyring).
    pub(crate) fn verifying_key(&self) -> VerifyingKey {
        self.ed
    }

    /// Checks an Ed25519 signature strictly (no malleable encodings, no
    /// small-order keys); [`Error::Auth`] when it does not hold.
    pub(crate) fn verify(&self, msg: &[u8], sig: &[u8; 64]) -> Result<()> {
        self.ed.verify_strict(msg, &Signature::from_bytes(sig)).map_err(|_| Error::Auth)
    }
}

/// The fingerprint of a public bundle as text: 64 lower-case hex digits.
pub fn fingerprint_hex(public_bundle: &[u8]) -> String {
    prim::hex(&prim::sha256(public_bundle))
}

/// The fingerprint grouped for reading aloud or comparing by eye: groups of
/// four hex digits separated by spaces.
pub fn fingerprint_display(fp: &[u8; 32]) -> String {
    let h = prim::hex(fp);
    h.as_bytes().chunks(4).map(|c| std::str::from_utf8(c).expect("hex")).collect::<Vec<_>>().join(" ")
}
