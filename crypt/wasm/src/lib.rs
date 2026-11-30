//! Hearth's crypto core for the browser: the functions the web app's crypto
//! Web Worker calls (web/src/crypt). Bytes cross as Uint8Array, structured
//! results as JSON strings with base64 (standard, padded) for bytes, and
//! every failure as a thrown Error whose message is the core's error text.
//!
//! The bulk of a file is encrypted by WebCrypto in the worker (hardware
//! AES); this module gives it the header, payload key and nonces, and does
//! everything else (keys, wraps, signatures, Argon2id). `sealChunk` and
//! `openChunk` are the same AES-GCM in WebAssembly, kept for the tests that
//! prove WebCrypto's output equals the core's, and for the speed comparison
//! in docs/performance.md.
//!
//! Not independently reviewed yet.

use base64::Engine;
use base64::engine::general_purpose::STANDARD as B64;
use hearth_crypt::identity::{self, Identity};
use hearth_crypt::metadata::{self, Draft};
use hearth_crypt::stream::{self, Header, StreamKey};
use hearth_crypt::{Error, account, link, talk, wrap};
use serde_json::json;
use wasm_bindgen::prelude::*;
use zeroize::Zeroizing;

type R<T> = Result<T, JsError>;

fn err(e: Error) -> JsError {
    JsError::new(&e.to_string())
}

fn key32(b: &[u8]) -> R<Zeroizing<[u8; 32]>> {
    Ok(Zeroizing::new(b.try_into().map_err(|_| err(Error::Invalid))?))
}

/// A JavaScript number as a u64: whole, not negative, at most 2^53.
fn whole(n: f64) -> R<u64> {
    if n.fract() != 0.0 || !(0.0..=9_007_199_254_740_992.0).contains(&n) {
        return Err(err(Error::Invalid));
    }
    Ok(n as u64)
}

// ------------------------------------------------------------------ stream --

/// A new 24-byte stream header (no key block) with the given salt.
#[wasm_bindgen(js_name = streamHeader)]
pub fn stream_header(exp: u8, salt: &[u8]) -> R<Vec<u8>> {
    let salt: [u8; 16] = salt.try_into().map_err(|_| err(Error::Invalid))?;
    Ok(Header::new(exp, &salt).map_err(err)?.as_bytes().to_vec())
}

/// Parses a header at the start of `bytes`: `{"exp":20,"headerLen":24}`,
/// with `"keyId"` (hex) when it has a key block.
#[wasm_bindgen(js_name = parseHeader)]
pub fn parse_header(bytes: &[u8]) -> R<String> {
    let h = Header::parse(bytes).map_err(err)?;
    let mut v = json!({"exp": h.exp(), "headerLen": h.len()});
    if let Some(id) = h.key_id() {
        v["keyId"] = hearth_crypt::hex(&id).into();
    }
    Ok(v.to_string())
}

/// The payload key for a header (bytes, at least its header) and file key.
#[wasm_bindgen(js_name = payloadKey)]
pub fn payload_key(file_key: &[u8], header: &[u8]) -> R<Vec<u8>> {
    let h = Header::parse(header).map_err(err)?;
    Ok(stream::payload_key(&*key32(file_key)?, &h).to_vec())
}

/// Chunk `index`'s 12-byte nonce.
#[wasm_bindgen(js_name = chunkNonce)]
pub fn chunk_nonce(index: f64, last: bool) -> R<Vec<u8>> {
    Ok(stream::chunk_nonce(whole(index)?, last).to_vec())
}

/// The sealed size of `n` plaintext bytes.
#[wasm_bindgen(js_name = sealedSize)]
pub fn sealed_size(n: f64, exp: u8, header_len: usize) -> R<f64> {
    Ok(stream::sealed_size(whole(n)?, exp, header_len).map_err(err)? as f64)
}

/// The plaintext size of a sealed stream; throws for sizes no plaintext gives.
#[wasm_bindgen(js_name = plainSize)]
pub fn plain_size(sealed: f64, exp: u8, header_len: usize) -> R<f64> {
    Ok(stream::plain_size(whole(sealed)?, exp, header_len).map_err(err)? as f64)
}

