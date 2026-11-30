//! Laying out an edited block exactly as saving will write it.
//!
//! A [`Session`] holds one block being edited: PdfCraft's `TextSession`
//! over the document as it was opened. Each draft is written by the same
//! paragraph rewrite the server's `text_edit` runs, on a copy, and the
//! copy's page is read back: the rows it made, where every character
//! boundary now sits, which fonts drew them, and whether a font had to stand
//! in for characters the block's own fonts lack. The server runs the same
//! code on the same bytes, so the saved block matches the draft.

use std::collections::BTreeMap;

use serde_json::{Value, json};

use pdfcraft_cos::{Dict, Document};
use pdfcraft_edit::added::{Align, Family};
use pdfcraft_edit::text::{BlockStyle, RangeStyle, TextLine, TextSession, text_lines};

use crate::blocks::{Block, BlockLine, line_geometry, page_blocks, page_resources, union, utf16_len};
use crate::drawn::{Glyphs, Renderer, Row, Shape, shapes_in};
use crate::geometry::View;

/// The box a block is laid out in when the editor sets it: its width and
/// its left edge's move, in user space (the editor offers it only on
/// upright, unturned pages, where those are its own view's x), and the
/// alignment inside it (a box is otherwise filled from the left: a
/// centred line widened both ways says it stays centred).
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Frame {
    pub width: f64,
    pub dx: f64,
    pub align: Option<Align>,
}

/// A run of the draft the person made bold, italic or plain on purpose,
/// in UTF-16 offsets of the draft's text. Everything else keeps the style
/// of the source run it came from.
#[derive(Clone, Debug, PartialEq)]
pub struct StyleRange {
    pub start: usize,
    pub end: usize,
    pub bold: bool,
    pub italic: bool,
}

/// One block being edited.
pub struct Session {
    inner: TextSession,
    view: View,
    resources: Dict,
    page: usize,
    /// The block as it was, in view space.
    pub block: Block,
    /// The page's embedded faces by family: (bold, italic) → resource.
    faces: BTreeMap<String, BTreeMap<(bool, bool), String>>,
    /// The outlines of the glyphs this block's drafts have drawn.
    glyphs: std::cell::RefCell<Glyphs>,
    /// The renderer's reading of the opened file, made at the first draft.
    renderer: std::cell::RefCell<Option<Renderer>>,
    /// The opened file's bytes (shared, not copied), for the renderer.
    bytes: std::sync::Arc<Vec<u8>>,
    /// The resources the page names in the opened file.
    named: std::collections::BTreeSet<(Vec<u8>, Vec<u8>)>,
}

/// A draft's layout.
#[derive(Clone, Debug, PartialEq)]
pub struct Draft {
    /// The draft's lines with their offsets in its text, in reading order.
    pub lines: Vec<BlockLine>,
    /// Their ink box (view space).
    pub ink: [f64; 4],
    /// The face that stood in for characters the block's fonts lack, and
    /// those characters.
    pub substituted: Option<String>,
    pub missing: String,
    /// Those of `missing` the block's regular face shows (the person may
    /// set them in it rather than in a stand-in face).
    pub plain: String,
    /// Whether every character of the draft found its place (false only
    /// when the rewrite's rows could not be matched to the text, which the
    /// tests check never happens on their corpus).
    pub complete: bool,
    /// The person's style runs as the save request carries them to the
    /// engine's `text_edit`.
    pub save: Vec<SaveRange>,
    /// The draft as the page will show it: its glyphs drawn by the
    /// renderer from the draft's own copy of the file (drawn.rs).
    pub shapes: Vec<Shape>,
    /// The outlines the shapes' glyph entries name (glyph space), each once.
    pub glyphs: BTreeMap<usize, String>,
}

/// One style run as `text_edit`'s ranges take it: UTF-8 byte range of the
/// text, and the page's face resource or a standard family with weight and
/// slant.
#[derive(Clone, Debug, PartialEq)]
pub struct SaveRange {
    pub range: std::ops::Range<usize>,
    pub resource: Option<String>,
    pub family: Option<(Family, bool, bool)>,
}

impl SaveRange {
    fn of(r: &RangeStyle) -> Self {
        Self { range: r.range.clone(), resource: r.resource.clone(), family: r.family }
    }

