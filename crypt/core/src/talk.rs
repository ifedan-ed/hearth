//! Talk's encryption (docs/talk-format.md): chat whose keys nobody has to
//! manage. One key chain per person:
//!
//! ```text
//! unlock key (32 random bytes, made on the person's device)
//!   └─ opens the person's Talk identity (X-Wing + Ed25519, sealed on the server)
//!        └─ opens every room key generation wrapped for that identity
//!             └─ opens every message of that generation
//! ```
//!
//! The unlock key itself is opened by a passkey's PRF output on the device
//! ([`prf_wrap`]), or released by the server from Hearth's sealed copy
//! (internal/talk, not this crate). Room keys are wrapped per person, not
//! per device (Keybase's shape), so a new device needs only the unlock key
//! to read all history.
//!
//! Every seal binds what it is for (labels, room, generation, sender, user
//! id) as additional data or signed bytes, so nothing can be moved to
//! another room, generation, account or sender and still open.
//!
//! Not independently reviewed yet (the plan's step T14).

use std::collections::HashMap;

use ed25519_dalek::VerifyingKey;
use zeroize::{Zeroize, Zeroizing};

use crate::identity::{Identity, PublicIdentity};
use crate::prim::{self, NONCE};
use crate::{Error, Key, Result, wrap};

const VERSION: u8 = 1;

const IDENTITY_MAGIC: &[u8; 4] = b"HRTI";
const IDENTITY_LABEL: &[u8] = b"hearth talk identity v1";
/// A sealed identity: magic, version, pgen (4), nonce, the private bundle
/// sealed (69 + 16).
pub const SEALED_IDENTITY_LEN: usize = 5 + 4 + NONCE + crate::identity::PRIVATE_LEN + 16;

const UNLOCK_MAGIC: &[u8; 4] = b"HRTU";
const UNLOCK_LABEL: &[u8] = b"hearth talk unlock wrap v1";
const PRF_INFO: &[u8] = b"hearth talk prf wrap v1";
/// The one PRF input every Talk passkey is evaluated with: SHA-256 of this
/// label. One fixed input lets a passkey that signs in by itself (a
/// discoverable credential) give the secret in the same ceremony.
const PRF_INPUT_LABEL: &[u8] = b"hearth talk unlock v1";
/// Unlock wrap kinds; 2 (a recovery key) is kept for step T7.
pub const KIND_PRF: u8 = 1;
/// An unlock wrap: magic, version, kind, credential hash (32), nonce, the
/// unlock key sealed (48).
pub const UNLOCK_WRAP_LEN: usize = 6 + 32 + NONCE + 48;

const COMMIT_INFO: &[u8] = b"hearth talk room commit v1";
const GENERATION_LABEL: &[u8] = b"hearth talk generation v1\0";

const MESSAGE_MAGIC: &[u8; 4] = b"HRTM";
const MESSAGE_INFO: &[u8] = b"hearth talk message v1";
const MESSAGE_LABEL: &[u8] = b"hearth talk message v1\0";
/// A message's clear header: magic, version, kind, room (8), generation (4),
/// sender (8), sender's key generation (4), reference (8), client id (16).
pub const HEAD_LEN: usize = 6 + 8 + 4 + 8 + 4 + 8 + 16;
/// Ed25519's signature length.
pub const SIG_LEN: usize = 64;
/// Payloads are padded to a multiple of this, so the server learns a
/// message's length only to within 32 bytes.
pub const PAD: usize = 32;
/// The largest payload a message carries (64 KiB; attachments travel as
/// files, their keys inside the message).
pub const MAX_PAYLOAD: usize = 64 * 1024;