/// Seals one chunk in WebAssembly (`file_key` is the file key; the header
/// is the stream's).
#[wasm_bindgen(js_name = sealChunk)]
pub fn seal_chunk(file_key: &[u8], header: &[u8], index: f64, last: bool, plaintext: &[u8]) -> R<Vec<u8>> {
    let k = StreamKey::new(&*key32(file_key)?, Header::parse(header).map_err(err)?);
    Ok(k.seal_chunk(whole(index)?, last, plaintext))
}

/// Opens one chunk in WebAssembly.
#[wasm_bindgen(js_name = openChunk)]
pub fn open_chunk(file_key: &[u8], header: &[u8], index: f64, last: bool, sealed: &[u8]) -> R<Vec<u8>> {
    let k = StreamKey::new(&*key32(file_key)?, Header::parse(header).map_err(err)?);
    k.open_chunk(whole(index)?, last, sealed).map_err(err)
}

/// A WebAssembly stream key made once: for sealing or opening many chunks
/// without deriving the payload key each time (the speed comparison).
#[wasm_bindgen]
pub struct WasmStream(StreamKey);

#[wasm_bindgen]
impl WasmStream {
    #[wasm_bindgen(constructor)]
    pub fn new(file_key: &[u8], header: &[u8]) -> R<WasmStream> {
        Ok(WasmStream(StreamKey::new(&*key32(file_key)?, Header::parse(header).map_err(err)?)))
    }

    #[wasm_bindgen(js_name = sealChunk)]
    pub fn seal_chunk(&self, index: f64, last: bool, plaintext: &[u8]) -> R<Vec<u8>> {
        Ok(self.0.seal_chunk(whole(index)?, last, plaintext))
    }

    #[wasm_bindgen(js_name = openChunk)]
    pub fn open_chunk(&self, index: f64, last: bool, sealed: &[u8]) -> R<Vec<u8>> {
        self.0.open_chunk(whole(index)?, last, sealed).map_err(err)
    }
}

/// 32 random bytes (a file key, a folder key).
#[wasm_bindgen(js_name = randomKey)]
pub fn random_key() -> R<Vec<u8>> {
    Ok(hearth_crypt::random_key().map_err(err)?.to_vec())
}

// --------------------------------------------------------------- passwords --

/// Argon2id with the account's own parameters (Passwords' master key:
/// hearth_crypt::kdf), a 32-byte key.
#[wasm_bindgen]
pub fn argon2id(password: &[u8], salt: &[u8], memory_kib: u32, passes: u32, lanes: u32) -> R<Vec<u8>> {
    Ok(hearth_crypt::kdf::argon2id(password, salt, memory_kib, passes, lanes).map_err(err)?.to_vec())
}

// ---------------------------------------------------------------- accounts --

/// Makes a person's keys sealed under `passphrase`:
/// `{"public","fingerprint","sealedPrivate","passWrap","recoveryWrap","recoveryKey"}`
/// (bytes base64, fingerprint hex, recoveryKey the text to show once).
#[wasm_bindgen(js_name = accountCreate)]
pub fn account_create(passphrase: &str) -> R<String> {
    let c = account::create(passphrase).map_err(err)?;
    Ok(json!({
        "public": B64.encode(&c.public),
        "fingerprint": hearth_crypt::hex(&c.fingerprint),
        "sealedPrivate": B64.encode(&c.sealed_private),
        "passWrap": B64.encode(&c.pass_wrap),
        "recoveryWrap": B64.encode(&c.recovery_wrap),
        "recoveryKey": c.recovery_key.as_str(),
    })
    .to_string())
}

/// Opens the private bundle with the passphrase.
#[wasm_bindgen(js_name = accountUnlock)]
pub fn account_unlock(public: &[u8], sealed_private: &[u8], pass_wrap: &[u8], passphrase: &str) -> R<Vec<u8>> {
    let id = account::unlock(public, sealed_private, pass_wrap, passphrase).map_err(err)?;
    Ok(id.private_bundle().to_vec())
}

/// Opens the private bundle with the recovery key text.
#[wasm_bindgen(js_name = accountUnlockRecovery)]
pub fn account_unlock_recovery(public: &[u8], sealed_private: &[u8], recovery_wrap: &[u8], recovery_key: &str) -> R<Vec<u8>> {
    let id = account::unlock_recovery(public, sealed_private, recovery_wrap, recovery_key).map_err(err)?;
    Ok(id.private_bundle().to_vec())
}