    fn json(&self) -> Value {
        let mut v = json!({ "range": [self.range.start, self.range.end] });
        if let Some(r) = &self.resource {
            v["font_resource"] = json!(r);
        }
        if let Some((f, bold, italic)) = self.family {
            v["font"] = json!(f.label().to_ascii_lowercase());
            v["bold"] = json!(bold);
            v["italic"] = json!(italic);
        }
        v
    }
}

impl Draft {
    pub fn json(&self) -> Value {
        json!({
            "lines": self.lines.iter().map(BlockLine::json).collect::<Vec<_>>(),
            "ink": self.ink,
            "substituted": self.substituted,
            "missing": self.missing,
            "plain": self.plain,
            "complete": self.complete,
            "save": self.save.iter().map(SaveRange::json).collect::<Vec<_>>(),
            "shapes": self.shapes.iter().map(|s| json!({ "d": s.path, "g": s.glyph, "m": s.matrix.map(|v| (v * 10_000.0).round() / 10_000.0), "fill": s.rgba, "evenOdd": s.even_odd, "stroke": s.stroke, "row": s.row })).collect::<Vec<_>>(),
            "glyphs": self.glyphs.iter().map(|(k, v)| (k.to_string(), json!(v))).collect::<serde_json::Map<_, _>>(),
        })
    }
}

impl Session {
    /// Opens block `block` of page `page` (0-based).
    pub fn open(doc: &Document, page: usize, block: usize) -> Result<Self, String> {
        let inner = TextSession::open(doc, page, block).map_err(|e| e.to_string())?;
        let view = View::of(doc, page)?;
        let resources = page_resources(doc, page);
        let blocks = page_blocks(doc, page)?;
        let block = blocks.into_iter().nth(block).ok_or_else(|| format!("page {} has no block {}", page + 1, block + 1))?;
        let faces = page_faces(doc, &resources);
        let named = resource_names(doc, &resources);
        Ok(Self { inner, view, resources, page, block, faces, glyphs: Default::default(), renderer: Default::default(), bytes: doc.bytes().clone(), named })
    }

    /// Which styles the block's own font family has on the page: bold and
    /// italic are offered only where the document embeds that face, so a
    /// person never turns their text into another font by pressing Bold.
    pub fn variants(&self) -> Value {
        let family = self.block.lines.first().map(|l| family_of(&l.base_font).0).unwrap_or_default();
        let has = |b: bool, i: bool| self.faces.get(&family).is_some_and(|f| f.contains_key(&(b, i)));
        json!({ "family": family, "regular": has(false, false), "bold": has(true, false), "italic": has(false, true), "boldItalic": has(true, true) })
    }

    /// Lays out `text` with the person's style changes, as saving would;
    /// `size`, when given, sets the whole block in that size (shrinking a
    /// block to fit the room it had).
    ///
    /// A bold or italic run is set in the page's own face of that style;
    /// when that face (a subset, as embedded faces mostly are) lacks some
    /// of the run's letters, the run is set in the similar standard face
    /// instead and those letters are reported missing, as letters the
    /// block's own fonts lack are: the person is asked before it is saved.
    pub fn draft(&self, text: &str, ranges: &[StyleRange], size: Option<f64>) -> Result<Draft, String> {
        self.draft_in(text, ranges, size, None)
    }

