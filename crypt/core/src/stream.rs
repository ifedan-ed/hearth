//! The sealed stream, version 1 (docs/encryption.md, "Sealed stream"):
//! every encrypted file, at rest and end to end, is a header followed by
//! AES-256-GCM chunks.
//!
//! The construction is age's STREAM (a chunk counter and a last-chunk flag
//! in each nonce, so chunks cannot be reordered, dropped or appended) with
//! Tink's per-stream payload key (HKDF from the file key and a random salt
//! in the header, so one file key can seal many streams without ever
//! repeating a nonce). The whole header is every chunk's additional data,
//! so no header byte can change unnoticed.
//!
//! Three ways in, from the smallest to the most convenient:
//! - [`StreamKey`]: seal or open one chunk by index (random access, and
//!   what the browser mirrors with WebCrypto);
//! - [`Encryptor`] / [`Decryptor`]: push bytes in as they arrive, get
//!   sealed or opened bytes out, holding at most a chunk;
//! - [`encrypt`] / [`decrypt`]: a whole buffer at once.

use aes_gcm::Aes256Gcm;
use zeroize::{Zeroize, Zeroizing};

use crate::prim::{self, NONCE, TAG};
use crate::{Error, Key, Result};

/// The first four bytes of every sealed stream.
pub const MAGIC: &[u8; 4] = b"HRTH";
/// The only version.
pub const VERSION: u8 = 1;
/// Suite 1: AES-256-GCM, the only one.
pub const SUITE_AES256GCM: u8 = 1;
/// Flag bit 0: a key block (the at-rest wrapped file key) follows.
pub const FLAG_KEY_BLOCK: u8 = 1;
/// The smallest chunk size exponent (4 KiB chunks).
pub const MIN_EXP: u8 = 12;
/// The largest chunk size exponent (16 MiB chunks).
pub const MAX_EXP: u8 = 24;
/// The default chunk size exponent (1 MiB chunks).
pub const DEFAULT_EXP: u8 = 20;
/// The header without a key block.
pub const HEADER_LEN: usize = 24;
/// The header with the at-rest key block.
pub const KEYED_HEADER_LEN: usize = 100;
/// The info string of the payload key's HKDF.
const PAYLOAD_INFO: &[u8] = b"hearth sealed stream v1";

/// A parsed or newly made header: its exact bytes (the additional data of
/// every chunk) and what they say.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Header {
    bytes: Vec<u8>,
}

impl Header {
    /// A header without a key block (end to end: the file key lives in the
    /// folder metadata). `salt` must be 16 fresh random bytes; [`Header::random`]
    /// draws them.
    pub fn new(exp: u8, salt: &[u8; 16]) -> Result<Header> {
        check_exp(exp)?;
        let mut b = Vec::with_capacity(HEADER_LEN);
        b.extend_from_slice(MAGIC);
        b.extend_from_slice(&[VERSION, SUITE_AES256GCM, exp, 0]);
        b.extend_from_slice(salt);
        Ok(Header { bytes: b })
    }

    /// [`Header::new`] with a random salt.
    pub fn random(exp: u8) -> Result<Header> {
        Header::new(exp, &prim::random()?)
    }

    /// A header with the at-rest key block: `file_key` sealed by the owner
    /// key `owner_key` (known by `key_id`), additional data the first 40
    /// bytes. `salt` and `wrap_nonce` must be fresh random bytes.
    pub fn new_keyed(
        exp: u8,
        salt: &[u8; 16],
        key_id: &[u8; 16],
        owner_key: &[u8; 32],
        file_key: &[u8; 32],
        wrap_nonce: &[u8; NONCE],
    ) -> Result<Header> {
        let mut h = Header::new(exp, salt)?;
        h.bytes[7] = FLAG_KEY_BLOCK;
        h.bytes.extend_from_slice(key_id);
        let wrapped = prim::seal(owner_key, wrap_nonce, &h.bytes[..40], file_key);
        h.bytes.extend_from_slice(wrap_nonce);
        h.bytes.extend_from_slice(&wrapped);
        debug_assert_eq!(h.bytes.len(), KEYED_HEADER_LEN);
        Ok(h)
    }

