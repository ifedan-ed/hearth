//! Text in any script a set of font files covers, written into a generated appearance (a visible
//! signature's name and details) as embedded font subsets.
//!
//! The standard fonts draw only Western European text (WinAnsiEncoding), so a signer named
//! محمد, 王芳 or Adéṣọlá Ọlọ́rùn could not sign visibly. Here a line of text is:
//!
//! 1. split into directional runs (UAX #9, `unicode-bidi`), in the order they are drawn;
//! 2. split into grapheme clusters (UAX #29), each given the first face of the [`FaceSet`] that has
//!    every character of it; a cluster without a letter (a space, a digit, a comma) stays in the
//!    face before it when that face has it, so a run of one script is shaped as one;
//! 3. shaped per face run with HarfRust: Arabic joining and ligatures, marks placed on their
//!    letters (Yoruba's ẹ́ is ẹ with an acute above, both positioned by the face), mirrored
//!    brackets in right-to-left runs;
//! 4. written as `TJ` arrays in a Type 0 font per face: a CIDFontType2 (TrueType outlines) or
//!    CIDFontType0 (CFF, as Noto Sans CJK) subset holding only the glyphs used, with a `/ToUnicode`
//!    map that gives each glyph the characters it stands for, so copying and searching the
//!    signature return the name as typed.
//!
//! Codes are handed out per distinct (glyph, characters) pair, so a glyph that stands for different
//! text in two places (a ligature, a shared form) still copies correctly. A cluster drawn with
//! several glyphs gives its characters to the first and nothing to the rest, and a grapheme
//! cluster drawn out of typing order (Devanagari's कि) hands its characters to its glyphs in
//! drawing order.
//!
//! The faces are font files given by the program at start ([`install`]): hearth-pdf reads them from
//! the folder its caller names. They are read only when a character needs them, and each file is
//! read once per process (a process signs one job and exits).
//!
//! The same writer serves every place PdfCraft draws text of its own beyond Western European: a
//! visible signature, a form field's value, Add text, watermarks, headers and footers, a
//! redaction's overlay text and a new PDF from text. Those that lay out paragraphs (Add text) ask
//! for letter and word spacing and a slant through [`Spacing`]; a new PDF from text, which may be
//! long, takes a larger bound with [`UnicodeWriter::with_limit`].

use std::collections::HashMap;
use std::ops::Range;
use std::path::PathBuf;
use std::sync::OnceLock;

use harfrust::{BufferClusterLevel, Direction, ShapeOptions, ShaperData, UnicodeBuffer};
use pdfcraft_cos::{Dict, Document, Object, Stream};
use skrifa::instance::{LocationRef, Size};
use skrifa::raw::TableProvider;
use skrifa::{FontRef, GlyphId, MetadataProvider};
use unicode_bidi::{BidiClass, Level, ParagraphBidiInfo};
use unicode_segmentation::UnicodeSegmentation;

use craft_pdf::fonts::wire::{
    CidMapping, FontDescriptorSpec, build_cid_encoding_cmap, build_cid_font_dict, build_font_descriptor, build_to_unicode_cmap, build_type0_font_dict,
};

/// Most characters one appearance shapes in all: a name, a reason and a location are short;
/// this bounds the work a hostile name can cause (each line is shaped once, then cached).
pub const MAX_CHARS: usize = 4096;

/// Most distinct (glyph, text) codes one face gets: two-byte codes, 0 left out.
const MAX_CODES: usize = 65_534;

/// Font files larger than this are refused (Noto Sans CJK, the largest expected, is 16 MiB).
const MAX_FONT_BYTES: u64 = 32 << 20;

/// Why text can't be written.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum TextError {
    /// No face of the set has this character (or the program installed no faces).
    Undrawable(char),
    /// A font file the text needs could not be read or is not a usable font.
    Font(String),
    /// More than [`MAX_CHARS`] characters.
    TooLong,
}

impl TextError {
    /// The message for text in `what` ("the signer's name of the visible signature").
    pub fn message(&self, what: &str) -> String {
        match self {
            TextError::Undrawable(c) => {
                let fonts = match installed() {
                    Some(set) if !set.is_empty() => "none of the fonts set up for other scripts has it",
                    Some(_) => "no fonts are set up for it",
                    None => "only the bundled Inter face (Latin, Greek and Cyrillic) is set up",
                };
                format!("\"{}\" (U+{:04X}) in {what} can't be drawn: {fonts}", c.escape_debug(), u32::from(*c))
            }
            TextError::Font(e) => format!("{what} can't be drawn: {e}"),
            TextError::TooLong => format!("{what} is too long to draw (more than {MAX_CHARS} characters)"),
        }
    }
}

/// One font file of a [`FaceSet`], read on first use.
struct Slot {
    /// Where the bytes come from.
    source: Source,
    loaded: OnceLock<Result<Face, String>>,
}

enum Source {
    Path(PathBuf),
    Static(&'static str, &'static [u8]),
}

/// A parsed face. The bytes live for the rest of the process (see [`Slot::face`]).
struct Face {
    font: FontRef<'static>,
    shaper: ShaperData,
    bytes: &'static [u8],
    /// The PostScript name (letters, digits and hyphens only), for `/BaseFont`.
    name: String,
    family: String,
    upem: f64,
    cff: bool,
}

impl Slot {
    /// The face, read and checked the first time it is asked for. The bytes are leaked on
    /// purpose: a face is read at most once per process and lives as long as it, and HarfRust's
    /// `FontRef` borrows them.
    fn face(&self) -> Result<&Face, String> {
        self.loaded
            .get_or_init(|| {
                let (label, bytes): (String, &'static [u8]) = match &self.source {
                    Source::Static(label, bytes) => ((*label).to_string(), bytes),
                    Source::Path(path) => {
                        let label = path.display().to_string();
                        let size = std::fs::metadata(path).map_err(|e| format!("the font {label} can't be read: {e}"))?.len();
                        if size > MAX_FONT_BYTES {
                            return Err(format!("the font {label} is larger than {} MiB", MAX_FONT_BYTES >> 20));
                        }
                        let data = std::fs::read(path).map_err(|e| format!("the font {label} can't be read: {e}"))?;
                        (label, Box::leak(data.into_boxed_slice()))
                    }
                };
                Face::parse(bytes).map_err(|e| format!("the font {label} is not usable: {e}"))
            })
            .as_ref()
            .map_err(Clone::clone)
    }
}