    /// [`Session::draft`] in a box of the editor's choosing ([`Frame`]):
    /// a line kept on one row by widening its box into the free space
    /// beside it, or a box dragged wider or narrower by its handles. The
    /// save sends the same frame (`text_edit`'s width, dx and align).
    pub fn draft_in(&self, text: &str, ranges: &[StyleRange], size: Option<f64>, frame: Option<&Frame>) -> Result<Draft, String> {
        let mut similar = vec![false; ranges.len()];
        let mut missing = String::new();
        let (style, doc, edit) = loop {
            let mut style = self.style(text, ranges, &similar)?;
            style.size = size;
            if let Some(f) = frame {
                style.width = Some(f.width);
                style.offset = Some([f.dx, 0.0]);
                style.align = f.align;
            }
            if self.block.invisible {
                // Recognised text over a scan: saving (the engine's text_edit) covers the
                // changed words in the paper's colour and draws them in the ink's, both sampled
                // from the scan by the server's renderer, which the browser does not have. The
                // draft uses white paper and black ink, the usual sample; the rows and words
                // are the save's.
                style.cover = Some([1.0; 3]);
                style.color = Some([0.0; 3]);
                style.changed_words_only = ranges.is_empty() && size.is_none();
            }
            match self.inner.draft(text, &style) {
                Ok((doc, edit)) => break (style, doc, edit),
                Err(e) => {
                    // "the selected font resource F3 cannot show U+0049": that run
                    // goes to the similar face, and the letter is missing.
                    let message = e.to_string();
                    let lacking = message.split_once("cannot show U+").and_then(|(_, hex)| u32::from_str_radix(hex.get(..hex.find(|c: char| !c.is_ascii_hexdigit()).unwrap_or(hex.len()))?, 16).ok()).and_then(char::from_u32);
                    let Some(c) = lacking else { return Err(message) };
                    let Some(k) = ranges.iter().enumerate().position(|(k, r)| !similar[k] && text.get(byte_offset(text, r.start)..byte_offset(text, r.end)).is_some_and(|t| t.contains(c))) else {
                        return Err(message);
                    };
                    similar[k] = true;
                    if !missing.contains(c) {
                        missing.push(c);
                    }
                }
            }
        };
        let after = text_lines(&doc, self.page).map_err(|e| e.to_string())?;
        let mut mine = new_lines(self.inner.lines(), &self.inner.source().lines, after);
        order(&mut mine);
        let source_fonts: Vec<&str> = self.block.lines.iter().map(|l| l.base_font.as_str()).collect();
        // What the block's own faces show, by weight and slant: a subset
        // holds the letters its runs use. A letter set in a stand-in face is
        // missing when the block's face of that weight and slant does not
        // show it, even if another of its faces does (a letter typed into a
        // bold label that only the regular text uses).
        let shown_in = |bold: bool, italic: bool| -> String {
            self.block.lines.iter().filter(|l| l.bold == bold && l.italic == italic).map(|l| l.text.as_str()).collect()
        };
        if edit.substituted.is_some() {
            for l in mine.iter().filter(|l| !source_fonts.contains(&l.base_font.as_str()) && !self.is_page_face(&l.base_font)) {
                let own = shown_in(l.bold, l.italic);
                for c in l.text.chars().filter(|c| !c.is_whitespace() && !own.contains(*c)) {
                    if !missing.contains(c) {
                        missing.push(c);
                    }
                }
            }
        }
        // The missing letters the block's regular face shows: the editor
        // offers setting them in it instead of a stand-in face.
        let regular = shown_in(false, false);
        let plain: String = missing.chars().filter(|c| regular.contains(*c)).collect();
        let resources = page_resources(&doc, self.page);
        let (lines, complete) = place(&doc, &resources, &self.view, &mine, text);
        let ink = lines.iter().map(|l| l.ink).reduce(union).unwrap_or(self.block.ink);
        let save = style.ranges.iter().map(SaveRange::of).collect();
        let substituted = edit.substituted.or_else(|| similar.iter().any(|s| *s).then(|| self.similar().label().to_owned()));
        let rows: Vec<Row> = lines.iter().map(|l| Row { ink: l.ink, stops: l.stops.clone() }).collect();
        // The area a cover may paint: the block as it was and the draft.
        let area = union(self.block.ink, ink);
        let mut table = self.glyphs.borrow_mut();
        let shapes = if !resource_names(&doc, &resources).is_subset(&self.named) {
            // A stand-in face (or anything else) the opened file lacks: the
            // draft's copy written out as saving appends it, and drawn whole.
            let bytes = pdfcraft_cos::write_incremental(&doc, &pdfcraft_cos::SaveOptions::default()).map_err(|e| e.to_string())?;
            shapes_in(std::sync::Arc::new(bytes), self.page, &rows, area, &mut table)?
        } else {
            // The page's new content drawn with the opened file's resources.
            let content = page_content(&doc, self.page);
            let mut renderer = self.renderer.borrow_mut();
            if renderer.is_none() {
                *renderer = Some(Renderer::open(self.bytes.clone())?);
            }
            renderer.as_mut().expect("opened above").shapes(self.page, Some(&content), &rows, area, &mut table)?
        };
        let glyphs = shapes.iter().filter_map(|s| s.glyph).map(|g| (g, table.paths[g].clone())).collect();
        Ok(Draft { lines, ink, substituted, missing, plain, complete, save, shapes, glyphs })
    }

