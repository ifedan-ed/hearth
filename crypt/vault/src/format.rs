//! Bitwarden's V2 formats, written from its published sources (the formats
//! and test vectors of bitwarden/sdk-internal; no code of it is here):
//!
//!   user key       a COSE key: 32 bytes, an algorithm (XAES-256-GCM, or
//!                  XChaCha20-Poly1305 for the first accounts) and an id
//!   cipher string  "7." base64(COSE_Encrypt0): the algorithm, what the
//!                  content is and the key's id are authenticated with it
//!   sealed item    JSON {format_version, wrapped_cek, envelope}: the whole
//!                  item as CBOR under a key of its own, which the item's
//!                  key wraps
//!   account keys   an ML-DSA-44 key pair that signs the account's public
//!                  key and its security state, so a server cannot swap
//!                  the one or turn back the other
//!
//! V1's cipher strings ("2.": AES-256-CBC with HMAC-SHA256) are here too,
//! because a V2 item's key is a V1 key and wraps with them.

use aes::cipher::{BlockModeDecrypt, BlockModeEncrypt, KeyIvInit, block_padding::Pkcs7};
use aes_gcm::aead::{AeadInOut, KeyInit, Nonce};
use base64::Engine;
use base64::engine::general_purpose::STANDARD as B64;
use ciborium::Value;
use coset::iana::{Algorithm as Iana, CoapContentFormat, KeyType};
use coset::{Algorithm, CborSerializable, ContentType, CoseEncrypt0, CoseEncrypt0Builder, CoseKey, CoseSign1, Header, HeaderBuilder, Label, RegisteredLabel};
use hmac::{Hmac, Mac};
use ml_dsa::signature::Verifier;
use ml_dsa::{ExpandedSigningKey, MlDsa44};
use sha2::{Digest, Sha256};
use zeroize::Zeroizing;

/// Why something was refused. The texts are for people: the screen shows
/// them.
#[derive(Debug, PartialEq, Eq)]
pub enum Error {
    /// Not the format it should be.
    Malformed,
    /// A format, algorithm or kind of key this version does not know.
    Unsupported,
    /// Another key's, or changed since it was made.
    Refused,
}

impl std::fmt::Display for Error {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(match self {
            Error::Malformed => "The value is not well formed",
            Error::Unsupported => "The value is encrypted in a way Hearth does not know",
            Error::Refused => "The value does not authenticate",
        })
    }
}

type R<T> = Result<T, Error>;
/// Bytes that are overwritten when dropped.
pub type Secret = Zeroizing<Vec<u8>>;

// ----------------------------------------------------------------- keys --

/// What a key encrypts with. Bitwarden's private COSE numbers, and
/// AES-256-GCM's registered one for a sealed item's own key.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Alg {
    CbcHmac,
    XChaCha,
    Xaes,
    Gcm,
}

const XCHACHA: i64 = -70_000;
const XAES: i64 = -70_010;
const CBC_HMAC: i64 = -70_011;

impl Alg {
    fn cose(self) -> Algorithm {
        match self {
            Alg::CbcHmac => Algorithm::PrivateUse(CBC_HMAC),
            Alg::XChaCha => Algorithm::PrivateUse(XCHACHA),
            Alg::Xaes => Algorithm::PrivateUse(XAES),
            Alg::Gcm => Algorithm::Assigned(Iana::A256GCM),
        }
    }

    fn from_cose(a: &Algorithm) -> R<Alg> {
        [Alg::CbcHmac, Alg::XChaCha, Alg::Xaes, Alg::Gcm].into_iter().find(|x| x.cose() == *a).ok_or(Error::Unsupported)
    }

    fn key_len(self) -> usize {
        if self == Alg::CbcHmac { 64 } else { 32 }
    }

    fn nonce_len(self) -> usize {
        match self {
            Alg::CbcHmac => 16,
            Alg::XChaCha | Alg::Xaes => 24,
            Alg::Gcm => 12,
        }
    }
}