/// What a message is, in the clear so the server can order and group
/// without reading: kinds the server knows (docs/talk-format.md).
pub mod kind {
    /// A message people write.
    pub const MESSAGE: u8 = 1;
    /// A new text for the message `reference` names.
    pub const EDIT: u8 = 2;
    /// The message `reference` names is deleted.
    pub const DELETE: u8 = 3;
    /// A reaction to the message `reference` names.
    pub const REACTION: u8 = 4;
    /// A notice the clients write themselves (a key change, a call).
    pub const NOTICE: u8 = 5;
    /// The highest kind defined.
    pub const LAST: u8 = NOTICE;
}

// ------------------------------------------------------------- identity --

/// Seals a Talk identity under the unlock key, bound to the account (user
/// id) and the key generation (pgen), so a sealed identity copied to
/// another account or generation does not open.
pub fn seal_identity(unlock: &[u8; 32], id: &Identity, user: u64, pgen: u32) -> Result<Vec<u8>> {
    seal_identity_with(unlock, id, user, pgen, &prim::random()?)
}

pub(crate) fn seal_identity_with(unlock: &[u8; 32], id: &Identity, user: u64, pgen: u32, nonce: &[u8; NONCE]) -> Result<Vec<u8>> {
    let fp = id.fingerprint();
    let key = identity_key(unlock);
    let mut out = Vec::with_capacity(SEALED_IDENTITY_LEN);
    out.extend_from_slice(IDENTITY_MAGIC);
    out.push(VERSION);
    out.extend_from_slice(&pgen.to_be_bytes());
    out.extend_from_slice(nonce);
    out.extend_from_slice(&prim::seal(&key, nonce, &identity_aad(&fp, user, pgen), &id.private_bundle()));
    Ok(out)
}

/// Opens a sealed identity. `public` is the bundle the server says it
/// belongs to: the opened keys must be exactly those, or it is refused.
pub fn open_identity(unlock: &[u8; 32], sealed: &[u8], public: &[u8], user: u64, pgen: u32) -> Result<Identity> {
    if sealed.len() != SEALED_IDENTITY_LEN || &sealed[..4] != IDENTITY_MAGIC || sealed[4] != VERSION {
        return Err(Error::Invalid);
    }
    if u32::from_be_bytes(prim::array(&sealed[5..9])?) != pgen {
        return Err(Error::Auth);
    }
    let fp = prim::sha256(public);
    let nonce: [u8; NONCE] = prim::array(&sealed[9..9 + NONCE])?;
    let bundle = Zeroizing::new(prim::open(&identity_key(unlock), &nonce, &identity_aad(&fp, user, pgen), &sealed[9 + NONCE..])?);
    let id = Identity::from_private_bundle(&bundle)?;
    if id.public_bundle() != public {
        return Err(Error::Auth);
    }
    Ok(id)
}

fn identity_key(unlock: &[u8; 32]) -> Key {
    prim::hkdf_key(None, unlock, &[IDENTITY_LABEL])
}

fn identity_aad(fp: &[u8; 32], user: u64, pgen: u32) -> Vec<u8> {
    [IDENTITY_LABEL, fp, &user.to_be_bytes(), &pgen.to_be_bytes()].concat()
}

// ---------------------------------------------------------- unlock wraps --

/// The PRF input a Talk passkey is asked to evaluate (WebAuthn's
/// `prf.eval.first`).
pub fn prf_input() -> [u8; 32] {
    prim::sha256(PRF_INPUT_LABEL)
}

/// Wraps the unlock key under one passkey's PRF output. `cred_hash` is the
/// SHA-256 of the passkey's credential id, so a wrap opens only for the
/// passkey it names and the account it was made for.
pub fn prf_wrap(prf_output: &[u8], unlock: &[u8; 32], user: u64, cred_hash: &[u8; 32]) -> Result<Vec<u8>> {
    prf_wrap_with(prf_output, unlock, user, cred_hash, &prim::random()?)
}

