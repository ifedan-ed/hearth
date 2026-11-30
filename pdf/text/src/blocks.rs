//! A page's text blocks with what an in-place editor draws by.
//!
//! A block is PdfCraft's paragraph (`pdfcraft_edit::text::text_blocks`):
//! runs on one baseline joined into rows (mixed fonts, sizes and colours
//! included), rows of the same alignment and spacing joined into a
//! paragraph; table cells and columns stay apart because their rows do not
//! line up. The block's number is the one the server's `text_edit` takes,
//! since both read the same bytes with the same code.

use serde_json::{Value, json};

use pdfcraft_cos::Document;
use pdfcraft_edit::text::{TextBlock, TextLine, text_blocks, text_lines};

use crate::geometry::{Reach, View};

/// One line (a run of one style on one row) of a block, in view space.
#[derive(Clone, Debug, PartialEq)]
pub struct BlockLine {
    /// Where its text starts in the block's text, in UTF-16 units (the
    /// browser's string offsets).
    pub start: usize,
    pub text: String,
    /// The baseline point before each UTF-16 boundary of `text`, then after
    /// its last character: `text`'s UTF-16 length + 1 points. A caret at
    /// offset i stands on `stops[i]`.
    pub stops: Vec<[f64; 2]>,
    /// The unit vector from the baseline up the glyphs, in view space.
    pub up: [f64; 2],
    /// How far the glyphs reach above and below the baseline (view points;
    /// `down` negative): the caret's and the selection's height.
    pub ascent: f64,
    pub descent: f64,
    /// The box around its ink, from the font's glyph box.
    pub ink: [f64; 4],
    /// The font's resource name on the page, its name, and size (points).
    pub font: String,
    pub base_font: String,
    pub size: f64,
    pub bold: bool,
    pub italic: bool,
    pub color: [f64; 3],
}

/// One block of a page, in view space.
#[derive(Clone, Debug, PartialEq)]
pub struct Block {
    /// Its number on the page (0-based), as `text_edit`'s paragraph - 1.
    pub index: usize,
    /// The text the person edits: rows a wrap made are joined by a space,
    /// breaks that were there on purpose stay newlines (PdfCraft's
    /// `reflow_text`), so typing reflows the rows.
    pub text: String,
    /// The box PdfCraft gives the paragraph (its lines' typographic boxes).
    pub rect: [f64; 4],
    /// The box around its glyphs' ink: what the outlines are drawn outside.
    pub ink: [f64; 4],
    pub lines: Vec<BlockLine>,
    /// The baseline's turn, counterclockwise degrees.
    pub rotation: f64,
    /// Why the block cannot be edited in place, when it cannot (then the
    /// editor offers the plain editor sheet, or nothing).
    pub refused: Option<String>,
    pub invisible: bool,
}

impl Block {
    /// As the worker hands it to the page.
    pub fn json(&self) -> Value {
        json!({
            "index": self.index,
            "text": self.text,
            "rect": self.rect,
            "ink": self.ink,
            "rotation": self.rotation,
            "refused": self.refused,
            "invisible": self.invisible,
            "lines": self.lines.iter().map(BlockLine::json).collect::<Vec<_>>(),
        })
    }
}

impl BlockLine {
    pub fn json(&self) -> Value {
        json!({
            "start": self.start, "text": self.text, "stops": self.stops, "up": self.up,
            "ascent": self.ascent, "descent": self.descent, "ink": self.ink,
            "font": self.font, "baseFont": self.base_font, "size": self.size,
            "bold": self.bold, "italic": self.italic, "color": self.color,
        })
    }
}

/// The blocks of page `page` (0-based).
pub fn page_blocks(doc: &Document, page: usize) -> Result<Vec<Block>, String> {
    let view = View::of(doc, page)?;
    let lines = text_lines(doc, page).map_err(|e| e.to_string())?;
    let blocks = text_blocks(doc, page).map_err(|e| e.to_string())?;
    let resources = page_resources(doc, page);
    Ok(blocks.iter().enumerate().map(|(i, b)| block(doc, &resources, &view, &lines, b, i)).collect())
}

/// The page's resources (inherited ones resolved).
pub(crate) fn page_resources(doc: &Document, page: usize) -> pdfcraft_cos::Dict {
    pdfcraft_model::pages(doc).into_iter().nth(page).and_then(|p| p.dict.get(b"Resources").and_then(|r| doc.dict(r))).unwrap_or_default()
}