/// A symmetric key of either generation.
pub struct Key {
    alg: Alg,
    id: [u8; 16],
    bytes: Secret,
    /// A V2 key exactly as it came, so wrapping it again changes nothing
    /// in it (what it may be used for, a field from a later version).
    cose: Option<Secret>,
}

/// The shortest stored V2 key: one byte more than a V1 key, so that the
/// length tells them apart.
const STORED_MIN: usize = 65;

impl Key {
    /// Reads a stored key: 64 bytes (V1), or a padded COSE key (V2).
    pub fn parse(stored: &[u8]) -> R<Key> {
        if stored.len() == 64 {
            return Ok(Key { alg: Alg::CbcHmac, id: v1_id(stored), bytes: Zeroizing::new(stored.to_vec()), cose: None });
        }
        if stored.len() < STORED_MIN {
            return Err(Error::Malformed);
        }
        Key::from_cose(unpad(stored)?)
    }

    fn from_cose(cose: &[u8]) -> R<Key> {
        let k = CoseKey::from_slice(cose).map_err(|_| Error::Malformed)?;
        if k.kty != RegisteredLabel::Assigned(KeyType::Symmetric) {
            return Err(Error::Unsupported);
        }
        let alg = Alg::from_cose(k.alg.as_ref().ok_or(Error::Malformed)?)?;
        // -1: the key itself (RFC 9053, "Symmetric Keys").
        let bytes = Zeroizing::new(param(&k, -1)?.to_vec());
        if bytes.len() != alg.key_len() {
            return Err(Error::Malformed);
        }
        if alg == Alg::CbcHmac {
            return Key::parse(&bytes);
        }
        let id = k.key_id.as_slice().try_into().map_err(|_| Error::Malformed)?;
        Ok(Key { alg, id, bytes, cose: Some(Zeroizing::new(cose.to_vec())) })
    }

    /// A new AES-256-GCM key for one sealed item, allowed to open only
    /// (key operation 4), as Bitwarden's clients store it.
    fn for_blob() -> R<Key> {
        let (bytes, id) = (Zeroizing::new(random::<32>()?), random::<16>()?);
        let mut k = coset::CoseKeyBuilder::new_symmetric_key(bytes.to_vec()).key_id(id.to_vec()).add_key_op(coset::iana::KeyOperation::Decrypt).build();
        k.alg = Some(Alg::Gcm.cose());
        let cose = k.to_vec().map_err(|_| Error::Malformed)?;
        Ok(Key { alg: Alg::Gcm, id, bytes: Zeroizing::new(bytes.to_vec()), cose: Some(Zeroizing::new(cose)) })
    }

    /// The key as Bitwarden stores it (what `parse` reads).
    pub fn stored(&self) -> Secret {
        match &self.cose {
            None => self.bytes.clone(),
            Some(c) => pad(c, STORED_MIN),
        }
    }

    /// Its id, as the server writes key ids.
    pub fn id_hex(&self) -> String {
        self.id.iter().map(|b| format!("{b:02x}")).collect()
    }
}

/// A V1 key has no id of its own: its COSE thumbprint (RFC 9679: SHA-256
/// of the CBOR map {1: 4, -1: key}), cut to 16 bytes.
fn v1_id(key: &[u8]) -> [u8; 16] {
    let h = Sha256::new().chain_update([0xa2, 0x01, 0x04, 0x20, 0x58, 0x40]).chain_update(key).finalize();
    h[..16].try_into().expect("a hash is longer than 16 bytes")
}

/// A byte-string parameter of a COSE key.
fn param(k: &CoseKey, label: i64) -> R<&[u8]> {
    let found = k.params.iter().find(|(l, _)| *l == Label::Int(label));
    found.and_then(|(_, v)| v.as_bytes()).map(Vec::as_slice).ok_or(Error::Malformed)
}

fn random<const N: usize>() -> R<[u8; N]> {
    let mut b = [0; N];
    getrandom::fill(&mut b).map_err(|_| Error::Unsupported)?;
    Ok(b)
}