/// A new passphrase wrap, proven by the old passphrase.
#[wasm_bindgen(js_name = accountChangePassphrase)]
pub fn account_change_passphrase(public: &[u8], sealed_private: &[u8], pass_wrap: &[u8], old: &str, new: &str) -> R<Vec<u8>> {
    account::change_passphrase(public, sealed_private, pass_wrap, old, new).map_err(err)
}

/// A new passphrase wrap from the recovery key (a forgotten passphrase).
#[wasm_bindgen(js_name = accountResetPassphrase)]
pub fn account_reset_passphrase(public: &[u8], sealed_private: &[u8], recovery_wrap: &[u8], recovery_key: &str, new: &str) -> R<Vec<u8>> {
    account::reset_passphrase(public, sealed_private, recovery_wrap, recovery_key, new).map_err(err)
}

/// A new recovery key, proven by the passphrase: `{"recoveryWrap","recoveryKey"}`.
#[wasm_bindgen(js_name = accountNewRecovery)]
pub fn account_new_recovery(public: &[u8], sealed_private: &[u8], pass_wrap: &[u8], passphrase: &str) -> R<String> {
    let (w, text) = account::new_recovery(public, sealed_private, pass_wrap, passphrase).map_err(err)?;
    Ok(json!({"recoveryWrap": B64.encode(&w), "recoveryKey": text.as_str()}).to_string())
}

/// The fingerprint of a public bundle: 64 hex digits.
#[wasm_bindgen]
pub fn fingerprint(public: &[u8]) -> R<String> {
    identity::PublicIdentity::parse(public).map_err(err)?;
    Ok(identity::fingerprint_hex(public))
}

// ------------------------------------------------------------------- wraps --

/// Wraps a 32-byte key for the owner of a public bundle, bound to `context`.
#[wasm_bindgen(js_name = wrapKey)]
pub fn wrap_key(recipient_public: &[u8], key: &[u8], context: &str) -> R<Vec<u8>> {
    wrap::wrap(recipient_public, &*key32(key)?, context.as_bytes()).map_err(err)
}

/// Opens a wrap with one's private bundle.
#[wasm_bindgen(js_name = unwrapKey)]
pub fn unwrap_key(private_bundle: &[u8], wrapped: &[u8], context: &str) -> R<Vec<u8>> {
    let me = Identity::from_private_bundle(private_bundle).map_err(err)?;
    Ok(wrap::unwrap(&me, wrapped, context.as_bytes()).map_err(err)?.to_vec())
}

/// The wrap context of a folder key: `folder:<id>:gen:<n>`.
#[wasm_bindgen(js_name = folderContext)]
pub fn folder_context(folder: &str, generation: f64) -> R<String> {
    Ok(String::from_utf8(metadata::wrap_context(folder, whole(generation)?)).expect("utf-8"))
}

// ---------------------------------------------------------------- metadata --

/// Seals folder metadata. `draft` is JSON `{"folder","counter","gen","members"}`,
/// `entries` the entries JSON; signs with the private bundle. Gives the
/// envelope text.
#[wasm_bindgen(js_name = metadataSeal)]
pub fn metadata_seal(draft: &str, entries: &str, folder_key: &[u8], private_bundle: &[u8]) -> R<String> {
    let d: Draft = serde_json::from_str(draft).map_err(|_| err(Error::Invalid))?;
    let me = Identity::from_private_bundle(private_bundle).map_err(err)?;
    metadata::seal(&d, entries, &*key32(folder_key)?, &me).map_err(err)
}

/// The signer named in an envelope (hex fingerprint), before verifying, so
/// the caller knows whose public bundle to fetch.
#[wasm_bindgen(js_name = metadataSigner)]
pub fn metadata_signer(envelope: &str) -> R<String> {
    Ok(hearth_crypt::hex(&metadata::parse(envelope).map_err(err)?.signer))
}

/// Verifies an envelope (see the core's metadata::open for every check)
/// and gives its body as JSON.
#[wasm_bindgen(js_name = metadataOpen)]
pub fn metadata_open(envelope: &str, signer_public: &[u8], folder: &str, min_counter: f64) -> R<String> {
    let body = metadata::open(envelope, signer_public, folder, whole(min_counter)?).map_err(err)?;
    Ok(serde_json::to_string(&body).expect("serialisable"))
}