impl Face {
    fn parse(bytes: &'static [u8]) -> Result<Face, String> {
        let font = FontRef::new(bytes).map_err(|_| "not a single TrueType or OpenType font".to_string())?;
        let cff = font.glyf().is_err();
        if (cff && font.cff().is_err()) || font.head().is_err() || font.hhea().is_err() || font.hmtx().is_err() || font.maxp().is_err() {
            return Err("no TrueType or CFF outlines and metrics".into());
        }
        // A face that forbids embedding (OS/2 fsType restricted licence) is never written into a PDF.
        if font.os2().is_ok_and(|t| t.fs_type() & 0x0002 != 0) {
            return Err("its licence forbids embedding it".into());
        }
        let upem = f64::from(font.head().map_err(|e| e.to_string())?.units_per_em());
        if upem < 16.0 {
            return Err("bad units per em".into());
        }
        let (family, postscript) = names(&font);
        let name: String = postscript.chars().filter(|c| c.is_ascii_alphanumeric() || *c == '-').take(60).collect();
        let shaper = ShaperData::new(&font);
        Ok(Face { font, shaper, bytes, name: if name.is_empty() { "Font".into() } else { name }, family, upem, cff })
    }

    /// Whether the face has a glyph for `c`.
    fn has(&self, c: char) -> bool {
        self.font.charmap().map(c).is_some_and(|g| g.to_u32() != 0)
    }

    /// The glyph's advance in the font's own metrics, per 1000 units of the em: the width a PDF
    /// viewer advances by after drawing it.
    fn width(&self, gid: u16) -> f64 {
        let advances = self.font.glyph_metrics(Size::unscaled(), LocationRef::default());
        f64::from(advances.advance_width(GlyphId::new(u32::from(gid))).unwrap_or(0.0)) * 1000.0 / self.upem
    }
}

/// An ordered list of fonts: each grapheme is drawn from the first that has all of it.
pub struct FaceSet {
    slots: Vec<Slot>,
}

impl FaceSet {
    /// Faces from font files, in the order they are tried. Nothing is read until text needs it.
    pub fn from_paths(paths: impl IntoIterator<Item = PathBuf>) -> FaceSet {
        FaceSet { slots: paths.into_iter().map(|p| Slot { source: Source::Path(p), loaded: OnceLock::new() }).collect() }
    }

    /// Faces from bytes compiled into the program (tests, or a program that ships its fonts).
    pub fn from_static(faces: impl IntoIterator<Item = (&'static str, &'static [u8])>) -> FaceSet {
        FaceSet { slots: faces.into_iter().map(|(l, b)| Slot { source: Source::Static(l, b), loaded: OnceLock::new() }).collect() }
    }

    pub fn is_empty(&self) -> bool {
        self.slots.is_empty()
    }

    /// The first face that has every character of `g` that draws something.
    /// A file that can't be read stops the search with its error only when no earlier face had
    /// the grapheme, so a broken CJK file never blocks a Latin name.
    fn face_for(&self, g: &str) -> Result<usize, TextError> {
        for (i, slot) in self.slots.iter().enumerate() {
            let face = slot.face().map_err(TextError::Font)?;
            if g.chars().all(|c| ignorable(c) || face.has(c)) {
                return Ok(i);
            }
        }
        Err(TextError::Undrawable(g.chars().find(|c| !ignorable(*c)).unwrap_or('\u{fffd}')))
    }

    /// Every character of `text` no face can draw, each once, in the order they come: what to tell
    /// the person who typed it. Line breaks and characters that draw nothing are not counted.
    pub fn missing(&self, text: &str) -> String {
        let mut out = String::new();
        for g in text.graphemes(true).filter(|g| !g.chars().all(|c| matches!(c, '\n' | '\r') || ignorable(c))) {
            if self.face_for(g).is_ok() {
                continue;
            }
            let alone = |c: char| ignorable(c) || self.face_for(c.encode_utf8(&mut [0; 4])).is_ok();
            // A letter and a mark that no one face has together: both are named.
            let all = g.chars().all(alone);
            for c in g.chars().filter(|c| !ignorable(*c) && (all || !alone(*c))) {
                if !out.contains(c) {
                    out.push(c);
                }
            }
        }
        out
    }

    fn face(&self, i: usize) -> Result<&Face, TextError> {
        self.slots.get(i).ok_or_else(|| TextError::Font("no such face".into()))?.face().map_err(TextError::Font)
    }
}

static INSTALLED: OnceLock<FaceSet> = OnceLock::new();

/// Make `set` the faces generated appearances draw non-Western text with, for the rest of the
/// process. The first call wins (false after that). Without a call, [`faces`] is the bundled Inter.
pub fn install(set: FaceSet) -> bool {
    INSTALLED.set(set).is_ok()
}

/// Whether `text` reads from the right: its first strong character is right to left (UAX #9,
/// rules P2 and P3).
pub fn right_to_left(text: &str) -> bool {
    unicode_bidi::get_base_direction(text) == unicode_bidi::Direction::Rtl
}

/// The grapheme clusters of `text` (UAX #29): a letter with its marks, an emoji sequence. For
/// layouts that place text unit by unit (a comb field's cells).
pub fn clusters(text: &str) -> impl Iterator<Item = &str> {
    text.graphemes(true)
}

/// The grapheme clusters of `text` in the order they are drawn from the left (UAX #9 with the
/// direction `rtl`, or `text`'s own): for layouts that place clusters one by one, as a comb
/// field's cells, so the digits of "لاغوس 2026" still read 2026.
pub fn visual_clusters(text: &str, rtl: Option<bool>) -> Vec<&str> {
    let rtl = rtl.unwrap_or_else(|| right_to_left(text));
    if text.is_empty() {
        return Vec::new();
    }
    let bidi = ParagraphBidiInfo::new(text, Some(if rtl { Level::rtl() } else { Level::ltr() }));
    let (levels, runs) = bidi.visual_runs(0..text.len());
    let mut out = Vec::new();
    for run in runs {
        let mut part: Vec<&str> = text.get(run.clone()).unwrap_or_default().graphemes(true).collect();
        if levels.get(run.start).is_some_and(Level::is_rtl) {
            part.reverse();
        }
        out.extend(part);
    }
    out
}

