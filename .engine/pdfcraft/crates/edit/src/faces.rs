//! Text the edit tools draw themselves beyond Western European (Add text, watermarks, headers and
//! footers): one rule for when it is drawn from the faces the program installed
//! ([`pdfcraft_fonts::unicode_text`], shaped and embedded as subsets with `/ToUnicode`), and one
//! wording for what can't be drawn at all.
//!
//! Text the standard fonts draw (WinAnsiEncoding) stays in them, exactly as before: no font is
//! embedded and nothing already drawn changes its look. Text with any other character is drawn
//! whole from the installed faces when they have all of it, so its lines share one look and a
//! Yoruba ẹ́ is shaped with its tone over the dot. Where they don't (Thai, which none of Hearth's
//! faces has), the tools keep their own way: the craft-fonts faces when the build has them,
//! else a refusal naming the character.

use pdfcraft_cos::{Dict, Document};
use pdfcraft_fonts::unicode_text::{self, ShapedLine, TextError, UnicodeWriter};

use crate::EditError;

/// Whether `texts` (every line a tool will draw, line breaks included) are drawn from the installed
/// faces: one of them has a character the standard fonts lack, and the faces have every
/// character of all of them, so they are drawn alike.
pub(crate) fn by_faces<'a>(texts: impl IntoIterator<Item = &'a str>) -> bool {
    let texts: Vec<&str> = texts.into_iter().collect();
    if !texts.iter().any(|t| t.chars().any(|c| !matches!(c, '\n' | '\r') && !pdfcraft_fonts::win_ansi_encodable(c))) {
        return false;
    }
    // A carriage return alone would be drawn (lines split at `\n`): refused as before.
    if texts.iter().any(|t| t.replace("\r\n", "\n").contains('\r')) {
        return false;
    }
    let checker = checker(&texts);
    texts.iter().all(|t| checker.check(t).is_ok())
}

/// The refusal of `texts`, of which the standard fonts can't draw `c`: with installed faces, the
/// first character none of them has either, in their wording ("none of the fonts set up for
/// other scripts has it"), naming `what`; without, `c` in the standard fonts' wording, as before.
pub(crate) fn refusal<'a>(c: char, texts: impl IntoIterator<Item = &'a str>, what: &str) -> EditError {
    if unicode_text::installed().is_none() {
        return crate::undrawable(c);
    }
    let texts: Vec<&str> = texts.into_iter().collect();
    let checker = checker(&texts);
    // A font file that can't be read is said as such, not as a missing letter.
    match texts.into_iter().find_map(|t| checker.check(t).err()) {
        Some(e @ (TextError::Font(_) | TextError::TooLong)) => EditError::Invalid(e.message(what)),
        Some(TextError::Undrawable(m)) => EditError::Invalid(TextError::Undrawable(m).message(what)),
        None => EditError::Invalid(TextError::Undrawable(c).message(what)),
    }
}

/// Whether the program installed faces ([`unicode_text::install`]).
pub(crate) fn installed() -> bool {
    unicode_text::installed().is_some()
}

/// A refusal of Thai the build has no Thai face for (`why`, the build's wording): with installed
/// faces, theirs instead, naming the first character of `texts` none of them has ([`refusal`]),
/// which says what is wrong without pointing at how PdfCraft was built.
pub(crate) fn thai_refusal<'a>(why: String, texts: impl IntoIterator<Item = &'a str>, what: &str) -> EditError {
    if !installed() {
        return EditError::Invalid(why);
    }
    let texts: Vec<&str> = texts.into_iter().collect();
    let first = texts.iter().flat_map(|t| t.chars()).find(|c| pdfcraft_fonts::shaped_text::is_thai(*c)).unwrap_or('\u{fffd}');
    refusal(first, texts, what)
}

/// A writer that checks `texts`: the tools' text is the person's own, bounded by its caller, so
/// its length is the limit rather than a signature's few thousand characters.
fn checker(texts: &[&str]) -> UnicodeWriter<'static> {
    UnicodeWriter::with_limit(unicode_text::faces(), &[], texts.iter().map(|t| t.chars().count()).sum())
}

