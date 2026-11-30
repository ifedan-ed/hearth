//! Why a file could not be read, as a short code the Go side acts on and
//! a sentence for the person. The code is the first word of the one line
//! written to standard error (main.rs); the exit status is 2.

use std::fmt;

/// Fail is a file that cannot be imported.
#[derive(Debug)]
pub struct Fail {
    /// not_onenote, encrypted, package, too_large, empty or damaged.
    pub code: &'static str,
    pub message: String,
}

pub type Result<T> = std::result::Result<T, Fail>;

impl Fail {
    pub fn package(message: String) -> Fail {
        Fail { code: "package", message }
    }

    pub fn too_large(message: &str) -> Fail {
        Fail {
            code: "too_large",
            message: message.into(),
        }
    }

    pub fn empty(message: &str) -> Fail {
        Fail {
            code: "empty",
            message: message.into(),
        }
    }

    /// from_parser sorts the parser's errors into what the person can do
    /// about them: a file that is not OneNote's, a password-protected
    /// section, or a damaged file.
    pub fn from_parser(e: onenote_parser::errors::Error) -> Fail {
        // The parser's error kind is not public; its messages are stable
        // (thiserror strings) and name what went wrong.
        let text = e.to_string();
        let lower = text.to_ascii_lowercase();
        let code = if lower.starts_with("not a ") || lower.contains("not fsshttpb") || lower.contains("unknown file format") {
            "not_onenote"
        } else if lower.contains("encrypt") {
            "encrypted"
        } else {
            "damaged"
        };
        Fail { code, message: text }
    }
}

/// is_encrypted says whether a section file holds OneNote's encryption
/// data (a password-protected section), found by its 64-bit header magic
/// ([MS-ONESTORE] 2.3.3.2). Only asked after the parser failed, to say
/// why; the parser cannot decrypt.
pub fn is_encrypted(data: &[u8]) -> bool {
    const MAGIC: [u8; 8] = 0xFB6B_A385_DAD1_A067u64.to_le_bytes();
    data.windows(8).any(|w| w == MAGIC)
}

impl fmt::Display for Fail {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        // One line: the code, then the message without line breaks.
        write!(f, "{} {}", self.code, self.message.replace(['\n', '\r'], " "))
    }
}