pub(crate) fn prf_wrap_with(prf_output: &[u8], unlock: &[u8; 32], user: u64, cred_hash: &[u8; 32], nonce: &[u8; NONCE]) -> Result<Vec<u8>> {
    let kek = prf_kek(prf_output)?;
    let mut out = Vec::with_capacity(UNLOCK_WRAP_LEN);
    out.extend_from_slice(UNLOCK_MAGIC);
    out.push(VERSION);
    out.push(KIND_PRF);
    out.extend_from_slice(cred_hash);
    out.extend_from_slice(nonce);
    out.extend_from_slice(&prim::seal(&kek, nonce, &unlock_aad(KIND_PRF, user, cred_hash), unlock));
    Ok(out)
}

/// Opens a PRF wrap with the passkey's PRF output.
pub fn prf_unwrap(prf_output: &[u8], wrapped: &[u8], user: u64) -> Result<Key> {
    if wrapped.len() != UNLOCK_WRAP_LEN || &wrapped[..4] != UNLOCK_MAGIC || wrapped[4] != VERSION || wrapped[5] != KIND_PRF {
        return Err(Error::Invalid);
    }
    let cred: [u8; 32] = prim::array(&wrapped[6..38])?;
    let nonce: [u8; NONCE] = prim::array(&wrapped[38..38 + NONCE])?;
    let mut k = prim::open(&*prf_kek(prf_output)?, &nonce, &unlock_aad(KIND_PRF, user, &cred), &wrapped[38 + NONCE..])?;
    let key = Zeroizing::new(prim::array(&k)?);
    k.zeroize();
    Ok(key)
}

/// A PRF output is 32 bytes (WebAuthn's prf extension, CTAP's
/// hmac-secret); anything else is refused rather than stretched.
fn prf_kek(prf_output: &[u8]) -> Result<Key> {
    if prf_output.len() != 32 {
        return Err(Error::Invalid);
    }
    Ok(prim::hkdf_key(None, prf_output, &[PRF_INFO]))
}

fn unlock_aad(kind: u8, user: u64, cred_hash: &[u8; 32]) -> Vec<u8> {
    [UNLOCK_LABEL, &[kind], &user.to_be_bytes(), cred_hash].concat()
}

// ------------------------------------------------------------ room keys --

/// The wrap context of a room key generation: `talk:<room>:gen:<gen>`.
pub fn room_context(room: u64, generation: u32) -> Vec<u8> {
    format!("talk:{room}:gen:{generation}").into_bytes()
}

/// The commitment to a room key generation: what every wrap of it must
/// open to. It is public (the server keeps it) and reveals nothing of the
/// key; it lets a device refuse a wrap of any other key.
pub fn commitment(room_key: &[u8; 32], room: u64, generation: u32) -> [u8; 32] {
    let mut c = [0u8; 32];
    prim::hkdf(None, room_key, &[COMMIT_INFO, &room.to_be_bytes(), &generation.to_be_bytes()], &mut c);
    c
}

/// The bytes a generation's creator signs.
fn generation_signed(room: u64, generation: u32, creator: u64, creator_pgen: u32, commit: &[u8; 32]) -> Vec<u8> {
    [GENERATION_LABEL, &room.to_be_bytes(), &generation.to_be_bytes(), &creator.to_be_bytes(), &creator_pgen.to_be_bytes(), commit].concat()
}

/// A new generation: a random room key, its commitment and the creator's
/// signature over them. A generation nobody in the room signed (a server
/// making its own key) is refused by [`verify_generation`].
pub struct Generation {
    pub key: Key,
    pub commitment: [u8; 32],
    pub signature: [u8; SIG_LEN],
}

/// Makes generation `generation` of `room`, signed by `me`.
pub fn new_generation(me: &Identity, room: u64, generation: u32, creator: u64, creator_pgen: u32) -> Result<Generation> {
    let key = prim::random_key()?;
    Ok(generation_from(me, key, room, generation, creator, creator_pgen))
}

pub(crate) fn generation_from(me: &Identity, key: Key, room: u64, generation: u32, creator: u64, creator_pgen: u32) -> Generation {
    let commit = commitment(&key, room, generation);
    let signature = me.sign(&generation_signed(room, generation, creator, creator_pgen, &commit));
    Generation { key, commitment: commit, signature }
}

