//! Talk for the phone app: the keyring the browser's Talk worker holds,
//! as one UniFFI object (docs/talk-format.md). The app keeps the unlock
//! key and opened room keys in the Keychain or the Android Keystore and
//! loads them into this on start; a notification extension does the same
//! to open a pushed message.
//!
//! Not independently reviewed yet.

use std::sync::{Arc, Mutex};

use hearth_crypt::identity::{self, Identity};
use hearth_crypt::talk;

use crate::{CryptError, R, key32};

/// A message opened: its kind, what it refers to, the payload (JSON).
#[derive(uniffi::Record)]
pub struct TalkOpened {
    pub kind: u8,
    pub reference: u64,
    pub payload: Vec<u8>,
}

/// A new identity: its public bundle and fingerprint, and what the server
/// keeps sealed.
#[derive(uniffi::Record)]
pub struct TalkIdentity {
    pub public_bundle: Vec<u8>,
    pub fingerprint: String,
    pub sealed: Vec<u8>,
}

/// A new room key generation: the key (to keep sealed on the device), its
/// commitment and the signature the server checks.
#[derive(uniffi::Record)]
pub struct TalkGeneration {
    pub key: Vec<u8>,
    pub commitment: Vec<u8>,
    pub signature: Vec<u8>,
}

/// The device's Talk keys (hearth_crypt::talk::Keyring).
#[derive(uniffi::Object)]
pub struct TalkKeyring(Mutex<talk::Keyring>);

fn arr<const N: usize>(b: &[u8]) -> R<[u8; N]> {
    b.try_into().map_err(|_| CryptError::Invalid)
}

#[uniffi::export]
impl TalkKeyring {
    /// An empty keyring for the signed-in person.
    #[uniffi::constructor]
    pub fn new(user: u64) -> Arc<Self> {
        Arc::new(TalkKeyring(Mutex::new(talk::Keyring::new(user))))
    }

    /// Makes and keeps the person's identity of generation `pgen`.
    pub fn create_identity(&self, unlock: Vec<u8>, user: u64, pgen: u32) -> R<TalkIdentity> {
        let id = Identity::generate()?;
        let sealed = talk::seal_identity(&*key32(&unlock)?, &id, user, pgen)?;
        let public = id.public_bundle();
        self.0.lock().expect("keyring").add_identity(pgen, id);
        Ok(TalkIdentity { fingerprint: identity::fingerprint_hex(&public), public_bundle: public, sealed })
    }

    /// Opens one of the person's sealed identities.
    pub fn open_identity(&self, unlock: Vec<u8>, sealed: Vec<u8>, public_bundle: Vec<u8>, user: u64, pgen: u32) -> R<()> {
        let id = talk::open_identity(&*key32(&unlock)?, &sealed, &public_bundle, user, pgen)?;
        self.0.lock().expect("keyring").add_identity(pgen, id);
        Ok(())
    }

    /// Someone's signing key (32 bytes).
    pub fn add_signer(&self, user: u64, pgen: u32, ed: Vec<u8>) -> R<()> {
        Ok(self.0.lock().expect("keyring").add_signer(user, pgen, &ed)?)
    }

    /// Checks a generation and opens one's wrap of it; gives the room key.
    #[allow(clippy::too_many_arguments)]
    pub fn open_generation(&self, wrapped: Vec<u8>, room: u64, generation: u32, creator: u64, creator_pgen: u32, commitment: Vec<u8>, signature: Vec<u8>) -> R<Vec<u8>> {
        let k = self.0.lock().expect("keyring").open_generation(&wrapped, room, generation, creator, creator_pgen, &arr(&commitment)?, &signature)?;
        Ok(k.to_vec())
    }

    /// Takes a room key given whole (a room's sealed copy, on joining an
    /// open room), checked against its generation's record; gives it back.
    #[allow(clippy::too_many_arguments)]
    pub fn accept_generation(&self, key: Vec<u8>, room: u64, generation: u32, creator: u64, creator_pgen: u32, commitment: Vec<u8>, signature: Vec<u8>) -> R<Vec<u8>> {
        let k = self.0.lock().expect("keyring").accept_generation(&key, room, generation, creator, creator_pgen, &arr(&commitment)?, &signature)?;
        Ok(k.to_vec())
    }

    /// A held room key, whole, for the room's sealed copy.
    pub fn export_room_key(&self, room: u64, generation: u32) -> R<Vec<u8>> {
        Ok(self.0.lock().expect("keyring").export_room_key(room, generation)?.to_vec())
    }

    /// A room key kept on the device.
    pub fn add_room_key(&self, room: u64, generation: u32, key: Vec<u8>) -> R<()> {
        self.0.lock().expect("keyring").add_room_key(room, generation, key32(&key)?);
        Ok(())
    }

    /// A new generation of a room, signed by the person.
    pub fn new_generation(&self, room: u64, generation: u32) -> R<TalkGeneration> {
        let g = self.0.lock().expect("keyring").new_generation(room, generation)?;
        Ok(TalkGeneration { key: g.key.to_vec(), commitment: g.commitment.to_vec(), signature: g.signature.to_vec() })
    }

    /// Wraps a held room key for someone.
    pub fn wrap_for(&self, public_bundle: Vec<u8>, room: u64, generation: u32) -> R<Vec<u8>> {
        Ok(self.0.lock().expect("keyring").wrap_for(&public_bundle, room, generation)?)
    }

    /// Seals and signs a message as the person.
    pub fn seal(&self, kind: u8, room: u64, generation: u32, reference: u64, client: Vec<u8>, payload: Vec<u8>) -> R<Vec<u8>> {
        Ok(self.0.lock().expect("keyring").seal(kind, room, generation, reference, arr(&client)?, &payload)?)
    }

    /// Verifies and opens a message.
    pub fn open(&self, message: Vec<u8>) -> R<TalkOpened> {
        let (h, payload) = self.0.lock().expect("keyring").open(&message)?;
        Ok(TalkOpened { kind: h.kind, reference: h.reference, payload })
    }
}

/// The PRF input Talk passkeys are evaluated with.
#[uniffi::export]
pub fn talk_prf_input() -> Vec<u8> {
    talk::prf_input().to_vec()
}

/// Wraps the unlock key under a passkey's PRF output.
#[uniffi::export]
pub fn talk_prf_wrap(prf_output: Vec<u8>, unlock: Vec<u8>, user: u64, cred_hash: Vec<u8>) -> R<Vec<u8>> {
    Ok(talk::prf_wrap(&prf_output, &*key32(&unlock)?, user, &arr(&cred_hash)?)?)
}

/// Opens a PRF wrap: the unlock key.
#[uniffi::export]
pub fn talk_prf_unwrap(prf_output: Vec<u8>, wrapped: Vec<u8>, user: u64) -> R<Vec<u8>> {
    Ok(talk::prf_unwrap(&prf_output, &wrapped, user)?.to_vec())
}