/// The faces [`install`] set, if any.
pub fn installed() -> Option<&'static FaceSet> {
    INSTALLED.get()
}

/// The faces to draw with: those [`install`] set, else PdfCraft's bundled Inter alone (Latin,
/// Greek and Cyrillic, what generated appearances could always draw).
pub fn faces() -> &'static FaceSet {
    static BUNDLED: OnceLock<FaceSet> = OnceLock::new();
    installed().unwrap_or_else(|| BUNDLED.get_or_init(|| FaceSet::from_static([("Inter", crate::INTER_REGULAR)])))
}

/// The face's family and PostScript names from its name table (English first), "Font" when it has
/// none. Read here rather than through [`crate::embedding::names`], whose checks refuse a variable
/// face such as Noto Emoji; this module writes such a face at its default instance.
fn names(font: &FontRef) -> (String, String) {
    use skrifa::string::StringId;
    let name = |id| {
        font.localized_strings(id)
            .find(|s| s.language() == Some("en"))
            .or_else(|| font.localized_strings(id).next())
            .map(|s| s.to_string())
            .filter(|s| !s.is_empty() && s.len() <= 128)
    };
    let family = name(StringId::FAMILY_NAME).unwrap_or_else(|| "Font".into());
    let postscript = name(StringId::POSTSCRIPT_NAME).unwrap_or_else(|| family.replace(' ', ""));
    (family, postscript)
}

/// Characters that draw nothing themselves and only steer: joiners, direction marks and
/// isolates, variation selectors, tag characters, the byte order mark. A face need not have them.
fn ignorable(c: char) -> bool {
    matches!(u32::from(c),
        0x00AD | 0x034F | 0x061C | 0x180B..=0x180F | 0x200B..=0x200F | 0x202A..=0x202E | 0x2060..=0x206F
        | 0xFE00..=0xFE0F | 0xFEFF | 0xE0000..=0xE0FFF)
}

/// One glyph placed on a line. Positions are in ems from the line's start (multiply by the size).
#[derive(Clone, Debug)]
struct Placed {
    face: usize,
    gid: u16,
    /// The characters it stands for, in drawing order (several letters of a right-to-left
    /// ligature are reversed); empty for the second and later glyphs of one cluster.
    text: String,
    x: f64,
    y: f64,
    /// Where its grapheme cluster starts in the line (bytes), and whether that cluster is a
    /// space: letter and word spacing go between clusters, never between a letter and its marks.
    grapheme: usize,
    space: bool,
    /// Whether it is in a right-to-left run (UAX #9): such glyphs are never in a marked span.
    rtl: bool,
}

/// Extra room and a slant for [`UnicodeWriter::show_with`], as the text state's character and
/// word spacing (`Tc`, `Tw`) and an oblique face would give them. They can't be the operators
/// themselves: `Tc` is added after every glyph, a mark placed over its letter included, and `Tw`
/// only to the one-byte code 32, which a Type 0 font never shows (ISO 32000-2 §9.3.3).
#[derive(Clone, Copy, Debug, Default, PartialEq)]
pub struct Spacing {
    /// Points added after each grapheme cluster (a letter with its marks, an emoji sequence).
    pub letter: f64,
    /// Points added after each space, on top of `letter` (justified rows).
    pub word: f64,
    /// The text leans right by this much per unit of height (0.2126 is 12°, Helvetica-Oblique's).
    pub slant: f64,
}

/// A line shaped and laid out, left to right as it is drawn.
#[derive(Clone, Debug)]
pub struct ShapedLine {
    glyphs: Vec<Placed>,
    /// Its advance, in ems.
    pub advance: f64,
    /// Whether the line's base direction is right to left (it reads from the right edge).
    pub rtl: bool,
    /// The line as typed, for `/ActualText`.
    text: String,
}

impl ShapedLine {
    /// The line's width at `size` points with `spacing` (its slant aside): the shaped advance,
    /// plus the letter spacing after each grapheme cluster and the word spacing after each space.
    pub fn width(&self, size: f64, spacing: &Spacing) -> f64 {
        let clusters = self.text.graphemes(true).count() as f64;
        let spaces = self.text.graphemes(true).filter(|g| *g == " ").count() as f64;
        self.advance * size + spacing.letter * clusters + spacing.word * spaces
    }
}

/// A run of a left-to-right line's glyphs marked with its text as typed: `glyphs` (indices into
/// the line's glyphs) and the `text` (bytes of the line) they stand for.
struct ActualSpan {
    glyphs: Range<usize>,
    text: Range<usize>,
}

/// The marked spans of `line`: its glyphs in left-to-right runs, outside clusters that have
/// characters past U+FFFF, in runs. A line with neither right-to-left text nor such a cluster is
/// one span of its whole text (direction marks and joiners that draw nothing included), as
/// before; an empty line, one empty span. In a line with right-to-left text only its
/// left-to-right runs are marked, each on its own: without, poppler set a Yoruba word's tones
/// apart from their letters beside an Arabic word (measured on "سري Ọ̀rọ̀"); the right-to-left
/// runs copy through /ToUnicode (see `show_with`).
fn actual_spans(line: &ShapedLine) -> Vec<ActualSpan> {
    let astral: std::collections::HashSet<usize> =
        line.text.grapheme_indices(true).filter(|(_, g)| g.chars().any(|c| u32::from(c) > 0xFFFF)).map(|(at, _)| at).collect();
    let rtl = line.text.chars().any(|c| matches!(unicode_bidi::bidi_class(c), BidiClass::R | BidiClass::AL));
    if astral.is_empty() && !rtl {
        return vec![ActualSpan { glyphs: 0..line.glyphs.len(), text: 0..line.text.len() }];
    }
    let ends: HashMap<usize, usize> = line.text.grapheme_indices(true).map(|(at, g)| (at, at + g.len())).collect();
    let mut spans: Vec<ActualSpan> = Vec::new();
    let mut current: Option<ActualSpan> = None;
    for (i, g) in line.glyphs.iter().enumerate() {
        if g.rtl || astral.contains(&g.grapheme) {
            spans.extend(current.take());
            continue;
        }
        let end = ends.get(&g.grapheme).copied().unwrap_or(g.grapheme);
        match current.as_mut() {
            Some(span) => {
                span.glyphs.end = i + 1;
                span.text.end = span.text.end.max(end);
            }
            None => current = Some(ActualSpan { glyphs: i..i + 1, text: g.grapheme..end }),
        }
    }
    spans.extend(current);
    spans
}