    /// Reads the header at the start of `buf` (which may hold more: the
    /// chunks). Refuses anything docs/encryption.md does not define.
    pub fn parse(buf: &[u8]) -> Result<Header> {
        if buf.len() < HEADER_LEN || &buf[..4] != MAGIC || buf[4] != VERSION || buf[5] != SUITE_AES256GCM {
            return Err(Error::Invalid);
        }
        check_exp(buf[6])?;
        let len = match buf[7] {
            0 => HEADER_LEN,
            FLAG_KEY_BLOCK => KEYED_HEADER_LEN,
            _ => return Err(Error::Invalid),
        };
        if buf.len() < len {
            return Err(Error::Invalid);
        }
        Ok(Header { bytes: buf[..len].to_vec() })
    }

    /// The header's bytes.
    pub fn as_bytes(&self) -> &[u8] {
        &self.bytes
    }

    /// The header's length: 24, or 100 with a key block.
    pub fn len(&self) -> usize {
        self.bytes.len()
    }

    /// Never empty; here for clippy's len-without-is-empty rule.
    pub fn is_empty(&self) -> bool {
        false
    }

    /// The chunk size exponent.
    pub fn exp(&self) -> u8 {
        self.bytes[6]
    }

    /// Plaintext bytes per chunk.
    pub fn chunk_size(&self) -> usize {
        1 << self.exp()
    }

    /// The salt.
    pub fn salt(&self) -> &[u8] {
        &self.bytes[8..24]
    }

    /// The owner key's id, when the header has a key block.
    pub fn key_id(&self) -> Option<[u8; 16]> {
        (self.bytes.len() == KEYED_HEADER_LEN).then(|| prim::array(&self.bytes[24..40]).expect("16 bytes"))
    }

    /// Opens the key block with the owner key; [`Error::Invalid`] when the
    /// header has none, [`Error::Auth`] when the key is not the right one.
    pub fn unwrap_file_key(&self, owner_key: &[u8; 32]) -> Result<Key> {
        if self.bytes.len() != KEYED_HEADER_LEN {
            return Err(Error::Invalid);
        }
        let nonce: [u8; NONCE] = prim::array(&self.bytes[40..52])?;
        let mut k = prim::open(owner_key, &nonce, &self.bytes[..40], &self.bytes[52..])?;
        let key = Zeroizing::new(prim::array(&k)?);
        k.zeroize();
        Ok(key)
    }
}

fn check_exp(exp: u8) -> Result<()> {
    if (MIN_EXP..=MAX_EXP).contains(&exp) { Ok(()) } else { Err(Error::Invalid) }
}

/// The payload key: HKDF(file key, the header's salt, "hearth sealed
/// stream v1").
pub fn payload_key(file_key: &[u8; 32], header: &Header) -> Key {
    prim::hkdf_key(Some(header.salt()), file_key, &[PAYLOAD_INFO])
}

/// Chunk `index`'s nonce: the index as an 11-byte big-endian integer, then
/// 1 for the last chunk and 0 otherwise.
pub fn chunk_nonce(index: u64, last: bool) -> [u8; NONCE] {
    let mut n = [0u8; NONCE];
    n[3..11].copy_from_slice(&index.to_be_bytes());
    n[11] = last as u8;
    n
}

/// How many chunks n plaintext bytes make: at least one (an empty file is
/// one empty last chunk).
pub fn chunk_count(n: u64, exp: u8) -> u64 {
    if n == 0 { 1 } else { n.div_ceil(1u64 << exp) }
}

/// The sealed size of n plaintext bytes: header + n + 16 per chunk.
/// [`Error::Invalid`] for an exponent outside 12..=24, a header length that
/// is neither 24 nor 100, or an overflow.
pub fn sealed_size(n: u64, exp: u8, header_len: usize) -> Result<u64> {
    check_exp(exp)?;
    check_header_len(header_len)?;
    chunk_count(n, exp)
        .checked_mul(TAG as u64)
        .and_then(|t| t.checked_add(n))
        .and_then(|s| s.checked_add(header_len as u64))
        .ok_or(Error::Invalid)
}

