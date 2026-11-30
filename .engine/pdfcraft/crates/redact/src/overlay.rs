//! Prepare bounded redaction appearances before the document is changed.
//!
//! A mark's overlay text the standard fonts draw (Western European) is drawn in the mark's
//! standard face, as always. Other text (Yoruba's ẹ́, Arabic, Chinese...) is drawn from the faces
//! the program installed ([`pdfcraft_fonts::unicode_text`]: shaped, embedded as subsets with
//! `/ToUnicode`), through [`OverlayFaces`]: its fonts are built here as direct objects, before
//! anything changes, and stored once and added to the marked pages when the boxes are drawn.

use std::borrow::Cow;

use pdfcraft_fonts::unicode_text::{self, UnicodeWriter};

use super::{Mark, RedactError};

/// Overlay text drawn from the installed faces, on any of the pages being applied: one writer, so
/// a label repeated on many pages embeds its glyphs once.
pub(super) struct OverlayFaces {
    writer: UnicodeWriter<'static>,
}

impl OverlayFaces {
    /// A writer whose fonts are named apart from `taken` (the marked pages' own font names).
    pub(super) fn new(taken: &[&str]) -> Self {
        // The overlay content has its own byte budget; the writer's is that, in characters.
        OverlayFaces { writer: UnicodeWriter::with_limit(unicode_text::faces(), taken, MAX_BYTES) }
    }

    /// The fonts shown, as direct objects for [`unicode_text::store_fonts`]; empty when none was.
    pub(super) fn fonts(self) -> Result<pdfcraft_cos::Dict, RedactError> {
        let mut fonts = pdfcraft_cos::Dict::new();
        if self.writer.used() {
            self.writer.embed_direct(&mut fonts).map_err(|e| RedactError::Undrawable(e.message("the overlay text")))?;
        }
        Ok(fonts)
    }
}

/// Whether a mark's overlay text is drawn from the installed faces: the standard fonts can't draw
/// it (the apply step has checked that the faces can).
pub(super) fn by_faces(overlay: &str) -> bool {
    pdfcraft_fonts::first_undrawable(overlay).is_some()
}

/// Shared by every selected page, including fills, text and PDF operators.
pub(super) const MAX_BYTES: usize = 8 * 1024 * 1024;

struct Output<'a> {
    bytes: Vec<u8>,
    remaining: &'a mut usize,
}

impl Output<'_> {
    fn push(&mut self, bytes: impl AsRef<[u8]>) -> Result<(), RedactError> {
        let bytes = bytes.as_ref();
        let left = self.remaining.checked_sub(bytes.len()).ok_or(RedactError::OverlayLimit)?;
        self.bytes.try_reserve(bytes.len()).map_err(|_| RedactError::OverlayLimit)?;
        self.bytes.extend_from_slice(bytes);
        *self.remaining = left;
        Ok(())
    }
}

fn repeat_line(text: &str, across: f64, down: f64, remaining: usize) -> Result<(String, usize), RedactError> {
    // Check floating-point counts before casting, and the product before allocating.
    if !across.is_finite() || !down.is_finite() || across > remaining as f64 || down > remaining as f64 {
        return Err(RedactError::OverlayLimit);
    }
    let (across, down) = (across as usize, down as usize);
    let bytes = text.len().checked_add(1).and_then(|n| n.checked_mul(across)).and_then(|n| n.checked_sub(1));
    let bytes = bytes.filter(|n| *n <= remaining).ok_or(RedactError::OverlayLimit)?;
    let mut line = String::new();
    line.try_reserve_exact(bytes).map_err(|_| RedactError::OverlayLimit)?;
    for i in 0..across {
        if i > 0 {
            line.push(' ');
        }
        line.push_str(text);
    }
    Ok((line, down))
}

