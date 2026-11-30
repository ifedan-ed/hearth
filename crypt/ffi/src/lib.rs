//! Hearth's crypto core for the phone app (phase 4b): the same operations
//! the browser gets from crypt/wasm, exported through UniFFI so Swift and
//! Kotlin call the one audited implementation instead of their own.
//! Prepared now, used when the app is built; scripts/test-crypt.sh proves
//! it builds and that the Kotlin and Swift bindings generate.
//!
//! Not independently reviewed yet.

use std::sync::Arc;

use hearth_crypt::identity::{self, Identity};
use hearth_crypt::metadata::{self, Draft};
use hearth_crypt::stream::{self, Header, KeySource, StreamKey};
use hearth_crypt::{account, wrap};
use zeroize::Zeroizing;

uniffi::setup_scaffolding!();

mod talk;

/// The core's errors, as the apps see them.
#[derive(Debug, thiserror::Error, uniffi::Error)]
pub enum CryptError {
    /// Not in the expected format.
    #[error("invalid input")]
    Invalid,
    /// Wrong key, passphrase or signature, or changed data.
    #[error("cannot open (wrong key or changed data)")]
    Auth,
    /// No random numbers.
    #[error("no random numbers")]
    Random,
}

impl From<hearth_crypt::Error> for CryptError {
    fn from(e: hearth_crypt::Error) -> Self {
        match e {
            hearth_crypt::Error::Invalid => CryptError::Invalid,
            hearth_crypt::Error::Auth => CryptError::Auth,
            hearth_crypt::Error::Random => CryptError::Random,
        }
    }
}

type R<T> = Result<T, CryptError>;

fn key32(b: &[u8]) -> R<Zeroizing<[u8; 32]>> {
    Ok(Zeroizing::new(b.try_into().map_err(|_| CryptError::Invalid)?))
}

/// A new stream header (no key block): 24 bytes with a random salt.
#[uniffi::export]
pub fn stream_header(exp: u8) -> R<Vec<u8>> {
    Ok(Header::random(exp)?.as_bytes().to_vec())
}

/// The sealed size of `n` plaintext bytes.
#[uniffi::export]
pub fn sealed_size(n: u64, exp: u8, header_len: u32) -> R<u64> {
    Ok(stream::sealed_size(n, exp, header_len as usize)?)
}

/// The plaintext size of a sealed stream.
#[uniffi::export]
pub fn plain_size(sealed: u64, exp: u8, header_len: u32) -> R<u64> {
    Ok(stream::plain_size(sealed, exp, header_len as usize)?)
}

/// Seals a whole buffer (small files; large ones go through [`Stream`]).
#[uniffi::export]
pub fn encrypt(file_key: Vec<u8>, exp: u8, plaintext: Vec<u8>) -> R<Vec<u8>> {
    Ok(stream::encrypt(&*key32(&file_key)?, Header::random(exp)?, &plaintext))
}

/// Opens a whole sealed buffer with its file key.
#[uniffi::export]
pub fn decrypt(file_key: Vec<u8>, sealed: Vec<u8>) -> R<Vec<u8>> {
    Ok(stream::decrypt(KeySource::File(key32(&file_key)?), &sealed)?)
}

/// One stream's key, for sealing or opening chunks by index (large files,
/// range reads).
#[derive(uniffi::Object)]
pub struct Stream(StreamKey);

#[uniffi::export]
impl Stream {
    /// The key for `header` (at least the header's bytes) and `file_key`.
    #[uniffi::constructor]
    pub fn new(file_key: Vec<u8>, header: Vec<u8>) -> R<Arc<Self>> {
        Ok(Arc::new(Stream(StreamKey::new(&*key32(&file_key)?, Header::parse(&header)?))))
    }

    pub fn seal_chunk(&self, index: u64, last: bool, plaintext: Vec<u8>) -> Vec<u8> {
        self.0.seal_chunk(index, last, &plaintext)
    }

    pub fn open_chunk(&self, index: u64, last: bool, sealed: Vec<u8>) -> R<Vec<u8>> {
        Ok(self.0.open_chunk(index, last, &sealed)?)
    }
}

/// A random 32-byte key.
#[uniffi::export]
pub fn random_key() -> R<Vec<u8>> {
    Ok(hearth_crypt::random_key()?.to_vec())
}

/// A new account: what the server keeps, and the recovery key to show once.
#[derive(uniffi::Record)]
pub struct CreatedAccount {
    pub public_bundle: Vec<u8>,
    pub fingerprint: String,
    pub sealed_private: Vec<u8>,
    pub pass_wrap: Vec<u8>,
    pub recovery_wrap: Vec<u8>,
    pub recovery_key: String,
}

/// Makes a person's keys sealed under `passphrase` and a new recovery key.
#[uniffi::export]
pub fn account_create(passphrase: String) -> R<CreatedAccount> {
    let c = account::create(&passphrase)?;
    Ok(CreatedAccount {
        fingerprint: hearth_crypt::hex(&c.fingerprint),
        public_bundle: c.public,
        sealed_private: c.sealed_private,
        pass_wrap: c.pass_wrap,
        recovery_wrap: c.recovery_wrap,
        recovery_key: c.recovery_key.to_string(),
    })
}

/// Opens the private bundle with the passphrase.
#[uniffi::export]
pub fn account_unlock(public_bundle: Vec<u8>, sealed_private: Vec<u8>, pass_wrap: Vec<u8>, passphrase: String) -> R<Vec<u8>> {
    Ok(account::unlock(&public_bundle, &sealed_private, &pass_wrap, &passphrase)?.private_bundle().to_vec())
}