/// The stroke operator that paints in the same colour as the fill operator `fill` ("r g b rg",
/// "g", "c m y k k"): the outline that thickens the faces for bold text ([`BOLD_STROKE`]).
pub(crate) fn stroke_twin(fill: &str) -> String {
    match fill.rsplit_once(' ') {
        Some((values, op)) => format!("{values} {}", op.to_ascii_uppercase()),
        None => fill.to_ascii_uppercase(),
    }
}

/// How far bold text is thickened, as a fraction of its size: the installed faces are one
/// weight, so bold is drawn filled and outlined (text rendering mode 2) with a line this wide,
/// as word processors embolden a face that has no bold.
pub(crate) const BOLD_STROKE: f64 = 0.03;

/// The slant of italic text drawn from the installed faces (they are upright): 12°, the angle of
/// Helvetica-Oblique, which the standard fonts use for italic.
pub(crate) const ITALIC_SLANT: f64 = 0.2126;

/// Text drawn from the installed faces on several pages at once (a watermark, a header and
/// footer): one writer, so each face is embedded once for all of them, its fonts named apart from
/// every selected page's own. Lines are shown as each page is drawn; [`PageText::finish`] then
/// embeds the fonts and adds them to those pages' resources (a page's content may name a font
/// before its resources hold it: they are read when the page is drawn).
pub(crate) struct PageText {
    writer: UnicodeWriter<'static>,
}

impl PageText {
    /// A writer for `pages` of `all`, whose text adds up to at most `limit` characters.
    pub(crate) fn new(doc: &Document, all: &[pdfcraft_model::Page], pages: &[usize], limit: usize) -> Self {
        let mut taken: Vec<String> = Vec::new();
        for page in pages.iter().filter_map(|&i| all.get(i)) {
            for (name, _) in crate::place::page_fonts(doc, page).iter() {
                let name = String::from_utf8_lossy(name).into_owned();
                if !taken.contains(&name) {
                    taken.push(name);
                }
            }
        }
        let taken: Vec<&str> = taken.iter().map(String::as_str).collect();
        PageText { writer: UnicodeWriter::with_limit(unicode_text::faces(), &taken, limit) }
    }

    /// `line` shaped in its own direction, for its width ([`ShapedLine::advance`] ems).
    pub(crate) fn shape(&mut self, line: &str) -> Result<ShapedLine, EditError> {
        self.writer.shape(line).map_err(|e| EditError::Invalid(e.message("the text")))
    }

    /// The operators drawing `line` from (`x`, `y`) at `size` inside `BT … ET`; the fill colour is
    /// the caller's.
    pub(crate) fn show(&mut self, out: &mut Vec<u8>, line: &ShapedLine, size: f64, x: f64, y: f64) -> Result<(), EditError> {
        out.extend(self.writer.show(line, size, x, y).map_err(|e| EditError::Invalid(e.message("the text")))?);
        Ok(())
    }

    /// A page is drawn: forget its shaped lines (a header's differ on every page), keeping the
    /// codes the fonts are built from.
    pub(crate) fn page_done(&mut self) {
        self.writer.forget_lines();
    }

    /// Embed the fonts shown and add them to `pages`' own resources.
    pub(crate) fn finish(self, doc: &mut Document, pages: &[usize]) -> Result<(), EditError> {
        if !self.writer.used() {
            return Ok(());
        }
        let mut fonts = Dict::new();
        self.writer.embed(doc, &mut fonts).map_err(|e| EditError::Invalid(e.message("the text")))?;
        let all = crate::page_list(doc);
        for page in pages.iter().filter_map(|&i| all.get(i)) {
            crate::place::add_page_fonts(doc, page, &fonts)?;
        }
        Ok(())
    }
}

/// The installed faces' font names (`/PCU…`, [`PageText`] and Add text) that content stream `o`
/// shows text with, each once. Its decode is bounded as an added item's is.
pub(crate) fn unicode_fonts_in(doc: &Document, o: &pdfcraft_cos::Object) -> std::collections::BTreeSet<Vec<u8>> {
    let pdfcraft_cos::Object::Stream(s) = &*doc.resolve(o) else { return Default::default() };
    let limit = pdfcraft_cos::MAX_PAGE_DECODED.max(s.raw.len().saturating_mul(16));
    let Ok(data) = s.decoded_within(limit) else { return Default::default() };
    data.split(u8::is_ascii_whitespace).filter_map(|w| w.strip_prefix(b"/")).filter(|w| w.starts_with(b"PCU")).map(<[u8]>::to_vec).collect()
}
