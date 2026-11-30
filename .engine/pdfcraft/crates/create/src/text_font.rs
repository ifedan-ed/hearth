//! The fonts a text document is set in: standard Helvetica, or, for text Helvetica can't draw, the
//! faces the program installed ([`pdfcraft_fonts::unicode_text`]; without them, the bundled Inter
//! face, which carries the Latin, Greek and Cyrillic letters WinAnsiEncoding lacks). Text
//! Helvetica draws is set in Helvetica exactly as before. Other text is set whole from the faces,
//! so its lines share one look: each row shaped (Arabic joining, Yoruba's tones over their dotted
//! letters, Devanagari's vowel signs) in its paragraph's direction, and each face embedded once
//! for the whole document as a subset of the glyphs used, with `/ToUnicode` so the text copies
//! and searches as typed. Before, the whole of Inter (400 KB) went into every such document, and
//! Arabic, Hebrew, Devanagari and Chinese were refused.

use std::cell::RefCell;

use pdfcraft_cos::{Dict, Document, ObjRef, Object};
use pdfcraft_fonts::unicode_text::{self, TextError, UnicodeWriter};
use pdfcraft_fonts::{helvetica_width, literal, win_ansi};

use crate::CreateError;

/// Line breaks, tabs and form feeds lay the text out; they are not drawn.
fn layout(c: char) -> bool {
    matches!(c, '\n' | '\r' | '\t' | '\u{c}')
}

/// The character the faces draw for `c`: a soft hyphen as a hyphen, as Helvetica draws it (the
/// faces draw nothing for it).
pub(crate) fn drawn_as(c: char) -> char {
    if c == '\u{ad}' { '-' } else { c }
}

/// Why the faces can't draw `text`: the line (1-based, lines split at `\n`) and character of the
/// first one none of them has, or a font file that can't be read; `None` when they draw it all.
pub(crate) fn first_missing(text: &str) -> Option<Missing> {
    let checker = UnicodeWriter::with_limit(unicode_text::faces(), &[], text.chars().count());
    text.split('\n').enumerate().find_map(|(i, line)| {
        let drawn: String = line.chars().filter(|c| !layout(*c)).map(drawn_as).collect();
        match checker.check(&drawn) {
            Err(TextError::Undrawable(c)) => Some(Missing::Char(i + 1, c)),
            Err(e) => Some(Missing::Font(e.message("the text"))),
            Ok(()) => None,
        }
    })
}

/// What [`first_missing`] found.
pub(crate) enum Missing {
    /// The line and the character none of the faces has.
    Char(usize, char),
    /// A font file that can't be read or used, as said.
    Font(String),
}

impl Missing {
    /// The refusal of the text.
    pub(crate) fn message(&self) -> String {
        match self {
            Missing::Char(line, c) => undrawable_message(*line, *c),
            Missing::Font(why) => why.clone(),
        }
    }
}

/// The refusal for text with `c` on `line`, which neither Helvetica nor the faces can draw.
fn undrawable_message(line: usize, c: char) -> String {
    let fonts = match unicode_text::installed() {
        Some(_) => "the fonts set up for other scripts can draw",
        None => "the bundled Inter face can draw",
    };
    let hint = match unicode_text::installed() {
        Some(_) => "",
        None => "; only Latin, Greek and Cyrillic letters can be written there for now",
    };
    format!("neither Helvetica nor {fonts} \"{}\" (U+{:04X}) in the text (line {line}){hint}", c.escape_debug(), u32::from(c))
}

/// The fonts a text document is set in.
pub(crate) enum TextFont {
    /// Standard Helvetica in WinAnsiEncoding: one object every page names `/F1`.
    Helvetica(ObjRef),
    /// The installed faces, shaped row by row; their subsets are written once every page is laid
    /// out ([`TextFont::fonts`]).
    Faces(RefCell<UnicodeWriter<'static>>),
}

impl TextFont {
    /// Standard Helvetica in WinAnsiEncoding, added to `doc`.
    pub(crate) fn helvetica(doc: &mut Document) -> Self {
        let mut font = Dict::new();
        font.set(b"Type".to_vec(), Object::name("Font"));
        font.set(b"Subtype".to_vec(), Object::name("Type1"));
        font.set(b"BaseFont".to_vec(), Object::name("Helvetica"));
        font.set(b"Encoding".to_vec(), Object::name("WinAnsiEncoding"));
        Self::Helvetica(doc.add(font))
    }

    /// The installed faces, for a text of `chars` characters (its length bounds the shaping).
    pub(crate) fn faces(chars: usize) -> Self {
        Self::Faces(RefCell::new(UnicodeWriter::with_limit(unicode_text::faces(), &[], chars)))
    }

    /// The advance of `s` at `size`; with the faces, as shaped in the direction `rtl` of its
    /// paragraph (characters they lack count as nothing: [`first_missing`] refused them before).
    pub(crate) fn width(&self, s: &str, rtl: bool, size: f64) -> f64 {
        match self {
            Self::Helvetica(_) => helvetica_width(s, size),
            Self::Faces(w) => w.borrow_mut().width_with(s, Some(rtl), size, &unicode_text::Spacing::default()),
        }
    }

    /// Helvetica: the string operand that shows `row`, written in WinAnsiEncoding (what it can't
    /// hold comes out as `?`, so its callers check first). The faces: the operators that draw `row`
    /// from (`x`, `y`) at `size` inside `BT … ET`, in its paragraph's direction `rtl`, a row that
    /// reads from the right ending at the right edge of `room` points.
    pub(crate) fn show(&self, row: &str, rtl: bool, size: f64, x: f64, y: f64, room: f64) -> Result<Vec<u8>, CreateError> {
        match self {
            Self::Helvetica(_) => Ok(literal(&win_ansi(row))),
            Self::Faces(w) => {
                let mut w = w.borrow_mut();
                let failed = |e: TextError| CreateError::Invalid(e.message("the text"));
                let line = w.shape_in(row, Some(rtl)).map_err(failed)?;
                let x = if rtl { x + (room - line.advance * size).max(0.0) } else { x };
                w.show(&line, size, x, y).map_err(failed)
            }
        }
    }

    /// The `/Font` resources every page names: `/F1` for Helvetica, or the faces' subsets, written
    /// into `doc` now that every row has been shown.
    pub(crate) fn fonts(self, doc: &mut Document) -> Result<Dict, CreateError> {
        let mut fonts = Dict::new();
        match self {
            Self::Helvetica(font) => fonts.set(b"F1".to_vec(), Object::Ref(font)),
            Self::Faces(w) => w.into_inner().embed(doc, &mut fonts).map_err(|e| CreateError::Invalid(e.message("the text")))?,
        }
        Ok(fonts)
    }
}