/// The plaintext size of a sealed stream of `sealed` bytes, or
/// [`Error::Invalid`] when no plaintext gives that size (so a stream cut
/// at a chunk boundary minus a tag, or holding a stray byte, is refused
/// before anything is decrypted).
pub fn plain_size(sealed: u64, exp: u8, header_len: usize) -> Result<u64> {
    check_exp(exp)?;
    check_header_len(header_len)?;
    let body = sealed.checked_sub(header_len as u64).ok_or(Error::Invalid)?;
    let full = (1u64 << exp) + TAG as u64;
    let chunks = body.div_ceil(full);
    if chunks == 0 {
        return Err(Error::Invalid);
    }
    let last = body - (chunks - 1) * full;
    // The last chunk holds 1..=C bytes, or 0 when it is the only chunk.
    if last < TAG as u64 || (last == TAG as u64 && chunks > 1) {
        return Err(Error::Invalid);
    }
    Ok(body - chunks * TAG as u64)
}

fn check_header_len(len: usize) -> Result<()> {
    if len == HEADER_LEN || len == KEYED_HEADER_LEN { Ok(()) } else { Err(Error::Invalid) }
}

/// Which sealed bytes to read for a plaintext range, and what to do with
/// them: read `sealed_len` bytes from `sealed_offset`, open chunks `first`
/// to `first + count - 1` (the stream's last chunk is index `last_index`),
/// drop `skip` plaintext bytes from the front and keep `len`.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Span {
    pub first: u64,
    pub count: u64,
    pub last_index: u64,
    pub sealed_offset: u64,
    pub sealed_len: u64,
    pub skip: u64,
    pub len: u64,
}

/// The [`Span`] for `len` plaintext bytes from `offset` (`len` is cut at
/// the end of the file) of a stream holding `plain` bytes. A range
/// starting at or past the end is an empty span reading nothing.
pub fn span(plain: u64, offset: u64, len: u64, exp: u8, header_len: usize) -> Result<Span> {
    check_exp(exp)?;
    check_header_len(header_len)?;
    let last_index = chunk_count(plain, exp) - 1;
    let len = len.min(plain.saturating_sub(offset));
    if len == 0 {
        return Ok(Span { first: 0, count: 0, last_index, sealed_offset: 0, sealed_len: 0, skip: 0, len: 0 });
    }
    let c = 1u64 << exp;
    let first = offset / c;
    let end_chunk = (offset + len - 1) / c;
    let full = c + TAG as u64;
    let sealed_offset = header_len as u64 + first * full;
    // Every chunk but the stream's last is full; the last is shorter.
    let end = if end_chunk == last_index {
        sealed_size(plain, exp, header_len)?
    } else {
        header_len as u64 + (end_chunk + 1) * full
    };
    Ok(Span {
        first,
        count: end_chunk - first + 1,
        last_index,
        sealed_offset,
        sealed_len: end - sealed_offset,
        skip: offset - first * c,
        len,
    })
}

/// The payload key and header of one stream, ready to seal or open any
/// chunk by index.
pub struct StreamKey {
    cipher: Aes256Gcm,
    header: Header,
}

impl StreamKey {
    /// Derives the payload key for `header` from `file_key`.
    pub fn new(file_key: &[u8; 32], header: Header) -> StreamKey {
        let pk = payload_key(file_key, &header);
        StreamKey { cipher: prim::cipher(&pk), header }
    }

    /// The header this key seals under.
    pub fn header(&self) -> &Header {
        &self.header
    }

    /// Seals chunk `index` (`last` marks the stream's last chunk).
    pub fn seal_chunk(&self, index: u64, last: bool, plaintext: &[u8]) -> Vec<u8> {
        prim::seal_with(&self.cipher, &chunk_nonce(index, last), self.header.as_bytes(), plaintext)
    }

    /// Opens chunk `index`; [`Error::Auth`] when it was changed, moved, or
    /// its last flag is not what the caller expects.
    pub fn open_chunk(&self, index: u64, last: bool, sealed: &[u8]) -> Result<Vec<u8>> {
        self.check_chunk(index, last, sealed.len())?;
        prim::open_with(&self.cipher, &chunk_nonce(index, last), self.header.as_bytes(), sealed)
    }