/// Opens a verified envelope's entries with the folder key. Verifies again
/// first (with `signer_public`), so entries are never read from an
/// unverified document.
#[wasm_bindgen(js_name = metadataDecrypt)]
pub fn metadata_decrypt(envelope: &str, signer_public: &[u8], folder: &str, min_counter: f64, folder_key: &[u8]) -> R<String> {
    let body = metadata::open(envelope, signer_public, folder, whole(min_counter)?).map_err(err)?;
    metadata::decrypt(&body, &*key32(folder_key)?).map_err(err)
}

// ------------------------------------------------------------------- links --

/// A new end-to-end link's secrets (hearth_crypt::link), with a password
/// or none: `{"fragment","salt","key","verifier"}` (the fragment as the
/// address carries it, the rest base64; salt only with a password).
#[wasm_bindgen(js_name = linkNew)]
pub fn link_new(password: Option<String>) -> R<String> {
    let secret = link::new_secret().map_err(err)?;
    let salt = match password { Some(_) => Some(link::new_salt().map_err(err)?), None => None };
    let key = link::link_key(&secret, password.as_deref().zip(salt.as_ref().map(|s| &s[..]))).map_err(err)?;
    Ok(json!({
        "fragment": link::fragment(&secret),
        "salt": salt.map(|s| B64.encode(s)),
        "key": B64.encode(key.as_ref()),
        "verifier": B64.encode(link::verifier(&key)),
    })
    .to_string())
}

/// A link's key from its address's fragment (and its password with the
/// salt the server gave, for a link that has one).
#[wasm_bindgen(js_name = linkKey)]
pub fn link_key(fragment: &str, password: Option<String>, salt: Option<Vec<u8>>) -> R<Vec<u8>> {
    let secret = link::parse_fragment(fragment).map_err(err)?;
    let pw = match (&password, &salt) {
        (Some(p), Some(s)) => Some((p.as_str(), s.as_slice())),
        (None, None) => None,
        _ => return Err(err(Error::Invalid)),
    };
    Ok(link::link_key(&secret, pw).map_err(err)?.to_vec())
}

/// The access proof the visitor sends once.
#[wasm_bindgen(js_name = linkProof)]
pub fn link_proof(key: &[u8]) -> R<Vec<u8>> {
    Ok(link::access_proof(&*key32(key)?).to_vec())
}

/// Seals a link's manifest (JSON) for its token.
#[wasm_bindgen(js_name = linkSealManifest)]
pub fn link_seal_manifest(key: &[u8], token: &str, manifest: &str) -> R<Vec<u8>> {
    link::seal_manifest(&*key32(key)?, token, manifest.as_bytes()).map_err(err)
}

/// Opens a link's sealed manifest: its JSON.
#[wasm_bindgen(js_name = linkOpenManifest)]
pub fn link_open_manifest(key: &[u8], token: &str, sealed: &[u8]) -> R<String> {
    let plain = link::open_manifest(&*key32(key)?, token, sealed).map_err(err)?;
    String::from_utf8(plain).map_err(|_| err(Error::Invalid))
}

/// Seals a link's secrets for the folder's members (the keep), under the
/// folder key of `generation`.
#[wasm_bindgen(js_name = linkSealKeep)]
pub fn link_seal_keep(folder_key: &[u8], folder: &str, generation: f64, token: &str, fragment: &str, key: &[u8]) -> R<Vec<u8>> {
    let secret = link::parse_fragment(fragment).map_err(err)?;
    link::seal_keep(&*key32(folder_key)?, folder, whole(generation)?, token, &secret, &*key32(key)?).map_err(err)
}

/// Opens a keep: `{"fragment","key"}` (key base64).
#[wasm_bindgen(js_name = linkOpenKeep)]
pub fn link_open_keep(folder_key: &[u8], folder: &str, generation: f64, token: &str, sealed: &[u8]) -> R<String> {
    let (secret, key) = link::open_keep(&*key32(folder_key)?, folder, whole(generation)?, token, sealed).map_err(err)?;
    Ok(json!({"fragment": link::fragment(&secret), "key": B64.encode(key.as_ref())}).to_string())
}

// -------------------------------------------------------------------- talk --

/// Talk's keys on one device (hearth_crypt::talk::Keyring): the person's
/// identities, the room keys opened and the signing keys of people met.
/// The Talk worker holds one; nothing in it ever goes back to the page.
#[wasm_bindgen]
pub struct WasmTalk(talk::Keyring);

/// A JavaScript number as a u32 (a generation).
fn gen32(n: f64) -> R<u32> {
    u32::try_from(whole(n)?).map_err(|_| err(Error::Invalid))
}