/// The codes one face hands out, and the glyphs they stand for.
#[derive(Default)]
struct Codes {
    by_key: HashMap<(u16, String), u16>,
    /// (glyph, text) by code - 1.
    list: Vec<(u16, String)>,
}

/// Writes lines of text into one appearance stream: shape and measure them, show them, then
/// [`UnicodeWriter::embed`] the fonts they used into the appearance's `/Font` resources.
pub struct UnicodeWriter<'a> {
    set: &'a FaceSet,
    cache: HashMap<(String, Option<bool>), ShapedLine>,
    chars: usize,
    /// The most characters one line may have; four times as many may be shaped in all (measuring
    /// words while wrapping shapes the text about twice).
    limit: usize,
    codes: HashMap<usize, Codes>,
    /// The resource name of each face's font, decided on first use.
    tags: HashMap<usize, String>,
    /// Names already taken in the resources the fonts go into.
    taken: Vec<String>,
    /// A cluster no face has is drawn as `?` instead of refused ([`Self::standing_in`]).
    stand_in: bool,
}

impl<'a> UnicodeWriter<'a> {
    /// A writer drawing from `set`; `taken` are resource names already in the `/Font` dictionary.
    pub fn new(set: &'a FaceSet, taken: &[&str]) -> Self {
        Self::with_limit(set, taken, MAX_CHARS)
    }

    /// [`Self::new`] for text longer than an appearance's: a new PDF from text, whose own length
    /// (already bounded by its caller) is the `limit`, at least [`MAX_CHARS`].
    pub fn with_limit(set: &'a FaceSet, taken: &[&str], limit: usize) -> Self {
        UnicodeWriter {
            set,
            cache: HashMap::new(),
            chars: 0,
            limit: limit.max(MAX_CHARS),
            codes: HashMap::new(),
            tags: HashMap::new(),
            taken: taken.iter().map(|s| s.to_string()).collect(),
            stand_in: false,
        }
    }

    /// The writer drawing `?` for each grapheme cluster no face has, instead of refusing the line:
    /// for text already stored (a form field's value, a text box), whose other letters must not be
    /// lost with it. The `?` still copies as what was typed. [`FaceSet::missing`] says which
    /// letters those are, for the caller to report.
    pub fn standing_in(mut self) -> Self {
        self.stand_in = true;
        self
    }

    /// Check that every character of `text` can be drawn, without laying anything out: the first
    /// one no face has, or the font error that stopped the search.
    pub fn check(&self, text: &str) -> Result<(), TextError> {
        if text.chars().count() > self.limit {
            return Err(TextError::TooLong);
        }
        for g in text.graphemes(true) {
            if !g.chars().all(|c| matches!(c, '\n' | '\r') || ignorable(c)) {
                self.set.face_for(g)?;
            }
        }
        Ok(())
    }

    /// `line` (no line breaks) shaped and laid out, in the direction its first strong character
    /// gives; cached, so measuring while wrapping and drawing afterwards shape it once.
    pub fn shape(&mut self, line: &str) -> Result<ShapedLine, TextError> {
        self.shape_in(line, None)
    }

    /// [`Self::shape`] with the paragraph's direction (`Some(true)`: right to left) when `line` is
    /// one row of a wrapped paragraph: a row of digits under an Arabic name still reads from the
    /// right and is set against the right edge.
    pub fn shape_in(&mut self, line: &str, rtl: Option<bool>) -> Result<ShapedLine, TextError> {
        if let Some(s) = self.cache.get(&(line.to_string(), rtl)) {
            return Ok(s.clone());
        }
        self.chars = self.chars.saturating_add(line.chars().count());
        if self.chars > self.limit.saturating_mul(4) || line.chars().count() > self.limit {
            return Err(TextError::TooLong);
        }
        let shaped = shape_line(self.set, line, rtl, self.stand_in)?;
        self.cache.insert((line.to_string(), rtl), shaped.clone());
        Ok(shaped)
    }

    /// Forget the lines shaped so far (the codes and fonts stay): for a writer that draws many
    /// pages whose lines differ (a header's page numbers), so its memory stays one page's.
    pub fn forget_lines(&mut self) {
        self.cache.clear();
    }

    /// The advance of `line` at `size` points (0 when it can't be shaped: [`Self::check`] first).
    pub fn width(&mut self, line: &str, size: f64) -> f64 {
        self.shape(line).map(|l| l.advance * size).unwrap_or(0.0)
    }

    /// [`Self::width`] with `spacing` ([`ShapedLine::width`]), in the paragraph's direction `rtl`.
    pub fn width_with(&mut self, line: &str, rtl: Option<bool>, size: f64, spacing: &Spacing) -> f64 {
        self.shape_in(line, rtl).map(|l| l.width(size, spacing)).unwrap_or(0.0)
    }

    /// Content operators drawing `line` at `size` points with its start at (`x`, `y`) in the
    /// current text object (`BT` … `ET` are the caller's). The fill colour is the caller's.
    pub fn show(&mut self, line: &ShapedLine, size: f64, x: f64, y: f64) -> Result<Vec<u8>, TextError> {
        self.show_with(line, size, x, y, &Spacing::default())
    }