    /// [`StreamKey::open_chunk`] in place.
    pub fn open_chunk_in_place(&self, index: u64, last: bool, buf: &mut Vec<u8>) -> Result<()> {
        self.check_chunk(index, last, buf.len())?;
        prim::open_in_place(&self.cipher, &chunk_nonce(index, last), self.header.as_bytes(), buf)
    }

    /// The length rules: a middle chunk is exactly full; the last holds
    /// 1..=C bytes, or 0 only as chunk 0.
    fn check_chunk(&self, index: u64, last: bool, sealed_len: usize) -> Result<()> {
        let c = self.header.chunk_size();
        let ok = if last {
            sealed_len <= c + TAG && (sealed_len > TAG || (sealed_len == TAG && index == 0))
        } else {
            sealed_len == c + TAG
        };
        if ok { Ok(()) } else { Err(Error::Auth) }
    }

    /// Opens a [`Span`]'s sealed bytes (exactly `span.sealed_len` of them)
    /// into the plaintext range it stands for.
    pub fn open_span(&self, span: &Span, sealed: &[u8]) -> Result<Vec<u8>> {
        if sealed.len() as u64 != span.sealed_len {
            return Err(Error::Invalid);
        }
        let full = self.header.chunk_size() + TAG;
        let mut out = Vec::with_capacity(span.count as usize * self.header.chunk_size());
        for (i, ct) in sealed.chunks(full).enumerate() {
            let index = span.first + i as u64;
            out.extend_from_slice(&self.open_chunk(index, index == span.last_index, ct)?);
        }
        let skip = span.skip as usize;
        Ok(out[skip..skip + span.len as usize].to_vec())
    }
}

/// Seals a stream from bytes pushed in any pieces. Holds back up to one
/// chunk, because a chunk can only be sealed once it is known whether it is
/// the last.
pub struct Encryptor {
    key: StreamKey,
    buf: Vec<u8>,
    index: u64,
    header_out: bool,
}

impl Encryptor {
    /// Starts a stream under `header` (made fresh for every stream).
    pub fn new(file_key: &[u8; 32], header: Header) -> Encryptor {
        let cap = header.chunk_size();
        Encryptor { key: StreamKey::new(file_key, header), buf: Vec::with_capacity(cap), index: 0, header_out: false }
    }

    /// Takes more plaintext; returns the sealed bytes ready so far (the
    /// header first).
    pub fn update(&mut self, mut data: &[u8]) -> Vec<u8> {
        let c = self.key.header.chunk_size();
        let mut out = self.take_header();
        while !data.is_empty() {
            // A full buffer is sealed only when more data proves it is not
            // the last chunk.
            if self.buf.len() == c {
                self.seal_buffered(false, &mut out);
            }
            let n = (c - self.buf.len()).min(data.len());
            self.buf.extend_from_slice(&data[..n]);
            data = &data[n..];
        }
        out
    }

    /// Seals what is left as the last chunk.
    pub fn finish(mut self) -> Vec<u8> {
        let mut out = self.take_header();
        self.seal_buffered(true, &mut out);
        out
    }

    fn take_header(&mut self) -> Vec<u8> {
        if self.header_out {
            return Vec::new();
        }
        self.header_out = true;
        self.key.header.as_bytes().to_vec()
    }

    fn seal_buffered(&mut self, last: bool, out: &mut Vec<u8>) {
        let nonce = chunk_nonce(self.index, last);
        let mut chunk = std::mem::replace(&mut self.buf, Vec::with_capacity(self.key.header.chunk_size()));
        prim::seal_in_place(&self.key.cipher, &nonce, self.key.header.as_bytes(), &mut chunk);
        out.extend_from_slice(&chunk);
        self.index += 1;
    }
}

impl Drop for Encryptor {
    fn drop(&mut self) {
        self.buf.zeroize();
    }
}

/// Where a [`Decryptor`] gets the file key.
pub enum KeySource {
    /// The file key itself (end to end: from the folder metadata).
    File(Key),
    /// The owner key that opens the header's key block (at rest).
    Owner(Key),
}

/// Opens a stream from sealed bytes pushed in any pieces. Holds back one
/// chunk plus one byte, so it knows which chunk is the last.
pub struct Decryptor {
    source: Option<KeySource>,
    key: Option<StreamKey>,
    buf: Vec<u8>,
    index: u64,
}