/// One block in view space. Its lines are those of its spans, in the
/// order of its text.
fn block(doc: &Document, resources: &pdfcraft_cos::Dict, view: &View, lines: &[TextLine], b: &TextBlock, index: usize) -> Block {
    // The editor's text is PdfCraft's `reflow_text`: rows a wrap made are
    // joined (by a space, or by nothing after a row that ends in one, and
    // a hyphen at a wrap is dropped), breaks made on purpose stay newlines.
    // The lines' spans are in `editor_text` (a newline between every two
    // rows), so each of its characters is mapped to where it went.
    let text = b.reflow_text.clone();
    let map = align(&b.editor_text, &text);
    let mut refused = None;
    let mut out = Vec::new();
    for (range, li) in &b.spans {
        let Some(line) = lines.get(*li) else { continue };
        let Some(span) = b.editor_text.get(range.clone()) else { continue };
        match line_geometry(doc, resources, view, line) {
            Ok((mut l, stops)) => {
                // The span's characters that stayed in the text, with their stops.
                let Some(at) = line.text.find(span) else {
                    refused.get_or_insert_with(|| "a line does not show its text".to_owned());
                    continue;
                };
                let first16 = utf16_len(&line.text[..at]);
                let mut kept = String::new();
                let mut kept_stops = Vec::new();
                let mut start = None;
                let mut k16 = first16;
                for (i, c) in span.char_indices() {
                    if let Some(to) = map.get(range.start + i).copied().flatten() {
                        start.get_or_insert(to);
                        kept.push(c);
                        for u in 0..c.len_utf16() {
                            kept_stops.push(stops[k16 + u]);
                        }
                    }
                    k16 += c.len_utf16();
                }
                let Some(start) = start else { continue };
                kept_stops.push(stops[k16]);
                l.start = utf16_len(&text[..start]);
                l.text = kept;
                l.stops = kept_stops.into_iter().map(|p| view.point(p)).collect();
                out.push(l);
            }
            Err(why) => {
                refused.get_or_insert(why);
            }
        }
    }
    if out.is_empty() && refused.is_none() {
        refused = Some("no text".into());
    }
    let ink = out.iter().map(|l| l.ink).reduce(union).unwrap_or([0.0; 4]);
    let rect = rect_in_view(view, b.rect);
    Block { index, text, rect, ink, lines: out, rotation: b.rotation, refused, invisible: b.invisible }
}

/// Where each character of `from` (by byte offset) went in `to`, which is
/// `from` with some newlines turned into spaces and some newlines and
/// hyphens before them left out (PdfCraft's reflow). `None` for a
/// character left out.
pub(crate) fn align(from: &str, to: &str) -> Vec<Option<usize>> {
    let mut map = vec![None; from.len() + 1];
    let mut j = 0;
    for (i, c) in from.char_indices() {
        let d = to[j..].chars().next();
        if d == Some(c) {
            map[i] = Some(j);
            j += c.len_utf8();
        } else if c == '\n' && d.is_some_and(char::is_whitespace) {
            map[i] = Some(j);
            j += d.map_or(0, char::len_utf8);
        }
        // Otherwise the reflow left it out (a newline after a space, a
        // hyphen at a wrap).
    }
    map[from.len()] = Some(j);
    map
}

/// A user-space box in view space.
pub(crate) fn rect_in_view(view: &View, r: [f64; 4]) -> [f64; 4] {
    let a = view.point([r[0], r[1]]);
    let c = view.point([r[2], r[3]]);
    [a[0].min(c[0]), a[1].min(c[1]), a[0].max(c[0]), a[1].max(c[1])]
}

/// The union of two boxes.
pub(crate) fn union(a: [f64; 4], b: [f64; 4]) -> [f64; 4] {
    [a[0].min(b[0]), a[1].min(b[1]), a[2].max(b[2]), a[3].max(b[3])]
}

/// The UTF-16 length of `s` (JavaScript's string length).
pub(crate) fn utf16_len(s: &str) -> usize {
    s.encode_utf16().count()
}