/// Pads to at least `min` bytes with N bytes of the value N, always one or
/// more. `min` is never more than 255 over the length here.
fn pad(data: &[u8], min: usize) -> Secret {
    let n = min.saturating_sub(data.len()).max(1);
    let mut out = Zeroizing::new(Vec::with_capacity(data.len() + n));
    out.extend_from_slice(data);
    out.resize(data.len() + n, n as u8);
    out
}

fn unpad(data: &[u8]) -> R<&[u8]> {
    let n = *data.last().ok_or(Error::Malformed)? as usize;
    if n == 0 || n > data.len() {
        return Err(Error::Malformed);
    }
    Ok(&data[..data.len() - n])
}

// -------------------------------------------------------------- ciphers --

type HmacSha256 = Hmac<Sha256>;

fn mac(key: &[u8]) -> HmacSha256 {
    <HmacSha256 as KeyInit>::new_from_slice(key).expect("HMAC takes a key of any length")
}

fn cbc_seal(key: &[u8], iv: &[u8], data: &[u8]) -> R<Vec<u8>> {
    let c = cbc::Encryptor::<aes::Aes256>::new_from_slices(key, iv).map_err(|_| Error::Malformed)?;
    Ok(c.encrypt_padded_vec::<Pkcs7>(data))
}

fn cbc_open(key: &[u8], iv: &[u8], data: &[u8]) -> R<Vec<u8>> {
    let c = cbc::Decryptor::<aes::Aes256>::new_from_slices(key, iv).map_err(|_| Error::Malformed)?;
    c.decrypt_padded_vec::<Pkcs7>(data).map_err(|_| Error::Refused)
}

/// The MAC of AES-256-CBC with HMAC-SHA256 as an AEAD (Bitwarden's COSE
/// use of a V1 key): each part's length is in it.
fn aead_mac(key: &[u8], iv: &[u8], ct: &[u8], aad: &[u8]) -> HmacSha256 {
    let mut m = mac(key);
    m.update(b"bitwarden.aes256-cbc-hmac-sha256-aead.v1");
    m.update(iv);
    for part in [ct, aad] {
        m.update(&(part.len() as u64).to_be_bytes());
        m.update(part);
    }
    m
}

/// One RustCrypto AEAD, sealing or opening.
fn run<A: KeyInit + AeadInOut>(key: &Key, nonce: &[u8], data: &[u8], aad: &[u8], sealing: bool) -> R<Vec<u8>> {
    let a = A::new_from_slice(&key.bytes).map_err(|_| Error::Malformed)?;
    let nonce = Nonce::<A>::try_from(nonce).map_err(|_| Error::Malformed)?;
    let mut buf = data.to_vec();
    if sealing { a.encrypt_in_place(&nonce, aad, &mut buf) } else { a.decrypt_in_place(&nonce, aad, &mut buf) }.map_err(|_| Error::Refused)?;
    Ok(buf)
}

fn aead(key: &Key, nonce: &[u8], data: &[u8], aad: &[u8], sealing: bool) -> R<Vec<u8>> {
    match key.alg {
        Alg::Gcm => run::<aes_gcm::Aes256Gcm>(key, nonce, data, aad, sealing),
        Alg::Xaes => run::<xaes_256_gcm::Xaes256Gcm>(key, nonce, data, aad, sealing),
        Alg::XChaCha => run::<chacha20poly1305::XChaCha20Poly1305>(key, nonce, data, aad, sealing),
        // Bitwarden's clients read this form and do not write it yet.
        Alg::CbcHmac if sealing => Err(Error::Unsupported),
        Alg::CbcHmac => {
            let (ct, tag) = data.split_at_checked(data.len().wrapping_sub(32)).ok_or(Error::Malformed)?;
            aead_mac(&key.bytes[32..], nonce, ct, aad).verify_slice(tag).map_err(|_| Error::Refused)?;
            cbc_open(&key.bytes[..32], nonce, ct)
        }
    }
}

// ------------------------------------------------------- COSE messages --

/// What an encrypted value holds: authenticated with it, so one kind can
/// never be passed off as another.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Content {
    Text,
    Bytes,
    Pkcs8,
    CoseKey,
    V1Key,
    /// A sealed item's CBOR.
    Item,
}