    /// The standard face most like the block's own (for runs whose own
    /// face lacks letters): sans serif, monospaced or serif by its name.
    fn similar(&self) -> Family {
        let name = self.block.lines.first().map(|l| l.base_font.to_ascii_lowercase()).unwrap_or_default();
        if ["mono", "courier", "consol", "code"].iter().any(|w| name.contains(w)) {
            Family::Courier
        } else if ["sans", "arial", "helvetica", "gothic", "grotesk", "inter", "roboto", "calibri", "verdana"].iter().any(|w| name.contains(w)) {
            Family::Helvetica
        } else {
            Family::Times
        }
    }

    /// The rewrite's style: the person's bold and italic runs, each set in
    /// the page's embedded face of the block's family with that weight and
    /// slant, or (`similar[k]`) in the similar standard face. A style the
    /// page has no face for is refused (the editor does not offer it).
    fn style(&self, text: &str, ranges: &[StyleRange], similar: &[bool]) -> Result<BlockStyle, String> {
        let family = self.block.lines.first().map(|l| family_of(&l.base_font).0).unwrap_or_default();
        let mut out = Vec::with_capacity(ranges.len());
        for (k, r) in ranges.iter().enumerate() {
            let resource = self
                .faces
                .get(&family)
                .and_then(|f| f.get(&(r.bold, r.italic)))
                .ok_or_else(|| "this font has no such style in the document".to_owned())?;
            let (a, b) = (byte_offset(text, r.start), byte_offset(text, r.end));
            if a < b {
                let stand_in = similar.get(k).copied().unwrap_or(false);
                out.push(RangeStyle {
                    range: a..b,
                    family: stand_in.then_some((self.similar(), r.bold, r.italic)),
                    resource: (!stand_in).then(|| resource.clone()),
                    size: None,
                    color: None,
                    underline: None,
                    char_spacing: None,
                    scale: None,
                });
            }
        }
        Ok(BlockStyle { ranges: out, ..Default::default() })
    }

    /// Whether `base_font` is one of the page's own embedded faces (a bold
    /// face the person chose is not a stand-in).
    fn is_page_face(&self, base_font: &str) -> bool {
        let (family, style) = family_of(base_font);
        self.faces.get(&family).is_some_and(|f| f.contains_key(&style))
    }

    /// The page's resources (for tests).
    pub fn resources(&self) -> &Dict {
        &self.resources
    }
}

/// The lines of `after` that the rewrite made: all of them but those
/// that were on the page before and outside the block (matched by value,
/// since a rewrite may renumber operators and resources).
fn new_lines(before: &[TextLine], block: &[usize], after: Vec<TextLine>) -> Vec<TextLine> {
    // Boxes to a thousandth of a point: restating the text state after a
    // rewrite moves the following runs by rounding only (71.99928 is
    // written back as 71.99927).
    type Key = (String, String, [i64; 4], u64, [u64; 3]);
    let key = |l: &TextLine| -> Key {
        (l.text.clone(), l.font.clone(), l.rect.map(|v| (v * 1000.0).round() as i64), l.size.to_bits(), l.color.map(f64::to_bits))
    };
    let mut untouched: BTreeMap<Key, usize> = BTreeMap::new();
    for (i, l) in before.iter().enumerate() {
        if !block.contains(&i) {
            *untouched.entry(key(l)).or_insert(0) += 1;
        }
    }
    after
        .into_iter()
        .filter(|l| match untouched.get_mut(&key(l)) {
            Some(n) if *n > 0 => {
                *n -= 1;
                false
            }
            _ => true,
        })
        .collect()
}

/// Puts lines in reading order: rows from the top of the text down, each
/// from its start along the baseline (in the text's own direction, so a
/// turned block reads as it is written).
fn order(lines: &mut [TextLine]) {
    let dir = lines.iter().find_map(|l| {
        let (a, b) = (l.glyphs.first()?.from, l.glyphs.last()?.to);
        let d = [b[0] - a[0], b[1] - a[1]];
        let n = d[0].hypot(d[1]);
        (n > 1e-6).then(|| [d[0] / n, d[1] / n])
    });
    let [dx, dy] = dir.unwrap_or([1.0, 0.0]);
    let start = |l: &TextLine| l.glyphs.first().map_or([l.rect[0], l.rect[1]], |g| g.from);
    lines.sort_by(|a, b| {
        let (pa, pb) = (start(a), start(b));
        // Across: distance along the up direction (rows higher up first);
        // rounded to a tenth of a point so runs of one row compare equal.
        let across = |p: [f64; 2]| ((p[1] * dx - p[0] * dy) * 10.0).round();
        let along = |p: [f64; 2]| p[0] * dx + p[1] * dy;
        across(pb).total_cmp(&across(pa)).then(along(pa).total_cmp(&along(pb)))
    });
}