impl Decryptor {
    /// Starts reading a stream; the header comes with the first bytes.
    pub fn new(source: KeySource) -> Decryptor {
        Decryptor { source: Some(source), key: None, buf: Vec::new(), index: 0 }
    }

    /// Takes more sealed bytes; returns the plaintext opened so far.
    pub fn update(&mut self, data: &[u8]) -> Result<Vec<u8>> {
        self.buf.extend_from_slice(data);
        let mut out = Vec::new();
        if self.key.is_none() && !self.start()? {
            return Ok(out);
        }
        let key = self.key.as_ref().expect("started");
        let full = key.header.chunk_size() + TAG;
        let mut at = 0;
        // Open a full chunk only when more bytes follow it: then it cannot
        // be the last.
        while self.buf.len() - at > full {
            let pt = key.open_chunk(self.index, false, &self.buf[at..at + full])?;
            out.extend_from_slice(&pt);
            self.index += 1;
            at += full;
        }
        self.buf.drain(..at);
        Ok(out)
    }

    /// Opens the last chunk; refuses a stream cut short or extended.
    pub fn finish(mut self) -> Result<Vec<u8>> {
        if self.key.is_none() && !self.start()? {
            return Err(Error::Invalid);
        }
        let key = self.key.as_ref().expect("started");
        let mut last = std::mem::take(&mut self.buf);
        key.open_chunk_in_place(self.index, true, &mut last)?;
        Ok(last)
    }

    /// Parses the header once enough bytes are in; false while too few.
    fn start(&mut self) -> Result<bool> {
        if self.buf.len() < HEADER_LEN || (self.buf[7] == FLAG_KEY_BLOCK && self.buf.len() < KEYED_HEADER_LEN) {
            // Check what is there already, so garbage fails early.
            if self.buf.len() >= 8 {
                Header::parse(&[&self.buf[..8], &[0u8; KEYED_HEADER_LEN][8..]].concat())?;
            }
            return Ok(false);
        }
        let header = Header::parse(&self.buf)?;
        let file_key = match self.source.take().expect("one start") {
            KeySource::File(k) => k,
            KeySource::Owner(owner) => header.unwrap_file_key(&owner)?,
        };
        self.buf.drain(..header.len());
        self.key = Some(StreamKey::new(&file_key, header));
        Ok(true)
    }
}

impl Drop for Decryptor {
    fn drop(&mut self) {
        self.buf.zeroize();
    }
}

/// Seals a whole buffer under `header`.
pub fn encrypt(file_key: &[u8; 32], header: Header, plaintext: &[u8]) -> Vec<u8> {
    let mut e = Encryptor::new(file_key, header);
    let mut out = e.update(plaintext);
    out.extend_from_slice(&e.finish());
    out
}

/// Opens a whole sealed buffer. The size is checked first, so a stream of
/// an impossible length is refused without decrypting anything; each chunk
/// is then opened straight into the output (no copies beyond the one).
pub fn decrypt(source: KeySource, sealed: &[u8]) -> Result<Vec<u8>> {
    let header = Header::parse(sealed)?;
    let plain = plain_size(sealed.len() as u64, header.exp(), header.len())?;
    let count = chunk_count(plain, header.exp());
    let file_key = match source {
        KeySource::File(k) => k,
        KeySource::Owner(owner) => header.unwrap_file_key(&owner)?,
    };
    let hl = header.len();
    let key = StreamKey::new(&file_key, header);
    let full = key.header.chunk_size() + TAG;
    let mut out = Vec::with_capacity(plain as usize);
    for (i, ct) in sealed[hl..].chunks(full).enumerate() {
        let (index, last) = (i as u64, i as u64 == count - 1);
        key.check_chunk(index, last, ct.len())?;
        let (data, tag) = ct.split_at(ct.len() - TAG);
        let start = out.len();
        out.extend_from_slice(data);
        if let Err(e) = prim::open_detached(&key.cipher, &chunk_nonce(index, last), key.header.as_bytes(), &mut out[start..], tag) {
            out.zeroize();
            return Err(e);
        }
    }
    Ok(out)
}