impl Content {
    const ALL: [Content; 6] = [Content::Text, Content::Bytes, Content::Pkcs8, Content::CoseKey, Content::V1Key, Content::Item];

    fn cose(self) -> ContentType {
        let text = |s: &str| ContentType::Text(s.to_owned());
        match self {
            Content::Text => text("application/x.bitwarden.utf8-padded"),
            Content::V1Key => text("application/x.bitwarden.legacy-key"),
            Content::Item => text("application/x.bitwarden.cbor-padded"),
            Content::Bytes => ContentType::Assigned(CoapContentFormat::OctetStream),
            Content::Pkcs8 => ContentType::Assigned(CoapContentFormat::Pkcs8),
            Content::CoseKey => ContentType::Assigned(CoapContentFormat::CoseKey),
        }
    }

    fn of(h: &Header) -> R<Content> {
        let ct = h.content_type.as_ref().ok_or(Error::Malformed)?;
        Content::ALL.into_iter().find(|c| c.cose() == *ct).ok_or(Error::Unsupported)
    }

    /// Texts and items hide their length in steps.
    fn padded(self, data: &[u8]) -> Secret {
        match self {
            Content::Text => pad(data, 32 * (1 + data.len() / 32)),
            Content::Item => pad(data, 64),
            _ => Zeroizing::new(data.to_vec()),
        }
    }
}

fn encrypt0(key: &Key, data: &[u8], content: Content, more: Vec<(Label, Value)>) -> R<Vec<u8>> {
    let nonce = &random::<24>()?[..key.alg.nonce_len()];
    let mut protected = HeaderBuilder::new().key_id(key.id.to_vec()).build();
    protected.alg = Some(key.alg.cose());
    protected.content_type = Some(content.cose());
    protected.rest = more;
    let msg = CoseEncrypt0Builder::new()
        .protected(protected)
        .unprotected(HeaderBuilder::new().iv(nonce.to_vec()).build())
        .try_create_ciphertext(&content.padded(data), &[], |plain, aad| aead(key, nonce, plain, aad, true))?
        .build();
    msg.to_vec().map_err(|_| Error::Malformed)
}

fn decrypt0(key: &Key, bytes: &[u8]) -> R<(Secret, Content, Header)> {
    let msg = CoseEncrypt0::from_slice(bytes).map_err(|_| Error::Malformed)?;
    let h = &msg.protected.header;
    if Alg::from_cose(h.alg.as_ref().ok_or(Error::Malformed)?)? != key.alg || h.key_id != key.id {
        return Err(Error::Refused);
    }
    // RFC 9052: a header a reader must understand and does not.
    if !h.crit.is_empty() {
        return Err(Error::Unsupported);
    }
    let content = Content::of(h)?;
    let plain = Zeroizing::new(msg.decrypt_ciphertext(&[], || Error::Malformed, |ct, aad| aead(key, &msg.unprotected.iv, ct, aad, false))?);
    let plain = match content {
        Content::Text | Content::Item => Zeroizing::new(unpad(&plain)?.to_vec()),
        _ => plain,
    };
    Ok((plain, content, h.clone()))
}

// ------------------------------------------------------- cipher strings --

fn b64(s: &str) -> R<Vec<u8>> {
    B64.decode(s).map_err(|_| Error::Malformed)
}

/// Opens a cipher string of type 2 or 7. A V1 string does not say what it
/// holds: it is given as Bytes.
pub fn open(key: &Key, s: &str) -> R<(Secret, Content)> {
    match s.split_once('.').ok_or(Error::Malformed)? {
        ("7", body) => decrypt0(key, &b64(body)?).map(|(p, c, _)| (p, c)),
        ("2", body) if key.alg == Alg::CbcHmac => {
            let mut parts = body.split('|').map(b64);
            let (Some(iv), Some(ct), Some(tag), None) = (parts.next(), parts.next(), parts.next(), parts.next()) else {
                return Err(Error::Malformed);
            };
            let (iv, ct) = (iv?, ct?);
            mac(&key.bytes[32..]).chain_update(&iv).chain_update(&ct).verify_slice(&tag?).map_err(|_| Error::Refused)?;
            Ok((Zeroizing::new(cbc_open(&key.bytes[..32], &iv, &ct)?), Content::Bytes))
        }
        ("2", _) => Err(Error::Refused),
        _ => Err(Error::Unsupported),
    }
}