/// Opens the private bundle with the recovery key.
#[uniffi::export]
pub fn account_unlock_recovery(public_bundle: Vec<u8>, sealed_private: Vec<u8>, recovery_wrap: Vec<u8>, recovery_key: String) -> R<Vec<u8>> {
    Ok(account::unlock_recovery(&public_bundle, &sealed_private, &recovery_wrap, &recovery_key)?.private_bundle().to_vec())
}

/// A new passphrase wrap, proven by the old passphrase.
#[uniffi::export]
pub fn account_change_passphrase(public_bundle: Vec<u8>, sealed_private: Vec<u8>, pass_wrap: Vec<u8>, old: String, new: String) -> R<Vec<u8>> {
    Ok(account::change_passphrase(&public_bundle, &sealed_private, &pass_wrap, &old, &new)?)
}

/// A new passphrase wrap from the recovery key.
#[uniffi::export]
pub fn account_reset_passphrase(public_bundle: Vec<u8>, sealed_private: Vec<u8>, recovery_wrap: Vec<u8>, recovery_key: String, new: String) -> R<Vec<u8>> {
    Ok(account::reset_passphrase(&public_bundle, &sealed_private, &recovery_wrap, &recovery_key, &new)?)
}

/// A public bundle's fingerprint, 64 hex digits.
#[uniffi::export]
pub fn fingerprint(public_bundle: Vec<u8>) -> R<String> {
    identity::PublicIdentity::parse(&public_bundle)?;
    Ok(identity::fingerprint_hex(&public_bundle))
}

/// Wraps a key for the owner of a public bundle, bound to `context`.
#[uniffi::export]
pub fn wrap_key(recipient_public: Vec<u8>, key: Vec<u8>, context: String) -> R<Vec<u8>> {
    Ok(wrap::wrap(&recipient_public, &*key32(&key)?, context.as_bytes())?)
}

/// Opens a wrap with one's private bundle.
#[uniffi::export]
pub fn unwrap_key(private_bundle: Vec<u8>, wrapped: Vec<u8>, context: String) -> R<Vec<u8>> {
    let me = Identity::from_private_bundle(&private_bundle)?;
    Ok(wrap::unwrap(&me, &wrapped, context.as_bytes())?.to_vec())
}

/// The wrap context of a folder key.
#[uniffi::export]
pub fn folder_context(folder: String, generation: u64) -> String {
    String::from_utf8(metadata::wrap_context(&folder, generation)).expect("utf-8")
}

/// Seals folder metadata (`draft` JSON: folder, counter, gen, members).
#[uniffi::export]
pub fn metadata_seal(draft: String, entries: String, folder_key: Vec<u8>, private_bundle: Vec<u8>) -> R<String> {
    let d: Draft = serde_json::from_str(&draft).map_err(|_| CryptError::Invalid)?;
    let me = Identity::from_private_bundle(&private_bundle)?;
    Ok(metadata::seal(&d, &entries, &*key32(&folder_key)?, &me)?)
}

/// The signer named in an envelope (hex), before verifying.
#[uniffi::export]
pub fn metadata_signer(envelope: String) -> R<String> {
    Ok(hearth_crypt::hex(&metadata::parse(&envelope)?.signer))
}

/// Verifies an envelope and gives its body as JSON.
#[uniffi::export]
pub fn metadata_open(envelope: String, signer_public: Vec<u8>, folder: String, min_counter: u64) -> R<String> {
    let body = metadata::open(&envelope, &signer_public, &folder, min_counter)?;
    Ok(serde_json::to_string(&body).expect("serialisable"))
}

/// Verifies an envelope and opens its entries with the folder key.
#[uniffi::export]
pub fn metadata_decrypt(envelope: String, signer_public: Vec<u8>, folder: String, min_counter: u64, folder_key: Vec<u8>) -> R<String> {
    let body = metadata::open(&envelope, &signer_public, &folder, min_counter)?;
    Ok(metadata::decrypt(&body, &*key32(&folder_key)?)?)
}

// ------------------------------------------------------------------- links --

/// An end-to-end link's key from its address's fragment, and its password
/// with the salt the server gave (both or neither): hearth_crypt::link.
/// The phone app opens links with it as the browser does.
#[uniffi::export]
pub fn link_key(fragment: String, password: Option<String>, salt: Option<Vec<u8>>) -> R<Vec<u8>> {
    let secret = hearth_crypt::link::parse_fragment(&fragment)?;
    let pw = match (&password, &salt) {
        (Some(p), Some(s)) => Some((p.as_str(), s.as_slice())),
        (None, None) => None,
        _ => return Err(CryptError::Invalid),
    };
    Ok(hearth_crypt::link::link_key(&secret, pw)?.to_vec())
}

/// The access proof a visitor sends once.
#[uniffi::export]
pub fn link_proof(key: Vec<u8>) -> R<Vec<u8>> {
    Ok(hearth_crypt::link::access_proof(&*key32(&key)?).to_vec())
}

/// Opens a link's sealed manifest: its JSON.
#[uniffi::export]
pub fn link_open_manifest(key: Vec<u8>, token: String, sealed: Vec<u8>) -> R<String> {
    let plain = hearth_crypt::link::open_manifest(&*key32(&key)?, &token, &sealed)?;
    String::from_utf8(plain).map_err(|_| CryptError::Invalid)
}