/// Checks a generation's signature by its creator's public bundle.
pub fn verify_generation(creator_public: &[u8], room: u64, generation: u32, creator: u64, creator_pgen: u32, commit: &[u8; 32], sig: &[u8]) -> Result<()> {
    let p = PublicIdentity::parse(creator_public)?;
    let sig: [u8; SIG_LEN] = prim::array(sig).map_err(|_| Error::Auth)?;
    p.verify(&generation_signed(room, generation, creator, creator_pgen, commit), &sig)
}

/// Wraps a room key for one member (X-Wing, docs/encryption.md "Wrapping a
/// key for a person"), bound to the room and generation.
pub fn wrap_room_key(recipient_public: &[u8], room_key: &[u8; 32], room: u64, generation: u32) -> Result<Vec<u8>> {
    wrap::wrap(recipient_public, room_key, &room_context(room, generation))
}

/// Opens one's wrap of a room key and checks it against the generation's
/// commitment.
pub fn unwrap_room_key(me: &Identity, wrapped: &[u8], room: u64, generation: u32, commit: &[u8; 32]) -> Result<Key> {
    let k = wrap::unwrap(me, wrapped, &room_context(room, generation))?;
    if &commitment(&k, room, generation) != commit {
        return Err(Error::Auth);
    }
    Ok(k)
}

// -------------------------------------------------------------- messages --

/// A message's clear header: what the server reads, and what the seal and
/// the signature bind.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Head {
    pub kind: u8,
    pub room: u64,
    pub generation: u32,
    pub sender: u64,
    /// The sender's Talk key generation (which of their keys signed).
    pub sender_pgen: u32,
    /// The message this one refers to (an edit's, a reaction's); 0 for none.
    pub reference: u64,
    /// The sender's random id for this message: a resend carries the same
    /// one, so the server never stores it twice; also the seal's salt.
    pub client: [u8; 16],
}

impl Head {
    /// The header's bytes.
    pub fn to_bytes(&self) -> [u8; HEAD_LEN] {
        let mut b = [0u8; HEAD_LEN];
        b[..4].copy_from_slice(MESSAGE_MAGIC);
        b[4] = VERSION;
        b[5] = self.kind;
        b[6..14].copy_from_slice(&self.room.to_be_bytes());
        b[14..18].copy_from_slice(&self.generation.to_be_bytes());
        b[18..26].copy_from_slice(&self.sender.to_be_bytes());
        b[26..30].copy_from_slice(&self.sender_pgen.to_be_bytes());
        b[30..38].copy_from_slice(&self.reference.to_be_bytes());
        b[38..54].copy_from_slice(&self.client);
        b
    }

    /// Reads a header; refuses another magic, version or an unknown kind.
    pub fn parse(b: &[u8]) -> Result<Head> {
        if b.len() < HEAD_LEN || &b[..4] != MESSAGE_MAGIC || b[4] != VERSION || b[5] == 0 || b[5] > kind::LAST {
            return Err(Error::Invalid);
        }
        let u64_at = |i: usize| u64::from_be_bytes(prim::array(&b[i..i + 8]).expect("8"));
        let u32_at = |i: usize| u32::from_be_bytes(prim::array(&b[i..i + 4]).expect("4"));
        Ok(Head {
            kind: b[5],
            room: u64_at(6),
            generation: u32_at(14),
            sender: u64_at(18),
            sender_pgen: u32_at(26),
            reference: u64_at(30),
            client: prim::array(&b[38..54])?,
        })
    }
}

/// The smallest sealed message: a header, one padded block and its tag,
/// the signature.
pub const MIN_MESSAGE_LEN: usize = HEAD_LEN + PAD + 16 + SIG_LEN;
/// The largest sealed message.
pub const MAX_MESSAGE_LEN: usize = HEAD_LEN + MAX_PAYLOAD + PAD + 16 + SIG_LEN;

