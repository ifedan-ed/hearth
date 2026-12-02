//! Compare files: the text differences between two open documents, a report, and the
//! differences marked as comments in the newer one.

use std::collections::HashMap;
use std::sync::Arc;

use pdfcraft_cos::ObjRef;

pub use pdfcraft_compare::{Change, Comparison, Kind, Side};
// How far Office export reads into form XObjects; `OfficeExport::truncated_pages` lists the pages
// that draw more.
pub use pdfcraft_edit::{MAX_FORM_DEPTH, MAX_FORM_VISITS};

use crate::{DocId, Edit, EditError, Markup, NewAnnotation, NoteIcon, Session, Shape};

/// Most bytes of encoded pictures one Office export prepares, counting each image object once
/// (the Word and PowerPoint writers keep at most 512 MiB of them as well).
pub const MAX_EXPORT_IMAGE_BYTES: usize = 512 << 20;

/// Acrobat's compare colours: replaced blue, inserted green, deleted red.
pub fn colour(kind: Kind) -> crate::Rgb {
    match kind {
        Kind::Replaced => [0.2, 0.45, 0.95],
        Kind::Inserted => [0.2, 0.75, 0.3],
        Kind::Deleted => [0.9, 0.25, 0.25],
    }
}

impl crate::Document {
    /// Standards ▸ Verify PDF/A: the rules the document breaks for `level`.
    pub fn pdfa_verify(&self, level: pdfcraft_preflight::Level) -> Vec<pdfcraft_preflight::Issue> {
        self.editor.as_ref().map(|e| pdfcraft_preflight::verify(&e.cos, level)).unwrap_or_default()
    }

    /// The standards the document declares (Standards panel).
    pub fn standards(&self) -> pdfcraft_preflight::Declared {
        self.editor.as_ref().map(|e| pdfcraft_preflight::declared(&e.cos)).unwrap_or_default()
    }

    /// Every word of the document in reading order, with page and box.
    pub fn words(&self) -> Vec<pdfcraft_compare::Word> {
        let config = pdfcraft_render::RenderConfig { password: self.password.as_deref().map(Arc::from), ..Default::default() };
        let mut r = pdfcraft_render::PageRenderer::new(self.bytes.clone(), config);
        let mut out = Vec::new();
        for (page, info) in self.info.pages.iter().enumerate() {
            let res = r.render(pdfcraft_render::RenderRequest { page, kind: pdfcraft_render::RequestKind::Text, scale: 1.0, ..Default::default() });
            if let Some(t) = res.text {
                out.extend(crate::js::page_words(&t, info).into_iter().map(|(text, rect)| pdfcraft_compare::Word { text, page, rect }));
            }
        }
        out
    }
}

impl Session {
    /// Compare files: the text differences from document `old` to document `new`. The result
    /// carries both documents' text, so both must allow copying it.
    pub fn compare(&self, old: DocId, new: DocId) -> Result<Comparison, EditError> {
        let a = self.get(old).ok_or(EditError::NoDocument)?;
        let b = self.get(new).ok_or(EditError::NoDocument)?;
        a.check_copying()?;
        b.check_copying()?;
        Ok(pdfcraft_compare::compare(&a.words(), &b.words()))
    }

    /// [`Session::compare`], keeping the changes on `pages` of `new` (0-based; empty: every page).
    pub fn compare_pages(&self, old: DocId, new: DocId, pages: &[usize]) -> Result<Comparison, EditError> {
        let mut c = self.compare(old, new)?;
        if !pages.is_empty() {
            c.changes.retain(|ch| pages.iter().any(|page| (ch.new.page..=ch.new.last_page).contains(page)));
        }
        Ok(c)
    }

