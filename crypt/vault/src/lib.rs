//! Bitwarden's second account encryption ("V2") for Passwords: what the
//! browser cannot do itself (web/src/screens/passwords/bw/v2.ts calls it,
//! and loads it only for an account or a value that needs it). The formats
//! are in `format`; this file is the door JavaScript uses.
//!
//! Keys cross as Bitwarden stores them: 64 bytes for a V1 key, a padded
//! COSE key (always longer) for a V2 one. A failure is a thrown Error whose
//! message is `format::Error`'s text.

pub mod format;
#[cfg(test)]
mod tests;

use format::{Content, Key};
use wasm_bindgen::prelude::*;

type R<T> = Result<T, JsError>;

fn err(e: format::Error) -> JsError {
    JsError::new(&e.to_string())
}

fn key(raw: &[u8]) -> R<Key> {
    Key::parse(raw).map_err(err)
}

/// A key's id in hex: how the server tells which key a value is under.
#[wasm_bindgen(js_name = keyId)]
pub fn key_id(raw: &[u8]) -> R<String> {
    Ok(key(raw)?.id_hex())
}

/// Opens a cipher string (type 2 or 7): its text or bytes.
#[wasm_bindgen(js_name = openString)]
pub fn open_string(raw: &[u8], s: &str) -> R<Vec<u8>> {
    Ok(format::open(&key(raw)?, s).map_err(err)?.0.to_vec())
}

/// Seals a text.
#[wasm_bindgen(js_name = sealString)]
pub fn seal_string(raw: &[u8], text: &[u8]) -> R<String> {
    format::seal(&key(raw)?, text, Content::Text).map_err(err)
}

/// Opens a wrapped key, into the form keys cross in.
#[wasm_bindgen(js_name = openKey)]
pub fn open_key(raw: &[u8], s: &str) -> R<Vec<u8>> {
    Ok(format::open_key(&key(raw)?, s).map_err(err)?.stored().to_vec())
}

/// Wraps a key.
#[wasm_bindgen(js_name = sealKey)]
pub fn seal_key(raw: &[u8], inner: &[u8]) -> R<String> {
    format::seal_key(&key(raw)?, &key(inner)?).map_err(err)
}

/// Opens an encrypted file (the type byte 7, then its COSE message).
#[wasm_bindgen(js_name = openFile)]
pub fn open_file(raw: &[u8], file: &[u8]) -> R<Vec<u8>> {
    Ok(format::open_file(&key(raw)?, file).map_err(err)?.to_vec())
}

/// Opens a sealed item (a cipher's `data`): JSON `{"content", "exact"}`.
/// `exact` false: something in it has no exact JSON form, so it may be
/// shown but must not be sealed again from this JSON.
#[wasm_bindgen(js_name = openBlob)]
pub fn open_blob(item_key: &[u8], data: &str) -> R<String> {
    let (content, exact) = format::open_blob(&key(item_key)?, data).map_err(err)?;
    Ok(serde_json::json!({"content": content, "exact": exact}).to_string())
}

/// Seals an item's content (JSON) into a cipher's `data`.
#[wasm_bindgen(js_name = sealBlob)]
pub fn seal_blob(item_key: &[u8], content: &str) -> R<String> {
    let v = serde_json::from_str(content).map_err(|_| err(format::Error::Malformed))?;
    format::seal_blob(&key(item_key)?, &v).map_err(err)
}

/// A V2 account's keys, checked (`format::open_account`).
#[wasm_bindgen]
pub struct Account(format::Account);

#[wasm_bindgen]
impl Account {
    /// Opens and checks them with the account's user key.
    #[wasm_bindgen(constructor)]
    pub fn new(raw: &[u8], private_key: &str, signing_key: &str, signed_public_key: &str, security_state: &str) -> R<Account> {
        format::open_account(&key(raw)?, private_key, signing_key, signed_public_key, security_state)
            .map(Account)
            .map_err(err)
    }

    /// The private key (PKCS#8), or undefined for one that is not RSA.
    #[wasm_bindgen(js_name = privateKey)]
    pub fn private_key(&self) -> Option<Vec<u8>> {
        self.0.private_key.as_ref().map(|k| k.to_vec())
    }

    /// The public key the account signed as its own.
    #[wasm_bindgen(js_name = publicKey)]
    pub fn public_key(&self) -> Vec<u8> {
        self.0.public_key.clone()
    }

    /// The security state's version.
    pub fn version(&self) -> f64 {
        self.0.version as f64
    }
}

/// The new user key from the V1 one still held, through the account's
/// upgrade token (its two wrapped keys).
#[wasm_bindgen(js_name = upgradeKey)]
pub fn upgrade_key(held: &[u8], old_under_new: &str, new_under_old: &str) -> R<Vec<u8>> {
    Ok(format::upgrade(&key(held)?, old_under_new, new_under_old).map_err(err)?.stored().to_vec())
}