/// A line's reach and ink box, and the baseline point (user space) before
/// each UTF-16 boundary of its text and after its end. Refused when its
/// glyphs do not spell its text: right-to-left and visual-order text, read
/// in another order than drawn, and vertical text, whose pen runs down the
/// page. Those are left alone. The returned line's `text`, `start` and
/// `stops` are the whole line's; callers narrow them to what they show.
pub(crate) fn line_geometry(doc: &Document, resources: &pdfcraft_cos::Dict, view: &View, line: &TextLine) -> Result<(BlockLine, Vec<[f64; 2]>), String> {
    if line.glyphs.is_empty() {
        return Err("vertical text".into());
    }
    let drawn: String = line.glyphs.iter().map(|g| g.text.as_str()).collect();
    if drawn != line.text || line.text.chars().any(is_rtl) {
        return Err("text read in another order than it is drawn".into());
    }
    // Every UTF-16 boundary of the line's text, on its baseline.
    let mut all: Vec<[f64; 2]> = Vec::with_capacity(utf16_len(&line.text) + 1);
    for g in &line.glyphs {
        let n = utf16_len(&g.text);
        for i in 0..n {
            let t = i as f64 / n as f64;
            all.push([g.from[0] + (g.to[0] - g.from[0]) * t, g.from[1] + (g.to[1] - g.from[1]) * t]);
        }
    }
    all.push(line.glyphs.last().map_or([0.0; 2], |g| g.to));
    // The baseline's direction and the glyphs' up, in view space.
    let along = direction_of(line, view).unwrap_or_else(|| {
        let first = line.glyphs.first().map_or([0.0; 2], |g| g.from);
        let (a, b) = (view.point(first), view.point([first[0] + 1.0, first[1]]));
        norm([b[0] - a[0], b[1] - a[1]])
    });
    // View space has y down: up is the baseline's direction turned a
    // quarter counterclockwise on screen.
    let up = [along[1], -along[0]];
    let reach = Reach::of(doc, resources, &line.font);
    let size = view.length(line.size);
    let (ascent, descent) = (reach.up * size, reach.down * size);
    // The ink box: the baseline from the first stop (less the left reach)
    // to the last (plus the right reach), swept from descent to ascent.
    let (p0, p1) = (view.point(all[0]), view.point(all[all.len() - 1]));
    let left = [p0[0] + along[0] * reach.left * size, p0[1] + along[1] * reach.left * size];
    let right = [p1[0] + along[0] * reach.right * size, p1[1] + along[1] * reach.right * size];
    let corners = [left, right].into_iter().flat_map(|p| [[p[0] + up[0] * ascent, p[1] + up[1] * ascent], [p[0] + up[0] * descent, p[1] + up[1] * descent]]);
    let ink = corners.fold([f64::MAX, f64::MAX, f64::MIN, f64::MIN], |r, p| [r[0].min(p[0]), r[1].min(p[1]), r[2].max(p[0]), r[3].max(p[1])]);
    let l = BlockLine {
        start: 0,
        text: line.text.clone(),
        stops: Vec::new(),
        up,
        ascent,
        descent,
        ink,
        font: line.font.clone(),
        base_font: line.base_font.clone(),
        size,
        bold: line.bold,
        italic: line.italic,
        color: line.color,
    };
    Ok((l, all))
}

/// The line's baseline direction in view space, from its first and last
/// glyph (None for a line of one glyph, which has no length to read).
fn direction_of(line: &TextLine, view: &View) -> Option<[f64; 2]> {
    let (a, b) = (line.glyphs.first()?.from, line.glyphs.last()?.to);
    let (a, b) = (view.point(a), view.point(b));
    let d = [b[0] - a[0], b[1] - a[1]];
    (d[0].hypot(d[1]) > 1e-6).then(|| norm(d))
}

fn norm(d: [f64; 2]) -> [f64; 2] {
    let l = d[0].hypot(d[1]);
    if l > 1e-9 { [d[0] / l, d[1] / l] } else { [1.0, 0.0] }
}

/// Whether `c` is a right-to-left letter (Hebrew, Arabic and their
/// neighbours): such lines are drawn in visual order and left alone.
fn is_rtl(c: char) -> bool {
    matches!(c as u32, 0x0590..=0x08FF | 0xFB1D..=0xFDFF | 0xFE70..=0xFEFF | 0x10800..=0x10FFF | 0x1E800..=0x1EFFF)
}