    /// Visual compare: regions where page n of `new` looks different from page n of `old`
    /// (rendered at `dpi`), as (page, user-space box in `new`).
    pub fn compare_visual(&self, old: DocId, new: DocId, dpi: f32) -> Result<Vec<(usize, [f64; 4])>, EditError> {
        let a = self.get(old).ok_or(EditError::NoDocument)?;
        let b = self.get(new).ok_or(EditError::NoDocument)?;
        let renderer = |d: &crate::Document| {
            pdfcraft_render::PageRenderer::new(
                d.bytes.clone(),
                pdfcraft_render::RenderConfig { password: d.password.as_deref().map(Arc::from), ..Default::default() },
            )
        };
        let (mut ra, mut rb) = (renderer(a), renderer(b));
        let scale = dpi.clamp(18.0, 150.0) / 72.0;
        let mut out = Vec::new();
        for (page, info) in b.info.pages.iter().enumerate().take(a.info.pages.len()) {
            let req = pdfcraft_render::RenderRequest { page, scale, ..Default::default() };
            let (x, y) = (ra.render(req), rb.render(req));
            if x.error.is_some() || y.error.is_some() {
                continue;
            }
            let s = y.width as f32 / info.width.max(1e-3);
            for r in pdfcraft_compare::visual_regions((&y.rgba, y.width, y.height), (&x.rgba, x.width, x.height), 24) {
                let p = info.view_to_user(r[0] as f32 / s, r[1] as f32 / s);
                let q = info.view_to_user(r[2] as f32 / s, r[3] as f32 / s);
                out.push((page, [p[0].min(q[0]) as f64, p[1].min(q[1]) as f64, p[0].max(q[0]) as f64, p[1].max(q[1]) as f64]));
            }
        }
        Ok(out)
    }

    /// The compare report as a new PDF (not opened).
    pub fn compare_report(&self, old: DocId, new: DocId) -> Result<Arc<Vec<u8>>, EditError> {
        self.compare_report_of(old, new, &[])
    }

    /// [`Session::compare_report`] of the changes on `pages` ([`Session::compare_pages`]).
    pub fn compare_report_of(&self, old: DocId, new: DocId, pages: &[usize]) -> Result<Arc<Vec<u8>>, EditError> {
        let c = self.compare_pages(old, new, pages)?;
        let name = |id| self.get(id).map(|d| d.name.clone()).unwrap_or_default();
        self.create_report("Compare Report", &pdfcraft_compare::report(&c, &name(old), &name(new)))
    }

    /// Mark the differences in `new` as comments: highlights over replaced and inserted text
    /// (blue, green) and a note where text was deleted (red), authored "Compare". One undoable
    /// step; returns how many comments were added.
    pub fn mark_differences(&mut self, old: DocId, new: DocId) -> Result<usize, EditError> {
        self.mark_differences_of(old, new, &[])
    }

    /// [`Session::mark_differences`] of the changes on `pages` ([`Session::compare_pages`]).
    pub fn mark_differences_of(&mut self, old: DocId, new: DocId, pages: &[usize]) -> Result<usize, EditError> {
        let c = self.compare_pages(old, new, pages)?;
        let mut edits = Vec::new();
        for ch in &c.changes {
            let color = colour(ch.kind);
            let contents = match ch.kind {
                Kind::Replaced => format!("Replaced: \"{}\" with \"{}\"", ch.old.text, ch.new.text),
                Kind::Inserted => format!("Inserted: \"{}\"", ch.new.text),
                Kind::Deleted => format!("Deleted: \"{}\"", ch.old.text),
            };
            // A change across a page break is highlighted on each of its pages with the lines
            // that are there (each rectangle on its own page), not all on the first.
            let mut shapes: Vec<(usize, Shape)> = Vec::new();
            if ch.new.rects.is_empty() {
                let Some(r) = ch.new.near else { continue };
                shapes.push((ch.new.page, Shape::Note { at: [r[0], r[3]], icon: NoteIcon::Note }));
            } else {
                let mut pages: Vec<usize> = ch.new.rect_pages.clone();
                pages.dedup();
                for page in pages {
                    let quads = ch
                        .new
                        .rects
                        .iter()
                        .zip(&ch.new.rect_pages)
                        .filter(|(_, p)| **p == page)
                        .map(|(r, _)| [r[0], r[3], r[2], r[3], r[0], r[1], r[2], r[1]])
                        .collect();
                    shapes.push((page, Shape::TextMarkup { kind: Markup::Highlight, quads }));
                }
            }
            for (page, shape) in shapes {
                let mut style = crate::Style::default_for(&shape);
                style.color = color;
                edits.push(Edit::AddAnnotation(NewAnnotation { page, shape, style, contents: contents.clone(), author: "Compare".into() }));
            }
        }
        let n = edits.len();
        if n > 0 {
            self.apply(new, Edit::Batch { label: "Mark differences".into(), edits })?;
        }
        Ok(n)
    }
}