/// Matches the rewrite's lines to the draft's text in order: each line's
/// text is the next stretch of the draft after the spaces or newline a
/// wrap took. Returns the lines with their offsets, and whether all
/// matched.
fn place(doc: &Document, resources: &Dict, view: &View, lines: &[TextLine], text: &str) -> (Vec<BlockLine>, bool) {
    let mut out = Vec::with_capacity(lines.len());
    let mut pos = 0usize; // byte offset in text
    let mut complete = true;
    for l in lines {
        let t = l.text.as_str();
        // A run of spaces alone (a space a rewrite draws on its own, as
        // between two styled runs) shows nothing and matches no text.
        if t.trim().is_empty() {
            continue;
        }
        // The line as the draft has it, possibly after a wrap's spaces.
        let mut at = pos;
        while !text[at..].starts_with(t) {
            match text[at..].chars().next() {
                Some(c) if c.is_whitespace() => at += c.len_utf8(),
                _ => break,
            }
        }
        let (span, start) = if text[at..].starts_with(t) {
            (t, at)
        } else if text[at..].starts_with(t.trim()) && !t.trim().is_empty() {
            (t.trim(), at)
        } else if let Some((from, end, steps)) = loose_match(&text[pos..], t.trim()) {
            // The line reads back without characters that draw nothing (a tab or InDesign's
            // "indent to here" set as a gap, a soft hyphen): matched with them left aside, and
            // each of them given a caret stop where it stands.
            let (from, end) = (pos + from, pos + end);
            match line_geometry(doc, resources, view, l) {
                Ok((mut g, stops)) => {
                    let line_at = utf16_len(&l.text[..l.text.find(t.trim()).unwrap_or(0)]);
                    g.start = utf16_len(&text[..from]);
                    g.stops = loose_stops(&text[from..end], &steps, &stops[line_at..]).into_iter().map(|p| view.point(p)).collect();
                    g.text = text[from..end].to_owned();
                    out.push(g);
                }
                Err(_) => complete = false,
            }
            pos = end;
            continue;
        } else {
            complete = false;
            continue;
        };
        match line_geometry(doc, resources, view, l) {
            Ok((mut g, stops)) => {
                // The part of the line the span is (the line without the spaces a wrap left).
                let at = utf16_len(&l.text[..l.text.find(span).unwrap_or(0)]);
                g.start = utf16_len(&text[..start]);
                g.stops = stops[at..=at + utf16_len(span)].iter().map(|&p| view.point(p)).collect();
                g.text = span.to_owned();
                out.push(g);
            }
            Err(_) => complete = false,
        }
        pos = start + span.len();
    }
    if !text[pos..].trim().is_empty() {
        complete = false;
    }
    (out, complete)
}

/// Characters that draw nothing of their own (control characters, the soft hyphen, zero-width
/// spaces and joiners): a rewrite may write them as a gap or leave them out, so the line it
/// reads back lacks them (PdfCraft's fonts `draws_nothing`, the same set).
fn invisible(c: char) -> bool {
    c.is_control() || matches!(c, '\u{ad}' | '\u{200b}'..='\u{200f}' | '\u{2060}' | '\u{feff}')
}

/// A ligature's letters (U+FB00 to U+FB06), which a font may draw as one glyph read back as
/// one character, or as the letters.
fn ligature(c: char) -> Option<&'static str> {
    Some(match c {
        '\u{fb00}' => "ff",
        '\u{fb01}' => "fi",
        '\u{fb02}' => "fl",
        '\u{fb03}' => "ffi",
        '\u{fb04}' => "ffl",
        '\u{fb05}' | '\u{fb06}' => "st",
        _ => return None,
    })
}