    /// [`Self::show`] with letter and word spacing and a slant ([`Spacing`]): the spacing moves
    /// each grapheme cluster after the first by what the clusters before it added, the slant
    /// shears the text matrix. The row takes [`ShapedLine::width`], which counts the spacing after
    /// the last cluster too, as `Tc` does.
    pub fn show_with(&mut self, line: &ShapedLine, size: f64, x: f64, y: f64, spacing: &Spacing) -> Result<Vec<u8>, TextError> {
        // A left-to-right line is marked with its text as typed (/ActualText, ISO 32000-2
        // §14.9.4): readers that honour it (poppler, PDFium) copy an Indic vowel drawn before its
        // consonant in typing order, and a mark placed over its letter without a gap read as a
        // space. Right-to-left runs are not: poppler and PDFium put such text in reading order
        // themselves, and reversed the already logical /ActualText (measured on محمد); their
        // glyphs, one per Arabic letter in IBM Plex Sans Arabic, carry the text through
        // /ToUnicode. The left-to-right runs of such a line are marked each on its own. Clusters with characters past U+FFFF (emoji) are left out of the
        // marked spans: PDFium drops such characters from an /ActualText (measured: "Done 😀"
        // copied as "Done "), and reads them from /ToUnicode.
        let mut out = Vec::new();
        let spans = actual_spans(line);
        // The span each glyph opens (its index into `spans`), and where marked spans end.
        let mut opens: HashMap<usize, usize> = HashMap::new();
        let mut closes = std::collections::HashSet::new();
        for (k, span) in spans.iter().enumerate() {
            opens.insert(span.glyphs.start, k);
            closes.insert(span.glyphs.end);
        }
        let open_span = |out: &mut Vec<u8>, k: usize| {
            if let Some(span) = spans.get(k) {
                let text = line.text.get(span.text.clone()).unwrap_or_default();
                let hex: String = text.encode_utf16().map(|u| format!("{u:04X}")).collect();
                out.extend(format!("/Span <</ActualText <FEFF{hex}>>> BDC\n").bytes());
            }
        };
        // A line that starts with a marked span opens it before its matrix, as it always did.
        let mut marked = false;
        if let Some(&k) = opens.get(&0) {
            open_span(&mut out, k);
            marked = true;
        }
        out.extend(format!("1 0 {} 1 {} {} Tm\n", num(spacing.slant), num(x), num(y)).bytes());
        // Where a viewer's pen is (ems from the line's start), the face and rise in force.
        let mut pen = 0.0;
        let mut face = None;
        let mut rise = 0.0;
        let mut open = false;
        // The spacing added so far (ems), and the cluster it was last added after. The clusters
        // are met in drawing order, which reverses in a right-to-left run: spacing goes between
        // them all the same, as it widens the row evenly.
        let spaced = spacing.letter != 0.0 || spacing.word != 0.0;
        let mut extra = 0.0;
        let mut previous: Option<(usize, bool)> = None;
        for (i, g) in line.glyphs.iter().enumerate() {
            // A marked span ends or starts here: outside any TJ array.
            if i > 0 && (closes.contains(&i) || opens.contains_key(&i)) {
                if open {
                    out.extend_from_slice(b"] TJ\n");
                    open = false;
                }
                if marked && closes.contains(&i) {
                    out.extend_from_slice(b"EMC\n");
                    marked = false;
                }
                if let Some(&k) = opens.get(&i) {
                    open_span(&mut out, k);
                    marked = true;
                }
            }
            if spaced && size > 0.0 {
                if let Some((cluster, space)) = previous
                    && cluster != g.grapheme
                {
                    extra += (spacing.letter + if space { spacing.word } else { 0.0 }) / size;
                }
                previous = Some((g.grapheme, g.space));
            }
            let gx = g.x + extra;
            if face != Some(g.face) || (g.y - rise).abs() > 1e-6 {
                if open {
                    out.extend_from_slice(b"] TJ\n");
                    open = false;
                }
                if face != Some(g.face) {
                    let tag = self.tag(g.face);
                    out.extend(format!("/{tag} {} Tf\n", num(size)).bytes());
                    face = Some(g.face);
                }
                if (g.y - rise).abs() > 1e-6 {
                    out.extend(format!("{} Ts\n", num(g.y * size)).bytes());
                    rise = g.y;
                }
            }
            if !open {
                out.push(b'[');
                open = true;
            }
            // A TJ number moves the pen left by n/1000 of the size: bring it to the glyph's origin.
            let shift = (pen - gx) * 1000.0;
            if shift.abs() > 0.05 {
                out.extend(format!("{} ", num(shift)).bytes());
            }
            let code = self.code(g.face, g.gid, &g.text)?;
            out.extend(format!("<{code:04X}>").bytes());
            pen = gx + self.set.face(g.face)?.width(g.gid) / 1000.0;
        }
        if open {
            out.extend_from_slice(b"] TJ\n");
        }
        if rise != 0.0 {
            out.extend_from_slice(b"0 Ts\n");
        }
        if marked {
            out.extend_from_slice(b"EMC\n");
        }
        Ok(out)
    }

    /// The resource name of face `i`'s font.
    fn tag(&mut self, i: usize) -> String {
        if let Some(t) = self.tags.get(&i) {
            return t.clone();
        }
        let mut n = self.tags.len();
        let tag = loop {
            let t = format!("PCU{n}");
            if !self.taken.contains(&t) {
                break t;
            }
            n += 1;
        };
        self.taken.push(tag.clone());
        self.tags.insert(i, tag.clone());
        tag
    }

    fn code(&mut self, face: usize, gid: u16, text: &str) -> Result<u16, TextError> {
        let codes = self.codes.entry(face).or_default();
        if let Some(c) = codes.by_key.get(&(gid, text.to_string())) {
            return Ok(*c);
        }
        if codes.list.len() >= MAX_CODES {
            return Err(TextError::TooLong);
        }
        codes.list.push((gid, text.to_string()));
        let code = u16::try_from(codes.list.len()).map_err(|_| TextError::TooLong)?;
        codes.by_key.insert((gid, text.to_string()), code);
        Ok(code)
    }

    /// Whether anything was shown (and so needs [`Self::embed`]).
    pub fn used(&self) -> bool {
        !self.codes.is_empty()
    }