/// Export a PDF ▸ Word, PowerPoint, HTML or RTF.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum OfficeFormat {
    Docx,
    Pptx,
    Html,
    /// CSS-free HTML that preserves text and inline images but drops colours and layout styling.
    HtmlSimple,
    Rtf,
    Markdown,
}

impl OfficeFormat {
    pub fn extension(self) -> &'static str {
        match self {
            OfficeFormat::Docx => "docx",
            OfficeFormat::Pptx => "pptx",
            OfficeFormat::Html => "html",
            OfficeFormat::HtmlSimple => "html",
            OfficeFormat::Rtf => "rtf",
            OfficeFormat::Markdown => "md",
        }
    }

    pub fn from_extension(ext: &str) -> Option<OfficeFormat> {
        match ext.to_ascii_lowercase().as_str() {
            "docx" => Some(OfficeFormat::Docx),
            "pptx" => Some(OfficeFormat::Pptx),
            "html" | "htm" => Some(OfficeFormat::Html),
            "rtf" => Some(OfficeFormat::Rtf),
            "md" | "markdown" => Some(OfficeFormat::Markdown),
            _ => None,
        }
    }
}

/// A Word, PowerPoint, HTML, RTF or Markdown export ([`crate::Document::export_office_checked`]).
#[derive(Clone, Debug, Default, PartialEq)]
pub struct OfficeExport {
    /// The exported file.
    pub bytes: Vec<u8>,
    /// Pages (0-based) that draw forms nested deeper than [`MAX_FORM_DEPTH`] or more of them
    /// than [`MAX_FORM_VISITS`], or pictures past [`MAX_EXPORT_IMAGE_BYTES`] or past what one export
    /// may decode: export stops reading there to stay bounded on hostile files, so the text and images of those forms, or
    /// those pictures, are missing from `bytes`. RTF also lists the pages that lost a picture to
    /// its own limits (it repeats a picture's data at every placement) or one whose rotation it
    /// couldn't bake in; their other content is kept. A picture no format can encode (a JPX image,
    /// say) is left out of every format without being listed.
    pub truncated_pages: Vec<usize>,
}