/// Where `line` stands in `text` when what can read back differently is allowed for: characters
/// that draw nothing left aside, any white space for any other (a tab or an en space read back
/// as a space), a ligature for its letters either way, and white space the line has that the
/// text has not. Returns the byte range of `text` from its first matched character to its last,
/// and for each character of that range how many UTF-16 units of the line come before it
/// unmatched and how many it takes. Leading white space and invisible characters of `text` are
/// skipped. `None` when the line does not stand there.
fn loose_match(text: &str, line: &str) -> Option<(usize, usize, Vec<(usize, usize)>)> {
    let line: Vec<char> = line.chars().collect();
    if line.is_empty() {
        return None;
    }
    let start = text.char_indices().find(|(_, c)| !(c.is_whitespace() || invisible(*c)))?.0;
    let units = |cs: &[char]| cs.iter().map(|c| c.len_utf16()).sum::<usize>();
    let (mut j, mut end, mut steps) = (0usize, start, Vec::new());
    let mut chars = text[start..].char_indices().peekable();
    while let Some(&(i, c)) = chars.peek() {
        if j >= line.len() {
            break;
        }
        let at = start + i + c.len_utf8();
        let w = line[j];
        if c == w || (c.is_whitespace() && w.is_whitespace()) {
            steps.push((0, w.len_utf16()));
            j += 1;
            end = at;
        } else if let Some(l) = ligature(c).filter(|l| line[j..].iter().take(l.len()).copied().eq(l.chars())) {
            // One ligature in the text, its letters on the line.
            steps.push((0, l.len()));
            j += l.len();
            end = at;
        } else if let Some(l) = ligature(w).filter(|l| text[start + i..].starts_with(l)) {
            // The letters in the text, one ligature on the line: the first letter takes it.
            for (k, ch) in text[start + i..start + i + l.len()].char_indices() {
                steps.push((0, if k == 0 { w.len_utf16() } else { 0 }));
                end = start + i + k + ch.len_utf8();
                chars.next();
            }
            j += 1;
            continue;
        } else if invisible(c) || (c.is_whitespace() && !w.is_whitespace()) {
            steps.push((0, 0));
        } else if w.is_whitespace() {
            // White space the line has and the text has not: passed over before this character.
            let skip = units(&line[j..j + 1]);
            j += 1;
            match line.get(j) {
                Some(&n) if n == c => {
                    steps.push((skip, n.len_utf16()));
                    j += 1;
                    end = at;
                }
                _ => return None,
            }
        } else {
            return None;
        }
        chars.next();
    }
    let matched = text[start..end].chars().count();
    steps.truncate(matched);
    (j >= line.len()).then_some((start, end, steps))
}

/// Caret stops for a span matched by [`loose_match`] from the line's own stops, `line` (one per
/// UTF-16 unit of the line's text, then its end): each character stands where its first unit
/// on the line starts; one the line lacks stands where the next one starts, with no width.
fn loose_stops(span: &str, steps: &[(usize, usize)], line: &[[f64; 2]]) -> Vec<[f64; 2]> {
    let at = |k: usize| line.get(k).or(line.last()).copied().unwrap_or([0.0; 2]);
    let mut out = Vec::new();
    let mut k = 0usize;
    for (c, &(skip, take)) in span.chars().zip(steps) {
        k += skip;
        for _ in 0..c.len_utf16() {
            out.push(at(k));
        }
        k += take;
    }
    out.push(at(k));
    out
}

/// The resources a page's dictionary names, as (category, name): fonts,
/// graphics states, colour spaces and the rest.
fn resource_names(doc: &Document, resources: &Dict) -> std::collections::BTreeSet<(Vec<u8>, Vec<u8>)> {
    let mut out = std::collections::BTreeSet::new();
    for (category, names) in resources.iter() {
        if let Some(names) = doc.dict(names) {
            out.extend(names.iter().map(|(name, _)| (category.to_vec(), name.to_vec())));
        }
    }
    out
}

/// The decoded content of page `page` of `doc` (its streams joined, each
/// ended by a newline so no token runs into the next).
fn page_content(doc: &Document, page: usize) -> Vec<u8> {
    let Some(p) = pdfcraft_model::pages(doc).into_iter().nth(page) else { return Vec::new() };
    let streams: Vec<pdfcraft_cos::Object> = match p.dict.get(b"Contents").map(|c| doc.resolve(c)) {
        Some(c) => match &*c {
            pdfcraft_cos::Object::Array(a) => a.clone(),
            other => vec![other.clone()],
        },
        None => Vec::new(),
    };
    let mut out = Vec::new();
    for s in streams {
        if let pdfcraft_cos::Object::Stream(st) = &*doc.resolve(&s) {
            out.extend(st.decoded().unwrap_or_default());
            out.push(b'\n');
        }
    }
    out
}