/// Seals and signs a message as `me` with the generation's room key.
pub fn seal_message(me: &Identity, room_key: &[u8; 32], head: &Head, payload: &[u8]) -> Result<Vec<u8>> {
    if payload.len() > MAX_PAYLOAD {
        return Err(Error::Invalid);
    }
    let hb = head.to_bytes();
    let (key, nonce) = message_key(room_key, head);
    let padded = Zeroizing::new(pad(payload));
    let mut out = Vec::with_capacity(HEAD_LEN + padded.len() + 16 + SIG_LEN);
    out.extend_from_slice(&hb);
    out.extend_from_slice(&prim::seal(&key, &nonce, &hb, &padded));
    let sig = me.sign(&[MESSAGE_LABEL, &out].concat());
    out.extend_from_slice(&sig);
    Ok(out)
}

/// Splits a sealed message: its header, the sealed payload and the
/// signature, checking only the layout.
pub fn parse_message(m: &[u8]) -> Result<(Head, &[u8], &[u8])> {
    if m.len() < MIN_MESSAGE_LEN || m.len() > MAX_MESSAGE_LEN || !(m.len() - HEAD_LEN - 16 - SIG_LEN).is_multiple_of(PAD) {
        return Err(Error::Invalid);
    }
    let head = Head::parse(m)?;
    Ok((head, &m[HEAD_LEN..m.len() - SIG_LEN], &m[m.len() - SIG_LEN..]))
}

/// Checks a message's signature against its sender's verifying key.
fn verify_with(ed: &VerifyingKey, m: &[u8]) -> Result<Head> {
    let (head, _, sig) = parse_message(m)?;
    let sig = ed25519_dalek::Signature::from_bytes(&prim::array(sig)?);
    ed.verify_strict(&[MESSAGE_LABEL, &m[..m.len() - SIG_LEN]].concat(), &sig).map_err(|_| Error::Auth)?;
    Ok(head)
}

/// Checks a message's signature with the sender's public bundle (what the
/// server does on receipt too).
pub fn verify_message(sender_public: &[u8], m: &[u8]) -> Result<Head> {
    verify_with(&PublicIdentity::parse(sender_public)?.verifying_key(), m)
}

/// Opens a message whose signature has been checked: the payload.
fn open_verified(room_key: &[u8; 32], head: &Head, m: &[u8]) -> Result<Vec<u8>> {
    let (key, nonce) = message_key(room_key, head);
    let sealed = &m[HEAD_LEN..m.len() - SIG_LEN];
    let padded = Zeroizing::new(prim::open(&key, &nonce, &m[..HEAD_LEN], sealed)?);
    unpad(&padded)
}

/// Verifies and opens a message: the header and the payload.
pub fn open_message(room_key: &[u8; 32], sender_public: &[u8], m: &[u8]) -> Result<(Head, Vec<u8>)> {
    let head = verify_message(sender_public, m)?;
    Ok((head, open_verified(room_key, &head, m)?))
}

fn message_key(room_key: &[u8; 32], head: &Head) -> (Key, [u8; NONCE]) {
    let mut okm = Zeroizing::new([0u8; 32 + NONCE]);
    prim::hkdf(Some(&head.client), room_key, &[MESSAGE_INFO, &head.room.to_be_bytes(), &head.generation.to_be_bytes()], okm.as_mut());
    (Zeroizing::new(prim::array(&okm[..32]).expect("32")), prim::array(&okm[32..]).expect("12"))
}

/// ISO/IEC 7816-4 padding: 0x80, then zeros up to a multiple of [`PAD`]
/// (always at least one byte added).
fn pad(p: &[u8]) -> Vec<u8> {
    let n = (p.len() / PAD + 1) * PAD;
    let mut v = Vec::with_capacity(n);
    v.extend_from_slice(p);
    v.push(0x80);
    v.resize(n, 0);
    v
}