#[wasm_bindgen]
impl WasmTalk {
    /// An empty keyring for the signed-in person (their user id).
    #[wasm_bindgen(constructor)]
    pub fn new(user: f64) -> R<WasmTalk> {
        Ok(WasmTalk(talk::Keyring::new(whole(user)?)))
    }

    /// Makes the person's identity of generation `pgen`, sealed under the
    /// unlock key, and keeps it: `{"public","fingerprint","sealed"}`.
    #[wasm_bindgen(js_name = createIdentity)]
    pub fn create_identity(&mut self, unlock: &[u8], user: f64, pgen: f64) -> R<String> {
        let (user, pgen) = (whole(user)?, gen32(pgen)?);
        let id = Identity::generate().map_err(err)?;
        let sealed = talk::seal_identity(&*key32(unlock)?, &id, user, pgen).map_err(err)?;
        let public = id.public_bundle();
        let out = json!({"public": B64.encode(&public), "fingerprint": identity::fingerprint_hex(&public), "sealed": B64.encode(&sealed)});
        self.0.add_identity(pgen, id);
        Ok(out.to_string())
    }

    /// Opens one of the person's sealed identities with the unlock key.
    #[wasm_bindgen(js_name = openIdentity)]
    pub fn open_identity(&mut self, unlock: &[u8], sealed: &[u8], public: &[u8], user: f64, pgen: f64) -> R<()> {
        let pgen = gen32(pgen)?;
        let id = talk::open_identity(&*key32(unlock)?, sealed, public, whole(user)?, pgen).map_err(err)?;
        self.0.add_identity(pgen, id);
        Ok(())
    }

    /// Someone's signing key (32 bytes), to check their messages.
    #[wasm_bindgen(js_name = addSigner)]
    pub fn add_signer(&mut self, user: f64, pgen: f64, ed: &[u8]) -> R<()> {
        self.0.add_signer(whole(user)?, gen32(pgen)?, ed).map_err(err)
    }

    /// Whether someone's key is known.
    pub fn knows(&self, user: f64, pgen: f64) -> R<bool> {
        Ok(self.0.knows(whole(user)?, gen32(pgen)?))
    }

    /// Checks a generation's signature and opens one's wrap of it; gives
    /// the room key for the device to keep sealed.
    #[wasm_bindgen(js_name = openGeneration)]
    #[allow(clippy::too_many_arguments)]
    pub fn open_generation(&mut self, wrapped: &[u8], room: f64, generation: f64, creator: f64, creator_pgen: f64, commitment: &[u8], sig: &[u8]) -> R<Vec<u8>> {
        let commit: [u8; 32] = commitment.try_into().map_err(|_| err(Error::Invalid))?;
        let k = self.0
            .open_generation(wrapped, whole(room)?, gen32(generation)?, whole(creator)?, gen32(creator_pgen)?, &commit, sig)
            .map_err(err)?;
        Ok(k.to_vec())
    }

    /// Takes a room key given whole (a room's sealed copy, for someone who
    /// joined an open room), after checking its generation's signature and
    /// commitment; gives it back for the device to keep sealed.
    #[wasm_bindgen(js_name = acceptGeneration)]
    #[allow(clippy::too_many_arguments)]
    pub fn accept_generation(&mut self, key: &[u8], room: f64, generation: f64, creator: f64, creator_pgen: f64, commitment: &[u8], sig: &[u8]) -> R<Vec<u8>> {
        let commit: [u8; 32] = commitment.try_into().map_err(|_| err(Error::Invalid))?;
        let k = self.0
            .accept_generation(key, whole(room)?, gen32(generation)?, whole(creator)?, gen32(creator_pgen)?, &commit, sig)
            .map_err(err)?;
        Ok(k.to_vec())
    }

    /// A held room key, whole, for the room's sealed copy (an open room).
    #[wasm_bindgen(js_name = exportRoomKey)]
    pub fn export_room_key(&self, room: f64, generation: f64) -> R<Vec<u8>> {
        Ok(self.0.export_room_key(whole(room)?, gen32(generation)?).map_err(err)?.to_vec())
    }

    /// A room key the device kept (opened before).
    #[wasm_bindgen(js_name = addRoomKey)]
    pub fn add_room_key(&mut self, room: f64, generation: f64, key: &[u8]) -> R<()> {
        self.0.add_room_key(whole(room)?, gen32(generation)?, key32(key)?);
        Ok(())
    }