/// The byte offset of UTF-16 offset `u` in `s` (clamped to its end, and
/// to a character boundary).
fn byte_offset(s: &str, u: usize) -> usize {
    let mut n = 0;
    for (i, c) in s.char_indices() {
        if n >= u {
            return i;
        }
        n += c.len_utf16();
    }
    s.len()
}

/// A font's family and (bold, italic) from its PostScript name, as
/// embedding tools write them: `ABCDEF+LiberationSerif-BoldItalic`,
/// `LibertinusSerif-Regular-Identity-H`, `Arial,Bold`.
pub(crate) fn family_of(base_font: &str) -> (String, (bool, bool)) {
    let name = base_font.split_once('+').filter(|(tag, _)| tag.len() == 6).map_or(base_font, |(_, n)| n);
    let name = name.trim_end_matches("-Identity-H").trim_end_matches("-Identity-V");
    let (family, style) = name.split_once(['-', ',']).unwrap_or((name, ""));
    let s = style.to_ascii_lowercase();
    let bold = ["bold", "black", "heavy", "semibold", "demi"].iter().any(|w| s.contains(w));
    let italic = s.contains("italic") || s.contains("oblique");
    (family.to_owned(), (bold, italic))
}

/// The page's fonts by family and style.
fn page_faces(doc: &Document, resources: &Dict) -> BTreeMap<String, BTreeMap<(bool, bool), String>> {
    let mut out: BTreeMap<String, BTreeMap<(bool, bool), String>> = BTreeMap::new();
    let Some(fonts) = resources.get(b"Font").and_then(|f| doc.dict(f)) else { return out };
    for (name, font) in fonts.iter() {
        let Some(font) = doc.dict(font) else { continue };
        let base = font.name(b"BaseFont").map(String::from_utf8_lossy).unwrap_or_default();
        let (family, style) = family_of(&base);
        out.entry(family).or_default().entry(style).or_insert_with(|| String::from_utf8_lossy(name).into_owned());
    }
    out
}

#[cfg(test)]
mod loose_tests {
    use super::{loose_match, loose_stops};

    #[test]
    fn a_line_read_back_without_its_tab_and_indent_mark_still_matches() {
        // InDesign's list item: a tab, the number, a tab and "indent to here" (U+0007).
        let text = "\t b.\t\u{7}A crisis";
        let (from, end, steps) = loose_match(text, "b.A crisis").unwrap();
        assert_eq!(&text[from..end], "b.\t\u{7}A crisis");
        assert_eq!(steps.iter().map(|s| s.1).collect::<Vec<_>>(), [1, 1, 0, 0, 1, 1, 1, 1, 1, 1, 1, 1]);
        // Stops: the tab and U+0007 stand where "A" starts, with no width.
        let line: Vec<[f64; 2]> = (0..=10).map(|i| [i as f64, 0.0]).collect();
        let stops = loose_stops(&text[from..end], &steps, &line);
        assert_eq!(stops.len(), text[from..end].encode_utf16().count() + 1);
        assert_eq!(&stops[..5], &[[0.0, 0.0], [1.0, 0.0], [2.0, 0.0], [2.0, 0.0], [2.0, 0.0]]);
        assert_eq!(*stops.last().unwrap(), [10.0, 0.0]);
    }

    #[test]
    fn spaces_soft_hyphens_and_ligatures_read_back_differently_still_match() {
        // A tab or an en space read back as a space, a soft hyphen left out.
        assert!(loose_match("right-\u{ad}sided\tgap", "right-sided gap").is_some());
        assert!(loose_match("B.\u{2002}Upper Airway", "B. Upper Airway").is_some());
        // A ligature in the text, its letters on the line, and the other way round.
        let (_, _, steps) = loose_match("ratiﬁed", "ratified").unwrap();
        assert_eq!(steps[4], (0, 2));
        let (_, _, steps) = loose_match("ratified", "ratiﬁed").unwrap();
        assert_eq!(&steps[4..6], &[(0, 1), (0, 0)]);
        assert!(loose_match("other words", "right-sided").is_none());
    }
}