fn unpad(p: &[u8]) -> Result<Vec<u8>> {
    let end = p.iter().rposition(|&b| b != 0).ok_or(Error::Invalid)?;
    if p[end] != 0x80 || p.len() - end > PAD {
        return Err(Error::Invalid);
    }
    Ok(p[..end].to_vec())
}

// --------------------------------------------------------------- keyring --

/// A device's open keys for reading and writing chat: the person's Talk
/// identities (every generation, since older rooms are wrapped for older
/// ones), the room keys it has opened and the verifying keys of the people
/// it has met. Opening a page of messages then costs one HKDF, one AES-GCM
/// and one signature check each, with nothing parsed twice.
#[derive(Default)]
pub struct Keyring {
    me: HashMap<u32, Identity>,
    user: u64,
    current: u32,
    rooms: HashMap<(u64, u32), Key>,
    people: HashMap<(u64, u32), VerifyingKey>,
}

impl Keyring {
    /// An empty keyring for `user`.
    pub fn new(user: u64) -> Keyring {
        Keyring { user, ..Keyring::default() }
    }

    /// Adds one of the person's identities (opened elsewhere); the highest
    /// generation is the one that signs.
    pub fn add_identity(&mut self, pgen: u32, id: Identity) {
        self.people.insert((self.user, pgen), PublicIdentity::parse(&id.public_bundle()).expect("own bundle").verifying_key());
        self.current = self.current.max(pgen);
        self.me.insert(pgen, id);
    }

    /// The identity that signs new messages and generations.
    pub fn current(&self) -> Result<(u32, &Identity)> {
        self.me.get(&self.current).map(|id| (self.current, id)).ok_or(Error::Invalid)
    }

    /// Adds someone's public key, as remembered by the device.
    pub fn add_person(&mut self, user: u64, pgen: u32, public: &[u8]) -> Result<()> {
        self.people.insert((user, pgen), PublicIdentity::parse(public)?.verifying_key());
        Ok(())
    }

    /// Adds someone's Ed25519 key alone (32 bytes): enough to check their
    /// messages; what the server sends with pages of messages.
    pub fn add_signer(&mut self, user: u64, pgen: u32, ed: &[u8]) -> Result<()> {
        let ed = VerifyingKey::from_bytes(&prim::array(ed)?).map_err(|_| Error::Invalid)?;
        self.people.insert((user, pgen), ed);
        Ok(())
    }

    /// Whether a person's key is known.
    pub fn knows(&self, user: u64, pgen: u32) -> bool {
        self.people.contains_key(&(user, pgen))
    }

    /// Adds an opened room key.
    pub fn add_room_key(&mut self, room: u64, generation: u32, key: Key) {
        self.rooms.insert((room, generation), key);
    }

    /// A room key, if opened.
    pub fn room_key(&self, room: u64, generation: u32) -> Option<&Key> {
        self.rooms.get(&(room, generation))
    }

    /// Opens one's wrap of a room key (for the identity it was made for)
    /// and keeps it.
    pub fn open_room_key(&mut self, wrapped: &[u8], room: u64, generation: u32, commit: &[u8; 32]) -> Result<()> {
        let fp = wrap::parse(wrapped)?.fingerprint;
        let id = self.me.values().find(|id| id.fingerprint() == fp).ok_or(Error::Invalid)?;
        let k = unwrap_room_key(id, wrapped, room, generation, commit)?;
        self.rooms.insert((room, generation), k);
        Ok(())
    }

    /// Checks a generation's signature by its creator (whose key must be
    /// known), then opens one's wrap of it and keeps the key, which it
    /// also gives back (the device keeps it sealed, so a reload needs no
    /// X-Wing again).
    #[allow(clippy::too_many_arguments)]
    pub fn open_generation(&mut self, wrapped: &[u8], room: u64, generation: u32, creator: u64, creator_pgen: u32, commit: &[u8; 32], sig: &[u8]) -> Result<Key> {
        self.check_generation(room, generation, creator, creator_pgen, commit, sig)?;
        self.open_room_key(wrapped, room, generation, commit)?;
        Ok(Zeroizing::new(**self.rooms.get(&(room, generation)).expect("just added")))
    }

