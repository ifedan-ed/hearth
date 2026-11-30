//! Folder metadata for end-to-end folders (docs/encryption.md, "Folder
//! metadata"): one signed document per folder holding, encrypted, every
//! name and file key below it, and in the clear (but signed) who the
//! members are with the folder key wrapped for each.
//!
//! The envelope is `{"v":1,"body":<base64>,"signer":<hex>,"sig":<base64>}`.
//! The signature covers the body's exact bytes, so verifying never depends
//! on how JSON is written; the body is parsed only after it verifies.
//!
//! Learned from Nextcloud's metadata v2: random names on the server, a
//! counter against replay, a key wrapped per member. Unlike it, the
//! signature is Ed25519 over bytes (no CMS), and the signer must be a
//! member allowed to write.

use base64::Engine;
use base64::engine::general_purpose::STANDARD as B64;
use serde::{Deserialize, Serialize};

use crate::identity::{Identity, PublicIdentity};
use crate::prim::{self, NONCE};
use crate::{Error, Result};

const SIG_LABEL: &[u8] = b"hearth folder metadata v1\0";
const DATA_LABEL: &[u8] = b"hearth folder data v1\0";

/// One member of a folder.
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
pub struct Member {
    /// The member's user name on the server.
    pub user: String,
    /// Their fingerprint (64 lower-case hex digits).
    pub fp: String,
    /// Whether they may change the folder (and so sign its metadata).
    pub write: bool,
    /// The folder key of this generation wrapped for them (base64).
    pub key: String,
}

/// The signed body.
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
pub struct Body {
    /// The server's id of the folder.
    pub folder: String,
    /// Grows by one with every change; the server and readers refuse less.
    pub counter: u64,
    /// The folder key's generation (a new one when a member is removed).
    #[serde(rename = "gen")]
    pub generation: u64,
    pub members: Vec<Member>,
    /// The data's nonce (base64, 12 bytes).
    pub nonce: String,
    /// The encrypted entries (base64).
    pub data: String,
}

/// What a writer supplies: the body without nonce and data.
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
pub struct Draft {
    pub folder: String,
    pub counter: u64,
    #[serde(rename = "gen")]
    pub generation: u64,
    pub members: Vec<Member>,
}

#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct Envelope {
    v: u32,
    body: String,
    signer: String,
    sig: String,
}

/// An envelope split into its parts, the signature not yet checked.
pub struct Parsed {
    body_bytes: Vec<u8>,
    /// The signer's fingerprint.
    pub signer: [u8; 32],
    sig: [u8; 64],
}

/// The context a folder key of one generation is wrapped under.
pub fn wrap_context(folder: &str, generation: u64) -> Vec<u8> {
    format!("folder:{folder}:gen:{generation}").into_bytes()
}

/// Encrypts `entries` (the entries JSON) with the folder key, signs the
/// body with `signer`'s key, and gives the envelope. The signer must be a
/// writing member of the draft (checked, so a client cannot make metadata
/// its own readers would refuse).
pub fn seal(draft: &Draft, entries: &str, folder_key: &[u8; 32], signer: &Identity) -> Result<String> {
    seal_with_nonce(draft, entries, folder_key, signer, &prim::random()?)
}

/// [`seal`] with the nonce given: for the test vectors.
pub(crate) fn seal_with_nonce(draft: &Draft, entries: &str, folder_key: &[u8; 32], signer: &Identity, nonce: &[u8; NONCE]) -> Result<String> {
    check_entries(entries.as_bytes())?;
    let fp = signer.fingerprint();
    if !writes(&draft.members, &fp) {
        return Err(Error::Invalid);
    }
    let data = prim::seal(folder_key, nonce, &data_aad(&draft.folder, draft.counter, draft.generation), entries.as_bytes());
    let body = Body {
        folder: draft.folder.clone(),
        counter: draft.counter,
        generation: draft.generation,
        members: draft.members.clone(),
        nonce: B64.encode(nonce),
        data: B64.encode(data),
    };
    let body_bytes = serde_json::to_vec(&body).map_err(|_| Error::Invalid)?;
    let sig = signer.sign(&[SIG_LABEL, &body_bytes].concat());
    let env = Envelope { v: 1, body: B64.encode(&body_bytes), signer: prim::hex(&fp), sig: B64.encode(sig) };
    serde_json::to_string(&env).map_err(|_| Error::Invalid)
}

/// Splits an envelope, checking only its shape.
pub fn parse(envelope: &str) -> Result<Parsed> {
    let env: Envelope = serde_json::from_str(envelope).map_err(|_| Error::Invalid)?;
    if env.v != 1 {
        return Err(Error::Invalid);
    }
    Ok(Parsed {
        body_bytes: B64.decode(env.body).map_err(|_| Error::Invalid)?,
        signer: prim::array(&prim::unhex(&env.signer)?)?,
        sig: prim::array(&B64.decode(env.sig).map_err(|_| Error::Invalid)?)?,
    })
}

/// Verifies an envelope and gives its body. `signer_public` is the public
/// bundle of the member named as signer (looked up by the caller); the
/// checks, in order: it hashes to the signer's fingerprint, the signature
/// holds, the signer is a writing member, the folder is `folder`, and the
/// counter is at least `min_counter` (the highest this device has seen).
pub fn open(envelope: &str, signer_public: &[u8], folder: &str, min_counter: u64) -> Result<Body> {
    let p = parse(envelope)?;
    let pk = PublicIdentity::parse(signer_public)?;
    if pk.fingerprint() != p.signer {
        return Err(Error::Auth);
    }
    pk.verify(&[SIG_LABEL, &p.body_bytes].concat(), &p.sig)?;
    let body: Body = serde_json::from_slice(&p.body_bytes).map_err(|_| Error::Invalid)?;
    if !writes(&body.members, &p.signer) || body.folder != folder || body.counter < min_counter {
        return Err(Error::Auth);
    }
    Ok(body)
}

/// Opens a verified body's entries with the folder key of its generation.
pub fn decrypt(body: &Body, folder_key: &[u8; 32]) -> Result<String> {
    let nonce: [u8; NONCE] = prim::array(&B64.decode(&body.nonce).map_err(|_| Error::Invalid)?)?;
    let data = B64.decode(&body.data).map_err(|_| Error::Invalid)?;
    let plain = prim::open(folder_key, &nonce, &data_aad(&body.folder, body.counter, body.generation), &data)?;
    check_entries(&plain)?;
    String::from_utf8(plain).map_err(|_| Error::Invalid)
}

/// Whether the member with fingerprint `fp` may write.
fn writes(members: &[Member], fp: &[u8; 32]) -> bool {
    let hex = prim::hex(fp);
    members.iter().any(|m| m.write && m.fp == hex)
}

/// The data's additional data: label, folder, a zero byte, counter and
/// generation.
fn data_aad(folder: &str, counter: u64, generation: u64) -> Vec<u8> {
    [DATA_LABEL, folder.as_bytes(), b"\0", &counter.to_be_bytes(), &generation.to_be_bytes()].concat()
}

/// The entries must be a JSON object with an "entries" object, so a
/// writer cannot store something readers will choke on.
fn check_entries(b: &[u8]) -> Result<()> {
    let v: serde_json::Value = serde_json::from_slice(b).map_err(|_| Error::Invalid)?;
    if v.get("entries").is_some_and(|e| e.is_object()) { Ok(()) } else { Err(Error::Invalid) }
}