    /// Whether a room key is held.
    #[wasm_bindgen(js_name = hasRoomKey)]
    pub fn has_room_key(&self, room: f64, generation: f64) -> R<bool> {
        Ok(self.0.room_key(whole(room)?, gen32(generation)?).is_some())
    }

    /// A new generation of a room, signed by the person:
    /// `{"key","commitment","signature","pgen"}` (base64; the key for the
    /// device to keep sealed).
    #[wasm_bindgen(js_name = newGeneration)]
    pub fn new_generation(&mut self, room: f64, generation: f64) -> R<String> {
        let g = self.0.new_generation(whole(room)?, gen32(generation)?).map_err(err)?;
        let (pgen, _) = self.0.current().map_err(err)?;
        Ok(json!({"key": B64.encode(*g.key), "commitment": B64.encode(g.commitment), "signature": B64.encode(g.signature), "pgen": pgen}).to_string())
    }

    /// Wraps a held room key for someone's public bundle.
    #[wasm_bindgen(js_name = wrapFor)]
    pub fn wrap_for(&self, public: &[u8], room: f64, generation: f64) -> R<Vec<u8>> {
        self.0.wrap_for(public, whole(room)?, gen32(generation)?).map_err(err)
    }

    /// Seals and signs a message as the person.
    #[allow(clippy::too_many_arguments)]
    pub fn seal(&self, kind: u8, room: f64, generation: f64, reference: f64, client: &[u8], payload: &[u8]) -> R<Vec<u8>> {
        let client: [u8; 16] = client.try_into().map_err(|_| err(Error::Invalid))?;
        self.0.seal(kind, whole(room)?, gen32(generation)?, whole(reference)?, client, payload).map_err(err)
    }

    /// Opens many messages in one call (a page): `all` is the messages one
    /// after another, `lens` their lengths. Gives a JSON array, one entry
    /// each in order: `{"k":kind,"r":reference,"p":<the payload>}` when it
    /// opens (the payload is the sender's JSON, checked to be JSON), or
    /// `{"e":"..."}` when it does not. One crossing per page, not per
    /// message.
    #[wasm_bindgen(js_name = openMany)]
    pub fn open_many(&self, all: &[u8], lens: &[u32]) -> R<String> {
        let mut out = String::with_capacity(all.len() + lens.len() * 16);
        out.push('[');
        let mut at = 0usize;
        for (i, &n) in lens.iter().enumerate() {
            let n = n as usize;
            let m = all.get(at..at + n).ok_or_else(|| err(Error::Invalid))?;
            at += n;
            if i > 0 {
                out.push(',');
            }
            let opened = self.0.open(m).and_then(|(h, p)| {
                let raw: Box<serde_json::value::RawValue> = serde_json::from_slice(&p).map_err(|_| Error::Invalid)?;
                Ok((h, raw))
            });
            match opened {
                Ok((h, raw)) => {
                    out.push_str(&format!("{{\"k\":{},\"r\":{},\"p\":", h.kind, h.reference));
                    out.push_str(raw.get());
                    out.push('}');
                }
                Err(e) => out.push_str(&json!({"e": e.to_string()}).to_string()),
            }
        }
        out.push(']');
        Ok(out)
    }
}

/// The PRF input Talk passkeys are evaluated with (32 bytes).
#[wasm_bindgen(js_name = talkPrfInput)]
pub fn talk_prf_input() -> Vec<u8> {
    talk::prf_input().to_vec()
}

/// Wraps the unlock key under a passkey's PRF output.
#[wasm_bindgen(js_name = talkPrfWrap)]
pub fn talk_prf_wrap(prf_output: &[u8], unlock: &[u8], user: f64, cred_hash: &[u8]) -> R<Vec<u8>> {
    let cred: [u8; 32] = cred_hash.try_into().map_err(|_| err(Error::Invalid))?;
    talk::prf_wrap(prf_output, &*key32(unlock)?, whole(user)?, &cred).map_err(err)
}

/// Opens a PRF wrap: the unlock key.
#[wasm_bindgen(js_name = talkPrfUnwrap)]
pub fn talk_prf_unwrap(prf_output: &[u8], wrapped: &[u8], user: f64) -> R<Vec<u8>> {
    Ok(talk::prf_unwrap(prf_output, wrapped, whole(user)?).map_err(err)?.to_vec())
}