/// Seals bytes: "7." under a V2 key, "2." under a V1 one.
pub fn seal(key: &Key, data: &[u8], content: Content) -> R<String> {
    if key.alg != Alg::CbcHmac {
        return Ok(format!("7.{}", B64.encode(encrypt0(key, data, content, Vec::new())?)));
    }
    let iv = random::<16>()?;
    let ct = cbc_seal(&key.bytes[..32], &iv, data)?;
    let tag = mac(&key.bytes[32..]).chain_update(iv).chain_update(&ct).finalize().into_bytes();
    Ok(format!("2.{}|{}|{}", B64.encode(iv), B64.encode(ct), B64.encode(tag)))
}

/// Opens a wrapped key.
pub fn open_key(key: &Key, s: &str) -> R<Key> {
    let (plain, content) = open(key, s)?;
    match content {
        Content::CoseKey => Key::from_cose(&plain),
        Content::V1Key => Key::parse(&plain),
        // Only a "2." string: it holds a key in its stored form.
        Content::Bytes if key.alg == Alg::CbcHmac => Key::parse(&plain),
        _ => Err(Error::Refused),
    }
}

/// Wraps a key: under a V2 key as what it is, under a V1 one stored.
pub fn seal_key(key: &Key, inner: &Key) -> R<String> {
    match &inner.cose {
        Some(cose) if key.alg != Alg::CbcHmac => seal(key, cose, Content::CoseKey),
        _ => seal(key, &inner.stored(), Content::V1Key),
    }
}

/// Opens an encrypted file: the type as one byte, then the message.
pub fn open_file(key: &Key, file: &[u8]) -> R<Secret> {
    match file.split_first() {
        Some((7, msg)) => decrypt0(key, msg).map(|(p, _, _)| p),
        _ => Err(Error::Unsupported),
    }
}

// --------------------------------------------------------- sealed items --

/// The one version of a sealed item's outside and of its content there is.
const BLOB_FORMAT: u64 = 1;
const BLOB_CONTENT: &str = "1";
/// The envelope's two authenticated labels: that it is a data envelope
/// (2), and that what it holds is a vault item (1).
const OBJECT_NAMESPACE: (i64, i64) = (-80_002, 2);
const CONTENT_NAMESPACE: (i64, i64) = (-80_001, 1);

fn header_int(h: &Header, label: i64) -> Option<&Value> {
    h.rest.iter().find(|(l, _)| *l == Label::Int(label)).map(|(_, v)| v)
}

/// Opens a sealed item: its content as JSON, and whether that JSON says
/// all of it (`to_json`).
pub fn open_blob(item_key: &Key, data: &str) -> R<(serde_json::Value, bool)> {
    let outer: serde_json::Value = serde_json::from_str(data).map_err(|_| Error::Malformed)?;
    if outer["format_version"].as_u64() != Some(BLOB_FORMAT) {
        return Err(Error::Unsupported);
    }
    let text = |k: &str| outer[k].as_str().ok_or(Error::Malformed);
    let cek = open_key(item_key, text("wrapped_cek")?)?;
    let (plain, content, h) = decrypt0(&cek, &b64(text("envelope")?)?)?;
    // Bitwarden's clients let a label be missing (early envelopes) and
    // refuse a wrong one.
    for (label, want) in [OBJECT_NAMESPACE, CONTENT_NAMESPACE] {
        if header_int(&h, label).is_some_and(|v| *v != Value::from(want)) {
            return Err(Error::Refused);
        }
    }
    if content != Content::Item {
        return Err(Error::Refused);
    }
    let v: Value = ciborium::from_reader(plain.as_slice()).map_err(|_| Error::Malformed)?;
    let mut exact = outer.as_object().is_some_and(|o| o.len() == 3);
    let mut item = to_json(&v, &mut exact);
    if item["version"].as_str() != Some(BLOB_CONTENT) {
        return Err(Error::Unsupported);
    }
    exact &= item.as_object().is_some_and(|o| o.len() == 2);
    Ok((item["content"].take(), exact))
}