    /// Write each face shown into `doc` as a Type 0 font of only the glyphs used, under its tag in
    /// `fonts`.
    pub fn embed(self, doc: &mut Document, fonts: &mut Dict) -> Result<(), TextError> {
        let mut faces: Vec<_> = self.codes.into_iter().collect();
        faces.sort_by_key(|(i, _)| *i);
        for (i, codes) in faces {
            let face = self.set.face(i)?;
            let tag = self.tags.get(&i).cloned().ok_or_else(|| TextError::Font("a face without a tag".into()))?;
            let font = embed_subset(doc, face, &codes).map_err(|e| TextError::Font(format!("{}: {e}", face.family)))?;
            fonts.set(tag.into_bytes(), font);
        }
        Ok(())
    }

    /// [`Self::embed`] for an appearance that is not in a document yet (a form field's, drawn from
    /// `&Document`): the fonts go into `fonts` as direct objects, their streams nested, for
    /// [`crate::shaped_text::store_streams`] to move into the document with the appearance.
    pub fn embed_direct(self, fonts: &mut Dict) -> Result<(), TextError> {
        let mut scratch = Document::new_empty();
        let mut built = Dict::new();
        self.embed(&mut scratch, &mut built)?;
        for (name, font) in built.iter() {
            fonts.set(name.clone(), inline(&scratch, font, 0));
        }
        Ok(())
    }
}

/// Move fonts that [`UnicodeWriter::embed_direct`] wrote as direct objects into `doc`, each as an
/// object of its own (its streams too), and return them by reference: for fonts built before the
/// document may change (a redaction's overlay text is laid out before anything is removed) and
/// then shared by every page that shows them.
pub fn store_fonts(doc: &mut Document, fonts: &Dict) -> Dict {
    let mut out = Dict::new();
    for (name, font) in fonts.iter() {
        let mut holder = Dict::new();
        holder.set(b"F".to_vec(), font.clone());
        crate::shaped_text::store_streams(doc, &mut holder);
        let stored = match holder.get(b"F").cloned() {
            Some(Object::Ref(r)) => Object::Ref(r),
            Some(other) => Object::Ref(doc.add(other)),
            None => continue,
        };
        out.set(name.clone(), stored);
    }
    out
}

/// `o` with every reference into `doc` replaced by the object it names, so it can move into
/// another document whole. The fonts built here nest about a dozen levels (Type 0 font,
/// descendants, CID font, descriptor, program stream, its dictionary's entries); the bound only
/// guards against a cycle, which they never have.
fn inline(doc: &Document, o: &Object, depth: usize) -> Object {
    if depth > 64 {
        return Object::Null;
    }
    match o {
        Object::Ref(_) => inline(doc, doc.resolve(o).as_ref(), depth + 1),
        Object::Dict(d) => Object::Dict(inline_dict(doc, d, depth)),
        Object::Array(a) => Object::Array(a.iter().map(|x| inline(doc, x, depth + 1)).collect()),
        Object::Stream(st) => {
            let mut st = st.clone();
            st.dict = inline_dict(doc, &st.dict, depth);
            Object::Stream(st)
        }
        other => other.clone(),
    }
}

fn inline_dict(doc: &Document, d: &Dict, depth: usize) -> Dict {
    let mut out = Dict::new();
    for (k, v) in d.iter() {
        out.set(k.clone(), inline(doc, v, depth + 1));
    }
    out
}

/// Lay out one line: directional runs in drawing order, each split into face runs and shaped.
/// `base` is the paragraph's direction; `None` takes the line's own.
/// With `stand_in`, a cluster no face has is a `?` of the first face that has one.
fn shape_line(set: &FaceSet, line: &str, base: Option<bool>, stand_in: bool) -> Result<ShapedLine, TextError> {
    let rtl = base.unwrap_or_else(|| right_to_left(line));
    let mut glyphs = Vec::new();
    let mut x = 0.0;
    if line.is_empty() {
        return Ok(ShapedLine { glyphs, advance: 0.0, rtl, text: String::new() });
    }
    let bidi = ParagraphBidiInfo::new(line, Some(if rtl { Level::rtl() } else { Level::ltr() }));
    let (levels, runs) = bidi.visual_runs(0..line.len());
    // Where each grapheme cluster starts, for spacing between clusters ([`Spacing`]).
    let clusters: Vec<(usize, bool)> = line.grapheme_indices(true).map(|(at, g)| (at, g == " ")).collect();
    for run in runs {
        let run_rtl = levels.get(run.start).is_some_and(Level::is_rtl);
        let mut pieces = face_runs(set, line, run, stand_in)?;
        // A right-to-left run is drawn from its logical end: its face runs too.
        if run_rtl {
            pieces.reverse();
        }
        for (face, range) in pieces {
            let first = glyphs.len();
            let start = range.start;
            match face {
                Some(face) => shape_run(set.face(face)?, face, line, range, run_rtl, &mut x, &mut glyphs)?,
                None => stand_in_run(set, line, range, run_rtl, &mut x, &mut glyphs)?,
            }
            for g in glyphs.iter_mut().skip(first) {
                // `grapheme` holds the glyph's byte offset in the run (its HarfRust cluster) until here.
                let at = start + g.grapheme;
                let k = clusters.partition_point(|(s, _)| *s <= at).saturating_sub(1);
                (g.grapheme, g.space) = clusters.get(k).copied().unwrap_or((at, false));
            }
        }
    }
    if !x.is_finite() {
        return Err(TextError::Font("the text's layout is out of range".into()));
    }
    Ok(ShapedLine { glyphs, advance: x, rtl, text: line.to_string() })
}

/// A stretch of a line and the face that draws it; `None` where no face does.
type FaceRun = (Option<usize>, Range<usize>);

