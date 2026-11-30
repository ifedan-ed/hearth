//! Hearth's crypto core: the one implementation of the file encryption
//! formats in docs/encryption.md, shared by the browser (crypt/wasm), the
//! phone app (crypt/ffi) and, later, the desktop helper. The server's Go
//! reads and writes the same sealed streams (internal/sealstream); the
//! test vectors in crypt/vectors keep the two in step.
//!
//! Not independently reviewed yet.
//!
//! Everything below the format is RustCrypto or dalek code (AES-256-GCM,
//! HKDF-SHA-256, SHA-256, X-Wing, Ed25519, Argon2id); this crate only
//! arranges bytes and decides what is bound to what.
//!
//! Modules:
//! - [`stream`]: the chunked sealed stream every encrypted file uses;
//! - [`identity`]: a person's key pair, bundles and fingerprint;
//! - [`account`]: the private keys sealed under a passphrase and a
//!   recovery key;
//! - [`wrap`]: wrapping a 32-byte key for a person (X-Wing);
//! - [`metadata`]: the signed, encrypted folder metadata;
//! - [`link`]: end-to-end public links (the key in the address's
//!   fragment, the sealed manifest, the members' keep);
//! - [`talk`]: Talk's chat encryption (docs/talk-format.md).

pub mod account;
pub mod identity;
pub mod kdf;
pub mod link;
pub mod metadata;
pub mod stream;
pub mod talk;
pub mod wrap;

mod prim;

#[cfg(test)]
mod talk_tests;
#[cfg(test)]
mod tests;
#[cfg(test)]
mod vectors;

pub use prim::{hex, random_key};

/// What can go wrong. Deliberately coarse: every failed authentication
/// (a wrong key, a changed byte, a wrong passphrase, a bad signature) is
/// [`Error::Auth`], so nothing tells an attacker which check failed.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Error {
    /// The input is not in the expected format (a wrong magic, version,
    /// length, an impossible size, bad JSON or base64).
    Invalid,
    /// Authentication failed: the data was changed, or the key, passphrase
    /// or signature is not the right one.
    Auth,
    /// The system's random source failed.
    Random,
}

impl core::fmt::Display for Error {
    fn fmt(&self, f: &mut core::fmt::Formatter<'_>) -> core::fmt::Result {
        f.write_str(match self {
            Error::Invalid => "hearth-crypt: invalid input",
            Error::Auth => "hearth-crypt: cannot open (wrong key or changed data)",
            Error::Random => "hearth-crypt: no random numbers",
        })
    }
}

impl std::error::Error for Error {}

/// The crate's result type.
pub type Result<T> = core::result::Result<T, Error>;

/// A 32-byte secret key that is wiped when dropped.
pub type Key = zeroize::Zeroizing<[u8; 32]>;