/// Seals an item's content under a new key of its own.
pub fn seal_blob(item_key: &Key, content: &serde_json::Value) -> R<String> {
    seal_blob_cbor(item_key, &Value::Map(vec![("version".into(), BLOB_CONTENT.into()), ("content".into(), to_cbor(content)?)]))
}

/// `seal_blob` for the whole CBOR value (apart, so that the tests can seal
/// what JSON cannot say).
pub(crate) fn seal_blob_cbor(item_key: &Key, v: &Value) -> R<String> {
    let mut plain = Zeroizing::new(Vec::new());
    ciborium::into_writer(v, &mut *plain).map_err(|_| Error::Malformed)?;
    let cek = Key::for_blob()?;
    let labels = [OBJECT_NAMESPACE, CONTENT_NAMESPACE].map(|(l, v)| (Label::Int(l), Value::from(v))).to_vec();
    let envelope = encrypt0(&cek, &plain, Content::Item, labels)?;
    Ok(serde_json::json!({
        "format_version": BLOB_FORMAT, "wrapped_cek": seal_key(item_key, &cek)?, "envelope": B64.encode(envelope),
    })
    .to_string())
}

/// The largest whole number JavaScript holds exactly.
const WHOLE: i128 = (1 << 53) - 1;

/// CBOR as JSON. What JSON (read by JavaScript) cannot hold exactly makes
/// `exact` false and is null here: the item is shown without it, and never
/// written from this.
fn to_json(v: &Value, exact: &mut bool) -> serde_json::Value {
    use serde_json::Value as J;
    match v {
        Value::Null => J::Null,
        Value::Bool(b) => J::Bool(*b),
        Value::Text(s) => J::String(s.clone()),
        Value::Integer(i) if i128::from(*i).abs() <= WHOLE => J::from(i128::from(*i) as i64),
        Value::Array(a) => J::Array(a.iter().map(|x| to_json(x, exact)).collect()),
        Value::Map(m) => {
            let mut out = serde_json::Map::new();
            for (k, x) in m {
                let known = k.as_text().map(|k| out.insert(k.to_owned(), to_json(x, exact)));
                // A key that is not text, or one that is there twice.
                *exact &= matches!(known, Some(None));
            }
            J::Object(out)
        }
        _ => {
            *exact = false;
            J::Null
        }
    }
}

fn to_cbor(v: &serde_json::Value) -> R<Value> {
    use serde_json::Value as J;
    Ok(match v {
        J::Null => Value::Null,
        J::Bool(b) => Value::Bool(*b),
        J::String(s) => Value::Text(s.clone()),
        J::Number(n) => Value::from(n.as_i64().ok_or(Error::Malformed)?),
        J::Array(a) => Value::Array(a.iter().map(to_cbor).collect::<R<_>>()?),
        J::Object(o) => Value::Map(o.iter().map(|(k, x)| Ok((Value::Text(k.clone()), to_cbor(x)?))).collect::<R<_>>()?),
    })
}

// --------------------------------------------------------- account keys --

/// A V2 account's keys, opened and checked.
pub struct Account {
    /// PKCS#8 of the RSA key; None for another kind (Bitwarden's coming
    /// post-quantum one): the account opens, its organisations do not.
    pub private_key: Option<Secret>,
    /// The public key it signed as its own (SPKI for RSA).
    pub public_key: Vec<u8>,
    /// The security state's version: from 2 on, items are sealed whole.
    pub version: u64,
}

/// Which statement a signature is of (its authenticated label -80000).
const SIGNED_NAMESPACE: i64 = -80_000;
const SIGNS_PUBLIC_KEY: i64 = 1;
const SIGNS_SECURITY_STATE: i64 = 2;

type VerifyingKey = ml_dsa::VerifyingKey<MlDsa44>;