/// `range` of `line` (one directional run) split into runs of one face each, in logical order.
/// With `stand_in`, clusters no face has are runs without a face; else they are refused.
fn face_runs(set: &FaceSet, line: &str, range: Range<usize>, stand_in: bool) -> Result<Vec<FaceRun>, TextError> {
    let text = line.get(range.clone()).unwrap_or_default();
    let mut out: Vec<FaceRun> = Vec::new();
    for (at, g) in text.grapheme_indices(true) {
        let start = range.start + at;
        let end = start + g.len();
        let letter = g.chars().any(char::is_alphabetic);
        // Neither letters nor emoji: stay with the face before when it has the grapheme.
        let prev = out.last().and_then(|(f, _)| *f);
        let face = match prev {
            Some(f) if !letter && set.face(f).is_ok_and(|face| g.chars().all(|c| ignorable(c) || face.has(c))) => Some(f),
            _ if g.chars().all(ignorable) => Some(prev.unwrap_or(0)),
            _ => match set.face_for(g) {
                Err(TextError::Undrawable(_)) if stand_in => None,
                found => Some(found?),
            },
        };
        match out.last_mut() {
            Some((f, r)) if *f == face => r.end = end,
            _ => out.push((face, start..end)),
        }
    }
    Ok(out)
}

/// A `?` for each grapheme cluster of `line[range]`, which no face has, at pen `x` (ems); each
/// stands for its cluster as typed.
fn stand_in_run(set: &FaceSet, line: &str, range: Range<usize>, rtl: bool, x: &mut f64, out: &mut Vec<Placed>) -> Result<(), TextError> {
    let index = set.face_for("?")?;
    let face = set.face(index)?;
    let gid = face.font.charmap().map('?').and_then(|g| u16::try_from(g.to_u32()).ok()).ok_or(TextError::Undrawable('?'))?;
    let advance = face.width(gid) / 1000.0;
    let mut clusters: Vec<(usize, &str)> = line.get(range).unwrap_or_default().grapheme_indices(true).collect();
    if rtl {
        clusters.reverse();
    }
    for (at, g) in clusters {
        let text = if rtl { g.chars().rev().collect() } else { g.to_string() };
        out.push(Placed { face: index, gid, text, x: *x, y: 0.0, grapheme: at, space: false, rtl });
        *x += advance;
    }
    Ok(())
}

/// Shape `line[range]` in one face and direction, appending its glyphs at pen `x` (ems).
fn shape_run(face: &Face, index: usize, line: &str, range: Range<usize>, rtl: bool, x: &mut f64, out: &mut Vec<Placed>) -> Result<(), TextError> {
    let input = line.get(range).unwrap_or_default();
    let shaper = face.shaper.shaper(&face.font).build();
    let em = face.upem;
    let mut buffer = UnicodeBuffer::new();
    buffer.push_str(input);
    // Each character its own cluster unless a ligature joins them: ẹ and its acute copy back as
    // the two characters typed, and a lam-alef as both letters.
    buffer.set_cluster_level(BufferClusterLevel::Characters);
    buffer.guess_segment_properties();
    buffer.set_direction(if rtl { Direction::RightToLeft } else { Direction::LeftToRight });
    let shaped = shaper.shape(buffer, ShapeOptions::new());
    let mut starts: Vec<usize> = shaped.glyph_infos().iter().map(|g| g.cluster as usize).collect();
    starts.sort_unstable();
    starts.dedup();
    let mut seen = std::collections::HashSet::new();
    let first = out.len();
    for (g, p) in shaped.glyph_infos().iter().zip(shaped.glyph_positions()) {
        let start = g.cluster as usize;
        let end = starts.get(starts.partition_point(|i| *i <= start)).copied().unwrap_or(input.len());
        let text = input.get(start..end).unwrap_or_default();
        let advance = f64::from(p.x_advance) / em;
        if g.glyph_id == 0 {
            // A joiner or selector the face lacks draws nothing; anything else is missing.
            if text.chars().all(ignorable) {
                *x += advance;
                continue;
            }
            return Err(TextError::Undrawable(text.chars().find(|c| !ignorable(*c)).unwrap_or('\u{fffd}')));
        }
        let gid = u16::try_from(g.glyph_id).map_err(|_| TextError::Font("glyph id out of range".into()))?;
        // A glyph for several letters in a right-to-left run (lam-alef, IBM Plex's شر) is given its
        // letters in drawing order: poppler and PDFium reverse a right-to-left line's text, the
        // letters inside one glyph's text too, so this way they come back in typing order
        // (measured: شريف copied as رشيف, لاغوس as الغوس, when given in typing order).
        let text = match seen.insert(start) {
            false => String::new(),
            true if rtl => text.chars().rev().collect(),
            true => text.to_string(),
        };
        out.push(Placed {
            face: index,
            gid,
            text,
            x: *x + f64::from(p.x_offset) / em,
            y: f64::from(p.y_offset) / em,
            grapheme: start,
            space: false,
            rtl,
        });
        *x += advance;
    }
    if !rtl {
        reordered_clusters(input, out.get_mut(first..).unwrap_or_default());
    }
    Ok(())
}

/// In a left-to-right run, a grapheme cluster whose glyphs are drawn out of typing order (a
/// Devanagari i-sign drawn before its consonant: कि) has its characters handed to its glyphs in
/// drawing order, one each and the rest to the last: the i-sign's glyph gives क and the
/// consonant's ि. A reader that copies glyph by glyph and ignores /ActualText (pdf.js, Hearth's
/// viewer, for selection and search) then reads कि, not िक, and each of these glyphs has some
/// text: pdf.js reads a code /ToUnicode leaves out as the character of its number. Clusters drawn in order
/// keep a text per glyph (Yoruba's ẹ́ copies as the two characters typed). `placed` holds the
/// run's glyphs, their `grapheme` still the byte offset in `input` (the HarfRust cluster). Some
/// glyphs still carry no text: the second and later glyphs a character is drawn with, and those
/// of a cluster with more glyphs than characters; pdf.js reads those as control characters
/// (todo.md).
fn reordered_clusters(input: &str, placed: &mut [Placed]) {
    let bounds: Vec<(usize, usize)> = input.grapheme_indices(true).map(|(at, g)| (at, at + g.len())).collect();
    let cluster_of = |at: usize| bounds.partition_point(|(s, _)| *s <= at).saturating_sub(1);
    let mut i = 0;
    while i < placed.len() {
        let k = cluster_of(placed[i].grapheme);
        let mut j = i + 1;
        while j < placed.len() && cluster_of(placed[j].grapheme) == k {
            j += 1;
        }
        let in_order = placed[i..j].windows(2).all(|w| w[0].grapheme <= w[1].grapheme);
        if !in_order && let Some(&(s, e)) = bounds.get(k) {
            let chars: Vec<char> = input.get(s..e).unwrap_or_default().chars().collect();
            let n = j - i;
            // More glyphs than characters cannot all carry one: such a cluster stays as shaped.
            if chars.len() >= n {
                for (m, g) in placed[i..j].iter_mut().enumerate() {
                    g.text = if m + 1 == n { chars[m..].iter().collect() } else { chars[m].to_string() };
                }
            }
        }
        i = j;
    }
}

