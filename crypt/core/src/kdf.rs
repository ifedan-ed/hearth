//! Argon2id with the caller's own parameters, for Passwords: a Bitwarden
//! account's master key is Argon2id over the vault password, salted with
//! the SHA-256 of its e-mail, at the memory, passes and lanes the account
//! records (web/src/screens/passwords/bw). Browsers have no Argon2, so
//! the web app takes it from here; everything else of Bitwarden's
//! protocol runs on WebCrypto.
//!
//! The parameters are bounded so a hostile server cannot make the browser
//! spend gigabytes or hours: 16 MiB to 1 GiB, 1 to 10 passes, 1 to 16
//! lanes, a 32-byte key.

use argon2::{Algorithm, Argon2, Params, Version};
use zeroize::Zeroizing;

use crate::{Error, Result};

/// The derived 32-byte key.
pub fn argon2id(password: &[u8], salt: &[u8], memory_kib: u32, passes: u32, lanes: u32) -> Result<Zeroizing<[u8; 32]>> {
    if !(16 * 1024..=1024 * 1024).contains(&memory_kib) || !(1..=10).contains(&passes) || !(1..=16).contains(&lanes) || salt.len() < 8 {
        return Err(Error::Invalid);
    }
    let params = Params::new(memory_kib, passes, lanes, Some(32)).map_err(|_| Error::Invalid)?;
    let mut k = Zeroizing::new([0u8; 32]);
    Argon2::new(Algorithm::Argon2id, Version::V0x13, params)
        .hash_password_into(password, salt, k.as_mut())
        .map_err(|_| Error::Invalid)?;
    Ok(k)
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A known answer made with the reference implementation
    /// (argon2-cffi's hash_secret_raw, Argon2id v1.3).
    #[test]
    fn known_answer() {
        let k = argon2id(b"correct horse battery staple", b"0123456789abcdef", 16 * 1024, 3, 4).unwrap();
        assert_eq!(crate::hex(k.as_ref()), KNOWN);
    }

    #[test]
    fn bounds() {
        assert!(argon2id(b"x", b"0123456789abcdef", 1024, 3, 4).is_err());
        assert!(argon2id(b"x", b"0123456789abcdef", 16 * 1024, 0, 4).is_err());
        assert!(argon2id(b"x", b"0123456789abcdef", 16 * 1024, 3, 17).is_err());
        assert!(argon2id(b"x", b"short", 16 * 1024, 3, 4).is_err());
    }

    const KNOWN: &str = "977ec995f1a0373752c3a2657a4a0836d9cab7b97419f9a998ac0235d19c474c";
}