/// The boxes and overlay text of one page's `marks`, within `remaining` bytes, and whether any of
/// its text was drawn from `faces`.
pub(super) fn content(marks: &[&Mark], remaining: &mut usize, faces: &mut OverlayFaces) -> Result<(Vec<u8>, bool), RedactError> {
    let n = |v: f64| {
        let s = format!("{:.3}", v);
        s.trim_end_matches('0').trim_end_matches('.').to_string()
    };
    let mut c = Output { bytes: Vec::new(), remaining };
    let mut used_faces = false;
    for m in marks {
        let Some(fill) = m.fill else { continue };
        if !fill.iter().all(|v| v.is_finite()) || m.rects.iter().flatten().any(|v| !v.is_finite()) {
            return Err(RedactError::OverlayLimit);
        }
        c.push(format!("q {} {} {} rg\n", n(fill[0]), n(fill[1]), n(fill[2])))?;
        for r in &m.rects {
            let (w, h) = (r[2] - r[0], r[3] - r[1]);
            if !w.is_finite() || !h.is_finite() {
                return Err(RedactError::OverlayLimit);
            }
            c.push(format!("{} {} {} {} re f\n", n(r[0]), n(r[1]), n(w), n(h)))?;
        }
        c.push(b"Q\n")?;
        if m.overlay.is_empty() {
            continue;
        }
        if m.overlay.len() > *c.remaining {
            return Err(RedactError::OverlayLimit);
        }
        let look = &m.look;
        if !look.size.is_finite() || !look.color.iter().all(|v| v.is_finite()) {
            return Err(RedactError::OverlayLimit);
        }
        // Keep upstream's standard-14 metrics when preparing the bounded appearance.
        let (res, face) = match look.font {
            pdfcraft_annot::OverlayFont::Helvetica => ("PCHelv", pdfcraft_fonts::Std14::Helvetica),
            pdfcraft_annot::OverlayFont::Times => ("PCTimes", pdfcraft_fonts::Std14::TimesRoman),
            pdfcraft_annot::OverlayFont::Courier => ("PCCour", pdfcraft_fonts::Std14::Courier),
        };
        // Text the standard fonts can't draw: measured and shown as shaped from the installed faces.
        let shaped = by_faces(&m.overlay);
        used_faces |= shaped;
        let writer = std::cell::RefCell::new(&mut faces.writer);
        let width = |s: &str, size: f64| if shaped { writer.borrow_mut().width(s, size) } else { face.text_width(s, size) };
        let [cr, cg, cb] = look.color.map(|v| v.clamp(0.0, 1.0));
        for r in &m.rects {
            let (w, h) = (r[2] - r[0], r[3] - r[1]);
            let mut size = if look.size > 0.0 { look.size } else { (h * 0.7).min(12.0) };
            let tw = width(&m.overlay, size);
            if look.size <= 0.0 && tw > w - 2.0 && tw > 0.0 {
                size *= (w - 2.0).max(0.0) / tw;
            }
            if size < 2.0 {
                continue;
            }
            let (line, count) = if look.repeat {
                let unit = width(&format!("{} ", m.overlay), size).max(0.01);
                let across = ((w - 2.0) / unit).floor().max(1.0);
                let down = (h / (size * 1.2)).floor().max(1.0);
                let (line, count) = repeat_line(&m.overlay, across, down, *c.remaining)?;
                (Cow::Owned(line), count)
            } else {
                (Cow::Borrowed(m.overlay.as_str()), 1)
            };
            // Every row is identical: measure and encode it once, without a Vec of copies. A row
            // from the faces writes at least six bytes a character ("<XXXX>"): checked before it
            // is shaped, so a planted mark with a huge box can't make the writer shape megabytes.
            let encoded = if shaped { Vec::new() } else { pdfcraft_fonts::literal(&pdfcraft_fonts::win_ansi(&line)) };
            let row = if shaped { line.chars().count().saturating_mul(6) } else { encoded.len() };
            if row.checked_add(4).and_then(|n| n.checked_mul(count)).is_none_or(|n| n > *c.remaining) {
                return Err(RedactError::OverlayLimit);
            }
            let lw = width(&line, size);
            let x = match look.align {
                0 => r[0] + 1.0,
                2 => r[2] - 1.0 - lw,
                _ => r[0] + (w - lw) / 2.0,
            };
            let block = count as f64 * size * 1.2;
            let mut y = r[1] + (h + block) / 2.0 - size * 0.95;
            if !lw.is_finite() || !x.is_finite() || !y.is_finite() {
                return Err(RedactError::OverlayLimit);
            }
            if shaped {
                let failed = |e: unicode_text::TextError| RedactError::Undrawable(e.message("the overlay text"));
                let mut writer = writer.borrow_mut();
                let row = writer.shape(&line).map_err(failed)?;
                c.push(format!("q {} {} {} {} re W n BT {} {} {} rg\n", n(r[0]), n(r[1]), n(w), n(h), n(cr), n(cg), n(cb)))?;
                for _ in 0..count {
                    c.push(writer.show(&row, size, x, y).map_err(failed)?)?;
                    y -= size * 1.2;
                }
                c.push(b"ET Q\n")?;
                continue;
            }
            c.push(format!("q {} {} {} {} re W n BT {} {} {} rg /{res} {} Tf ", n(r[0]), n(r[1]), n(w), n(h), n(cr), n(cg), n(cb), n(size)))?;
            for _ in 0..count {
                c.push(format!("1 0 0 1 {} {} Tm ", n(x), n(y)))?;
                c.push(&encoded)?;
                c.push(b" Tj ")?;
                y -= size * 1.2;
            }
            c.push(b"ET Q\n")?;
        }
    }
    Ok((c.bytes, used_faces))
}