/// The face's glyphs in `codes` as a Type 0 font: the subset program, its descendant CID font
/// with widths, and the `/ToUnicode` map. Returns a reference to the font dictionary.
fn embed_subset(doc: &mut Document, face: &Face, codes: &Codes) -> Result<Object, String> {
    let mut remap = subsetter::GlyphRemapper::new();
    for (gid, _) in &codes.list {
        remap.remap(*gid);
    }
    let program = subsetter::subset(face.bytes, 0, &remap).map_err(|e| format!("subsetting failed: {e}"))?;
    let new_gid = |gid: u16| remap.get(gid).ok_or_else(|| "a glyph went missing from the subset".to_string());
    // A subset is named with a tag of six capitals (ISO 32000-2 §9.9.2), here from its glyphs, so
    // the same subset always gets the same name.
    let mut hash: u64 = 0xcbf2_9ce4_8422_2325;
    for (gid, _) in &codes.list {
        hash = (hash ^ u64::from(*gid)).wrapping_mul(0x0100_0000_01b3);
    }
    let prefix: String = (0..6).map(|i| char::from(b'A' + ((hash >> (i * 5)) % 26) as u8)).collect();
    let name = format!("{prefix}+{}", face.name);
    let mut mappings = Vec::with_capacity(codes.list.len());
    let mut gids = vec![0u8, 0];
    let mut widths = Vec::with_capacity(codes.list.len());
    let mut cff_widths = std::collections::BTreeMap::new();
    for (n, (gid, text)) in codes.list.iter().enumerate() {
        let cid = u16::try_from(n + 1).map_err(|_| "too many glyphs")?;
        let glyph = new_gid(*gid)?;
        let width = face.width(*gid);
        gids.extend_from_slice(&glyph.to_be_bytes());
        widths.push(Object::Real(round(width)));
        cff_widths.insert(glyph, round(width));
        mappings.push(CidMapping { cid, glyph, width, unicode: text.as_str() });
    }
    // Glyphs after the first of a cluster have no characters of their own.
    let with_text: Vec<CidMapping> = mappings
        .iter()
        .filter(|m| !m.unicode.is_empty())
        .map(|m| CidMapping { cid: m.cid, glyph: m.glyph, width: m.width, unicode: m.unicode })
        .collect();
    let to_unicode = build_to_unicode_cmap(&with_text);
    let stream = if face.cff {
        // CFF outlines go in as the bare CID-keyed CFF table (the subsetter makes every CFF font
        // CID-keyed with CID = glyph), the form every reader takes.
        let cff = sfnt_table(&program, b"CFF ").ok_or("the subset has no CFF table")?;
        let mut d = Dict::new();
        d.set(b"Subtype".to_vec(), Object::name("CIDFontType0C"));
        Stream::flate(d, cff)
    } else {
        let mut d = Dict::new();
        d.set(b"Length1".to_vec(), Object::Int(i64::try_from(program.len()).map_err(|_| "subset too large")?));
        Stream::flate(d, &program)
    };
    let program = Object::Ref(doc.add(Object::Stream(stream)));
    let loc = LocationRef::default();
    let m = face.font.metrics(Size::unscaled(), loc);
    let scale = 1000.0 / face.upem;
    let bounds = m.bounds.ok_or("the font has no outline bounds")?;
    let descriptor = build_font_descriptor(&FontDescriptorSpec {
        font_name: &name,
        family: &face.family,
        italic_angle: f64::from(m.italic_angle),
        ascent: round(f64::from(m.ascent) * scale),
        descent: round(f64::from(m.descent) * scale),
        cap_height: round(f64::from(m.cap_height.unwrap_or(m.ascent)) * scale),
        bbox: [bounds.x_min, bounds.y_min, bounds.x_max, bounds.y_max].map(|v| round(f64::from(v) * scale)),
        cff: face.cff,
        program,
    });
    let descriptor = Object::Ref(doc.add(Object::Dict(descriptor)));
    let cid = build_cid_font_dict(doc, &name, descriptor, face.cff, cff_widths, gids, widths);
    let descendant = Object::Ref(doc.add(Object::Dict(cid)));
    // TrueType: codes are CIDs and /CIDToGIDMap picks the glyph. CFF: an /Encoding CMap turns each
    // code into its glyph's CID, as several codes may share a glyph.
    let encoding = face.cff.then(|| build_cid_encoding_cmap(&mappings).into_bytes());
    let top = build_type0_font_dict(doc, &name, descendant, encoding, to_unicode.into_bytes());
    Ok(Object::Ref(doc.add(Object::Dict(top))))
}

/// The bytes of table `tag` in an sfnt.
fn sfnt_table<'b>(font: &'b [u8], tag: &[u8; 4]) -> Option<&'b [u8]> {
    let count = usize::from(u16::from_be_bytes([*font.get(4)?, *font.get(5)?]));
    (0..count).find_map(|i| {
        let rec = font.get(12 + i * 16..28 + i * 16)?;
        if &rec[..4] != tag {
            return None;
        }
        let at = u32::from_be_bytes(rec.get(8..12)?.try_into().ok()?) as usize;
        let len = u32::from_be_bytes(rec.get(12..16)?.try_into().ok()?) as usize;
        font.get(at..at.checked_add(len)?)
    })
}

fn round(v: f64) -> f64 {
    (v * 100.0).round() / 100.0
}

/// A number for a content stream: at most three decimals, no exponent.
fn num(v: f64) -> String {
    let s = format!("{v:.3}");
    let s = s.trim_end_matches('0').trim_end_matches('.');
    if s == "-0" { "0".into() } else { s.to_string() }
}

#[cfg(test)]
mod tests;