    /// Takes a room key given whole rather than wrapped (a room's sealed
    /// copy, released by the server to someone joining an open room;
    /// docs/talk-format.md, "A room's sealed copy"): the generation's
    /// signature by its creator (whose key must be known) and the key's
    /// commitment are checked exactly as for a wrap, so a key the server
    /// made up, or one of another room or generation, is refused. Kept on
    /// success, and given back for the device to keep sealed.
    #[allow(clippy::too_many_arguments)]
    pub fn accept_generation(&mut self, key: &[u8], room: u64, generation: u32, creator: u64, creator_pgen: u32, commit: &[u8; 32], sig: &[u8]) -> Result<Key> {
        self.check_generation(room, generation, creator, creator_pgen, commit, sig)?;
        let key: Key = Zeroizing::new(prim::array(key).map_err(|_| Error::Invalid)?);
        if &commitment(&key, room, generation) != commit {
            return Err(Error::Auth);
        }
        self.rooms.insert((room, generation), Zeroizing::new(*key));
        Ok(key)
    }

    /// Checks a generation's record: its creator's signature over the room,
    /// the generation, the creator and the commitment.
    fn check_generation(&self, room: u64, generation: u32, creator: u64, creator_pgen: u32, commit: &[u8; 32], sig: &[u8]) -> Result<()> {
        let ed = self.people.get(&(creator, creator_pgen)).ok_or(Error::Invalid)?;
        let sig = ed25519_dalek::Signature::from_bytes(&prim::array(sig).map_err(|_| Error::Auth)?);
        ed.verify_strict(&generation_signed(room, generation, creator, creator_pgen, commit), &sig).map_err(|_| Error::Auth)
    }

    /// A held room key, whole: what a device sends to be kept as the room's
    /// sealed copy while the room is open to joiners.
    pub fn export_room_key(&self, room: u64, generation: u32) -> Result<Key> {
        self.rooms.get(&(room, generation)).map(|k| Zeroizing::new(**k)).ok_or(Error::Invalid)
    }

    /// Wraps a held room key for someone (a new member, a pending one).
    pub fn wrap_for(&self, recipient_public: &[u8], room: u64, generation: u32) -> Result<Vec<u8>> {
        let key = self.rooms.get(&(room, generation)).ok_or(Error::Invalid)?;
        wrap_room_key(recipient_public, key, room, generation)
    }

    /// Verifies and opens a message with the keys held.
    pub fn open(&self, m: &[u8]) -> Result<(Head, Vec<u8>)> {
        let head = Head::parse(m)?;
        let ed = self.people.get(&(head.sender, head.sender_pgen)).ok_or(Error::Invalid)?;
        let key = self.rooms.get(&(head.room, head.generation)).ok_or(Error::Invalid)?;
        verify_with(ed, m)?;
        Ok((head, open_verified(key, &head, m)?))
    }

    /// Seals a message as the person, with the room's key of `generation`.
    pub fn seal(&self, kind: u8, room: u64, generation: u32, reference: u64, client: [u8; 16], payload: &[u8]) -> Result<Vec<u8>> {
        let (pgen, me) = self.current()?;
        let key = self.rooms.get(&(room, generation)).ok_or(Error::Invalid)?;
        let head = Head { kind, room, generation, sender: self.user, sender_pgen: pgen, reference, client };
        seal_message(me, key, &head, payload)
    }

    /// Makes and keeps a new generation of a room, signed by the person.
    pub fn new_generation(&mut self, room: u64, generation: u32) -> Result<Generation> {
        let (pgen, me) = self.current()?;
        let g = new_generation(me, room, generation, self.user, pgen)?;
        self.rooms.insert((room, generation), Zeroizing::new(*g.key));
        Ok(g)
    }
}