/// An image object prepared for Office export: its file extension and encoded bytes, or why it is
/// left out (`Err(true)`: past [`MAX_EXPORT_IMAGE_BYTES`], or what the export may decode;
/// `Err(false)`: it can't be encoded).
type PreparedImage = Result<(&'static str, Arc<[u8]>), bool>;

/// Displayed points per user-space unit on `info`'s page (`/UserUnit`), 1 when the page has no
/// usable size.
pub(crate) fn display_unit(info: &pdfcraft_render::PageInfo) -> f64 {
    let crop_width = f64::from(info.crop[2] - info.crop[0]);
    let display_width = f64::from(if info.rotation.is_multiple_of(180) { info.width } else { info.height });
    if crop_width > 0.0 && crop_width.is_finite() && display_width.is_finite() { display_width / crop_width } else { 1.0 }
}

/// Bold and italic as a font's name says them (`Arial-BoldItalicMT`).
pub(crate) fn weight_and_slant(base_font: &str) -> (bool, bool) {
    let f = base_font.to_ascii_lowercase();
    (f.contains("bold") || f.contains("black") || f.contains("heavy"), f.contains("italic") || f.contains("oblique"))
}

impl crate::Document {
    /// The pages as paragraphs and images (for Word, HTML and RTF export), including what
    /// form XObjects draw.
    pub fn export_pages(&self) -> Vec<pdfcraft_export::Page> {
        self.export_pages_checked(true, MAX_EXPORT_IMAGE_BYTES).0
    }

    /// [`Self::export_pages`], and the pages whose forms were left partly unread or whose
    /// pictures went past `image_budget` bytes ([`OfficeExport::truncated_pages`]). Without
    /// `images` no picture is prepared.
    pub(crate) fn export_pages_checked(&self, images: bool, image_budget: usize) -> (Vec<pdfcraft_export::Page>, Vec<usize>) {
        let Some(editor) = self.editor.as_ref() else { return (Vec::new(), Vec::new()) };
        self.export_pages_within(images, image_budget, &mut pdfcraft_cos::ImageBudget::new(&editor.cos))
    }

    /// [`Self::export_pages_checked`], its pictures decoded within `image_work`, which is shared
    /// by the whole export: a picture past it is left out like one past `image_budget`.
    pub(crate) fn export_pages_within(
        &self,
        images: bool,
        image_budget: usize,
        image_work: &mut pdfcraft_cos::ImageBudget,
    ) -> (Vec<pdfcraft_export::Page>, Vec<usize>) {
        let Some(cos) = self.editor.as_ref().map(|e| &e.cos) else { return (Vec::new(), Vec::new()) };
        let mut truncated = Vec::new();
        // Each image object is encoded once and shared by every place that draws it.
        let mut encoded: HashMap<ObjRef, PreparedImage> = HashMap::new();
        let mut image_bytes = image_budget;
        let pages = self
            .info
            .pages
            .iter()
            .enumerate()
            .map(|(i, info)| {
                // Export uses the visible page in points, y up. Raw PDF coordinates include
                // CropBox offsets and precede /Rotate and /UserUnit.
                let visible_rect = |r: [f64; 4]| {
                    let a = info.user_to_view(r[0] as f32, r[1] as f32);
                    let b = info.user_to_view(r[2] as f32, r[3] as f32);
                    [a[0].min(b[0]) as f64, (info.height - a[1].max(b[1])) as f64, a[0].max(b[0]) as f64, (info.height - a[1].min(b[1])) as f64]
                };
                let unit = display_unit(info);
                let reading = pdfcraft_edit::reading_blocks_checked(cos, i).unwrap_or_default();
                let forms_unread = reading.truncated;
                let row_rects = reading.row_rects;
                // Every upright row of the page, to measure each block's text column by.
                let all_rows: Vec<[f64; 4]> =
                    reading.blocks.iter().zip(&row_rects).filter(|(b, _)| b.rotation.abs() < 0.1).flat_map(|(_, r)| r.iter().copied()).collect();
                let blocks = reading
                    .blocks
                    .into_iter()
                    .enumerate()
                    .filter(|(_, b)| !b.text.trim().is_empty())
                    .flat_map(|(k, b)| {
                        let (bold, italic) = weight_and_slant(&b.base_font);
                        // `text` is trimmed; the editor text keeps the source's own spaces.
                        let space_around = [b.editor_text.starts_with(char::is_whitespace), b.editor_text.ends_with(char::is_whitespace)];
                        let rows = row_rects.get(k).map(Vec::as_slice).unwrap_or_default();
                        let pieces = if b.rotation.abs() < 0.1 { reading_pieces(&b.editor_text, rows, column_width(rows, &all_rows)) } else { None };
                        let rotation = b.rotation - f64::from(info.rotation);
                        let (font, size, color) = (b.base_font.clone(), b.size * unit, b.color);
                        let one = |text: String, rect: [f64; 4], last: Option<[f64; 4]>, around: [bool; 2]| pdfcraft_export::Block {
                            space_around: around,
                            font: font.clone(),
                            text,
                            rect: visible_rect(rect),
                            last_row: last.map(visible_rect),
                            size,
                            bold,
                            italic,
                            color,
                            rotation,
                        };
                        match pieces {
                            Some(pieces) => pieces.into_iter().map(|p| one(p.text, p.rect, p.last_row, [false; 2])).collect::<Vec<_>>(),
                            None => {
                                let last = (rows.len() > 1).then(|| rows.last().copied()).flatten();
                                vec![one(b.text, b.rect, last, space_around)]
                            }
                        }
                    })
                    .collect();
                let placed = if images { pdfcraft_edit::reading_images(cos, i).unwrap_or_default() } else { Vec::new() };
                let mut over_budget = false;
                let images = placed
                    .iter()
                    .filter_map(|im| {
                        let object = im.object?;
                        let prepared = encoded.entry(object).or_insert_with(|| {
                            let refused = image_work.refused();
                            let (ext, bytes) =
                                pdfcraft_create::image_file_within(cos, object, &mut *image_work).map_err(|_| image_work.refused() > refused)?;
                            image_bytes = image_bytes.checked_sub(bytes.len()).ok_or(true)?;
                            Ok((if ext == "jpg" { "jpg" } else { "png" }, Arc::from(bytes)))
                        });
                        over_budget |= matches!(prepared, Err(true));
                        let (ext, bytes) = prepared.clone().ok()?;
                        Some(pdfcraft_export::Image {
                            ext,
                            bytes,
                            rect: visible_rect(im.rect),
                            size: [im.matrix[0].hypot(im.matrix[1]) * unit, im.matrix[2].hypot(im.matrix[3]) * unit],
                            rotation: im.matrix[1].atan2(im.matrix[0]).to_degrees() - f64::from(info.rotation),
                        })
                    })
                    .collect();
                if forms_unread || over_budget {
                    truncated.push(i);
                }
                // The page colour (Edit a PDF ▸ Background, a producer's page fill) for formats that keep one.
                let background = pdfcraft_edit::page_background(cos, i).ok().flatten();
                // The ruled lines tell a drawn table from text that merely lines up (#5149).
                let rules = pdfcraft_edit::page_rules(cos, i).unwrap_or_default().into_iter().map(visible_rect).collect();
                pdfcraft_export::Page { width: info.width as f64, height: info.height as f64, blocks, images, background, rules }
            })
            .collect();
        (pages, truncated)
    }

    /// The document as a Word, PowerPoint, HTML or RTF file.
    pub fn export_office(&self, format: OfficeFormat) -> Vec<u8> {
        self.export_office_checked(format).bytes
    }

    /// [`Self::export_office`], and the pages whose text it had to leave out
    /// ([`OfficeExport::truncated_pages`]).
    pub fn export_office_checked(&self, format: OfficeFormat) -> OfficeExport {
        self.export_office_titled(format, None)
    }

    /// [`Self::export_office_checked`], titled `untitled` when the PDF names no title of its own
    /// (`/Title`): the name a caller knows the document by. Without it the file's own name is
    /// used, which for a copy staged under a working name ("in.pdf") titled every export "in".
    pub fn export_office_titled(&self, format: OfficeFormat, untitled: Option<&str>) -> OfficeExport {
        // Markdown leaves pictures out.
        let (pages, mut truncated_pages) = self.export_pages_checked(!matches!(format, OfficeFormat::Markdown), MAX_EXPORT_IMAGE_BYTES);
        let title = self
            .info
            .title
            .clone()
            .filter(|t| !t.trim().is_empty())
            .or_else(|| untitled.map(str::to_owned))
            .unwrap_or_else(|| self.name.trim_end_matches(".pdf").to_string());
        // Word and HTML name the document's language (`/Lang`), so spelling is checked in it.
        let language = self.initial_view().language;
        let bytes = match format {
            OfficeFormat::Docx => pdfcraft_export::docx_with_language(&pages, &title, language.as_deref()),
            OfficeFormat::Pptx => pdfcraft_export::pptx(&pages, &title),
            OfficeFormat::Html => pdfcraft_export::html_with_language(&pages, &title, language.as_deref()).into_bytes(),
            OfficeFormat::HtmlSimple => pdfcraft_export::html_simple_with_language(&pages, &title, language.as_deref()).into_bytes(),
            OfficeFormat::Rtf => {
                let (rtf, omitted) = pdfcraft_export::rtf_with_title_checked(&pages, &title);
                truncated_pages.extend(omitted);
                truncated_pages.sort_unstable();
                truncated_pages.dedup();
                rtf.into_bytes()
            }
            OfficeFormat::Markdown => pdfcraft_export::markdown(&pages).into_bytes(),
        };
        OfficeExport { bytes, truncated_pages }
    }
}

/// Hearth patch (0019): the width of the text column a block's rows sit in, which is what a
/// row ending short is measured against. It is the width most of the page's rows across that
/// column reach (the 80th percentile of the widths of the rows that overlap the block sideways
/// by at least half of the narrower): a letter's body for its signature lines, one column of a
/// two-column page for that column's paragraphs (a heading across both columns is one row
/// among many and does not widen it).
fn column_width(rows: &[[f64; 4]], page_rows: &[[f64; 4]]) -> f64 {
    let Some(span) = rows.iter().copied().reduce(|u, r| [u[0].min(r[0]), 0.0, u[2].max(r[2]), 0.0]) else {
        return 0.0;
    };
    let mut widths: Vec<f64> = page_rows
        .iter()
        .filter(|r| {
            let overlap = r[2].min(span[2]) - r[0].max(span[0]);
            overlap > 0.0 && overlap >= 0.5 * (r[2] - r[0]).min(span[2] - span[0])
        })
        .map(|r| r[2] - r[0])
        .collect();
    if widths.is_empty() {
        return 0.0;
    }
    widths.sort_by(f64::total_cmp);
    widths[((widths.len() - 1) as f64 * 0.8).round() as usize]
}

/// One paragraph (or block of separate lines) of a reading block, for export.
struct Piece {
    text: String,
    rect: [f64; 4],
    last_row: Option<[f64; 4]>,
}

/// Hearth patch (0019): a reading block cut where its layout says paragraphs end. After a row
/// that ends well short of its text column ([`column_width`]; under three quarters of it) comes
/// a new paragraph when the step to the next row is wider by a seventh than the block's
/// narrowest row step, and after any row when it is wider by two fifths (a date, then a
/// greeting, then a letter's first paragraph, set with Word's space after each). A run of rows that all end short of the column (under three fifths: a
/// signature block's name and titles, an address) keeps its rows as separate lines. `None`
/// when nothing is to be cut or kept apart (a paragraph of full rows, or rows the editor's text
/// does not match one for one): the block stays as reading gave it.
fn reading_pieces(editor_text: &str, rows: &[[f64; 4]], column: f64) -> Option<Vec<Piece>> {
    let texts: Vec<&str> = editor_text.split('\n').collect();
    if rows.len() < 2 || texts.len() != rows.len() || column <= 0.0 {
        return None;
    }
    let width = |r: &[f64; 4]| r[2] - r[0];
    let short = |r: &[f64; 4]| width(r) < column * 0.75;
    let line = |r: &[f64; 4]| width(r) < column * 0.6;
    // The step from row i to row i + 1 (rows run top to bottom; y is up).
    let step = |i: usize| rows[i][1] - rows[i + 1][1];
    // The block's row step inside a paragraph: its narrowest step down.
    let tight = (0..rows.len() - 1).map(step).fold(f64::INFINITY, f64::min);
    // Rows that overlap or share a band give no step to measure by: nothing is cut.
    if tight.is_nan() || tight <= 0.0 {
        return None;
    }
    // Where a new paragraph starts: after a short row whose step down is wider than that by a
    // seventh (Word's space after a paragraph), or after any row whose step down is wider by
    // two fifths (a gap no line spacing makes).
    let mut starts = vec![0usize];
    if rows.len() > 2 {
        for (i, row) in rows.iter().enumerate().take(rows.len() - 1) {
            if (short(row) && step(i) > tight * (1.0 + 1.0 / 7.0)) || step(i) > tight * 1.4 {
                starts.push(i + 1);
            }
        }
    }
    let lines_block = rows.len() >= 2 && rows.iter().all(line);
    if starts.len() == 1 && !lines_block {
        return None;
    }
    starts.push(rows.len());
    let pieces = starts
        .windows(2)
        .map(|w| {
            let (a, b) = (w[0], w[1]);
            let part = &rows[a..b];
            // Rows that all end short are separate lines; a paragraph's rows read on.
            let separate = part.len() > 1 && part.iter().all(line);
            let mut text = String::new();
            for (k, t) in texts[a..b].iter().enumerate() {
                let t = t.trim();
                if k > 0 {
                    if separate {
                        text.push('\n');
                    } else if text.ends_with('-') && t.starts_with(char::is_lowercase) {
                        text.pop();
                    } else {
                        text.push(' ');
                    }
                }
                text.push_str(t);
            }
            let rect = part.iter().fold(part[0], |u, r| [u[0].min(r[0]), u[1].min(r[1]), u[2].max(r[2]), u[3].max(r[3])]);
            Piece { text, rect, last_row: (part.len() > 1).then(|| part[part.len() - 1]) }
        })
        .collect();
    Some(pieces)
}

/// Hearth patch (0019): how reading blocks are cut into a letter's paragraphs and lines.
#[cfg(test)]
mod reading_pieces_tests {
    use super::reading_pieces;

    /// Rows of the given widths, top to bottom, each `steps[i]` below the one before it.
    fn rows(widths: &[f64], steps: &[f64]) -> Vec<[f64; 4]> {
        let mut y = 700.0;
        widths
            .iter()
            .enumerate()
            .map(|(i, w)| {
                if i > 0 {
                    y -= steps[i - 1];
                }
                [72.0, y - 10.0, 72.0 + w, y]
            })
            .collect()
    }

    #[test]
    fn a_date_and_greeting_spaced_off_the_paragraph_are_their_own() {
        // Date, greeting, then three rows of a paragraph: Word's space after each short row.
        let r = rows(&[90.0, 110.0, 460.0, 460.0, 200.0], &[22.0, 22.0, 14.0, 14.0]);
        let p = reading_pieces("12 March 2026\nDear Dr Adeyemi,\nThe committee\nreviewed it\nand agreed.", &r, 460.0).unwrap();
        let texts: Vec<&str> = p.iter().map(|x| x.text.as_str()).collect();
        assert_eq!(texts, ["12 March 2026", "Dear Dr Adeyemi,", "The committee reviewed it and agreed."]);
    }

    #[test]
    fn a_signature_block_keeps_its_lines() {
        let r = rows(&[110.0, 150.0, 120.0], &[14.0, 14.0]);
        let p = reading_pieces("Ngozi Okafor\nDirector of Programmes\nThe Garden Trust", &r, 460.0).unwrap();
        assert_eq!(p.len(), 1);
        assert_eq!(p[0].text, "Ngozi Okafor\nDirector of Programmes\nThe Garden Trust");
    }

    #[test]
    fn a_justified_paragraph_stays_whole() {
        // Full rows and a short last row, evenly spaced: nothing to cut.
        let r = rows(&[460.0, 460.0, 460.0, 180.0], &[14.0, 14.0, 14.0]);
        assert!(reading_pieces("a b\nc d\ne f\ng", &r, 460.0).is_none());
    }

    #[test]
    fn paragraphs_spaced_apart_are_cut_after_their_short_last_rows() {
        let r = rows(&[460.0, 200.0, 460.0, 300.0], &[14.0, 22.0, 14.0]);
        let p = reading_pieces("one two\nthree.\nfour five\nsix.", &r, 460.0).unwrap();
        let texts: Vec<&str> = p.iter().map(|x| x.text.as_str()).collect();
        assert_eq!(texts, ["one two three.", "four five six."]);
        assert!(p[0].last_row.is_some());
    }

    #[test]
    fn a_column_is_measured_by_the_rows_across_it() {
        // Two columns of 220pt rows and a heading across both: the left column is 220 wide.
        let mut page: Vec<[f64; 4]> = (0..20).map(|i| [72.0, 600.0 - 12.0 * i as f64, 292.0, 610.0 - 12.0 * i as f64]).collect();
        page.extend((0..20).map(|i| [312.0, 600.0 - 12.0 * i as f64, 532.0, 610.0 - 12.0 * i as f64]));
        page.push([72.0, 650.0, 500.0, 666.0]);
        let left = &page[0..4];
        assert_eq!(super::column_width(left, &page), 220.0);
    }

    #[test]
    fn a_word_split_by_a_hyphen_is_joined() {
        let r = rows(&[460.0, 200.0, 460.0, 300.0], &[14.0, 22.0, 14.0]);
        let p = reading_pieces("the commit-\ntee.\nfour\nsix.", &r, 460.0).unwrap();
        assert_eq!(p[0].text, "the committee.");
    }
}