/// The ML-DSA-44 key inside an opened signing key (COSE key type AKP; its
/// private part -2 is the 32-byte seed).
fn signing_seed(cose: &[u8]) -> R<Zeroizing<[u8; 32]>> {
    let k = CoseKey::from_slice(cose).map_err(|_| Error::Malformed)?;
    if k.kty != RegisteredLabel::Assigned(KeyType::AKP) || k.alg != Some(Algorithm::Assigned(Iana::ML_DSA_44)) {
        return Err(Error::Unsupported);
    }
    Ok(Zeroizing::new(param(&k, -2)?.try_into().map_err(|_| Error::Malformed)?))
}

fn expand(seed: &[u8; 32]) -> ExpandedSigningKey<MlDsa44> {
    ExpandedSigningKey::<MlDsa44>::from_seed(&(*seed).into())
}

/// Checks a signed statement and gives what it says (a CBOR map).
fn verified(key: &VerifyingKey, namespace: i64, signed: &str) -> R<Value> {
    let msg = CoseSign1::from_slice(&b64(signed)?).map_err(|_| Error::Malformed)?;
    let h = &msg.protected.header;
    if h.alg != Some(Algorithm::Assigned(Iana::ML_DSA_44)) || !h.crit.is_empty() {
        return Err(Error::Unsupported);
    }
    if header_int(h, SIGNED_NAMESPACE) != Some(&Value::from(namespace)) || h.content_type != Some(ContentType::Assigned(CoapContentFormat::Cbor)) {
        return Err(Error::Refused);
    }
    msg.verify_signature(&[], |sig, data| {
        let sig = ml_dsa::Signature::<MlDsa44>::try_from(sig).map_err(|_| Error::Malformed)?;
        key.verify(data, &sig).map_err(|_| Error::Refused)
    })?;
    ciborium::from_reader(msg.payload.as_deref().ok_or(Error::Malformed)?).map_err(|_| Error::Malformed)
}

fn field<'a>(v: &'a Value, name: &str) -> R<&'a Value> {
    let m = v.as_map().ok_or(Error::Malformed)?;
    m.iter().find(|(k, _)| k.as_text() == Some(name)).map(|(_, v)| v).ok_or(Error::Malformed)
}

fn whole(v: &Value) -> R<u64> {
    v.as_integer().and_then(|i| i.try_into().ok()).ok_or(Error::Malformed)
}

/// Opens a V2 account's keys and checks, as Bitwarden's clients do, that
/// its public key and its security state are signed by its own signing key
/// (which only the user key opens, so no server can make one).
pub fn open_account(user_key: &Key, private_key: &str, signing_key: &str, signed_public_key: &str, security_state: &str) -> R<Account> {
    if user_key.cose.is_none() {
        return Err(Error::Refused);
    }
    let (signing, content) = open(user_key, signing_key)?;
    if content != Content::CoseKey {
        return Err(Error::Refused);
    }
    let key = expand(&*signing_seed(&signing)?).verifying_key();
    let state = verified(&key, SIGNS_SECURITY_STATE, security_state)?;
    let public = verified(&key, SIGNS_PUBLIC_KEY, signed_public_key)?;
    let (private, content) = open(user_key, private_key)?;
    let rsa = whole(field(&public, "algorithm")?)? == 0 && whole(field(&public, "contentFormat")?)? == 0;
    Ok(Account {
        private_key: (rsa && content == Content::Pkcs8).then_some(private),
        public_key: field(&public, "publicKey")?.as_bytes().ok_or(Error::Malformed)?.clone(),
        version: whole(field(&state, "version")?)?,
    })
}

/// The user key an account was moved to, from the V1 key it had. The new
/// key must open the old one too: only a holder of both can have made the
/// pair, so a server cannot hand out a key of its own.
pub fn upgrade(held: &Key, old_under_new: &str, new_under_old: &str) -> R<Key> {
    let new = open_key(held, new_under_old)?;
    if held.cose.is_some() || new.cose.is_none() || open_key(&new, old_under_new)?.bytes != held.bytes {
        return Err(Error::Refused);
    }
    Ok(new)
}
