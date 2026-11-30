//! Where things are: user space to the page as displayed, and how far a
//! font's glyphs reach above and below their baseline.

use pdfcraft_cos::{Dict, Document};

/// One page as displayed: its visible region and its turn. Turns user
/// space (PDF points, y up, wherever the crop box sits) into view space
/// (points from the displayed page's top-left corner, y down), as pdf.js
/// and the server's `user_to_view` do.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct View {
    pub crop: [f64; 4],
    pub rotation: i64,
    pub user_unit: f64,
}

impl View {
    /// The view of page `page` (0-based).
    pub fn of(doc: &Document, page: usize) -> Result<Self, String> {
        let p = pdfcraft_model::pages(doc).into_iter().nth(page).ok_or_else(|| format!("there is no page {}", page + 1))?;
        Ok(Self { crop: p.crop(doc), rotation: p.rotation(doc), user_unit: p.user_unit(doc) })
    }

    /// The displayed size in points.
    pub fn size(&self) -> [f64; 2] {
        let [x0, y0, x1, y1] = self.crop;
        let (w, h) = ((x1 - x0) * self.user_unit, (y1 - y0) * self.user_unit);
        if self.rotation % 180 == 0 { [w, h] } else { [h, w] }
    }

    /// A user-space point in view space.
    pub fn point(&self, p: [f64; 2]) -> [f64; 2] {
        let [x0, y0, x1, y1] = self.crop;
        let u = self.user_unit;
        // Distances from the crop box's top-left corner, upright.
        let (dx, dy) = ((p[0] - x0) * u, (y1 - p[1]) * u);
        let (w, h) = ((x1 - x0) * u, (y1 - y0) * u);
        match self.rotation {
            90 => [h - dy, dx],
            180 => [w - dx, h - dy],
            270 => [dy, w - dx],
            _ => [dx, dy],
        }
    }

    /// A user-space distance in view points (rotation keeps lengths).
    pub fn length(&self, d: f64) -> f64 {
        d * self.user_unit
    }
}

/// How far a font's glyphs reach above (`up`, positive) and below (`down`,
/// negative) the baseline, per unit of font size, and how far past the
/// pen they may reach to the left and right (`left` ≤ 0, `right` ≥ 0, the
/// latter beyond the glyph's own advance).
///
/// This is where today's line boxes went wrong: they took the font
/// descriptor's /Ascent and /Descent, which are typographic line metrics,
/// not the extent of the glyphs: descenders of Libertinus and Liberation
/// reach below /Descent, so an outline drawn on that box ran through the
/// letters. The /FontBBox is the box every glyph of the program fits in
/// (ISO 32000-2 §9.8.1), so a box built from it encloses the ink; where a
/// font lacks one, or gives a nonsense one, the descriptor's metrics are
/// widened by a fifth of an em, which covers the descenders and accents of
/// ordinary text faces.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Reach {
    pub up: f64,
    pub down: f64,
    pub left: f64,
    pub right: f64,
}

impl Reach {
    /// The reach of font resource `name` in `resources` (a page's or a
    /// form's).
    pub fn of(doc: &Document, resources: &Dict, name: &str) -> Self {
        let fallback = Self { up: 1.1, down: -0.45, left: -0.1, right: 0.2 };
        let Some(font) = resources.get(b"Font").and_then(|f| doc.dict(f)).and_then(|fonts| fonts.get(name.as_bytes()).and_then(|f| doc.dict(f))) else {
            return fallback;
        };
        // Composite fonts keep their descriptor in the descendant.
        let descendant = font.get(b"DescendantFonts").and_then(|o| doc.resolve(o).as_array().and_then(|a| a.first().cloned())).and_then(|o| doc.dict(&o));
        let Some(descriptor) = descendant.as_ref().unwrap_or(&font).get(b"FontDescriptor").and_then(|d| doc.dict(d)) else {
            return fallback;
        };
        // Type 3 glyph units are the font matrix's; every other font's are thousandths.
        let num = |key: &[u8]| descriptor.get(key).and_then(|v| doc.resolve(v).as_f64()).filter(|v| v.is_finite());
        let bbox: Option<[f64; 4]> = descriptor.get(b"FontBBox").and_then(|b| {
            let b = doc.resolve(b);
            let a = b.as_array()?;
            let v: Vec<f64> = a.iter().filter_map(|x| doc.resolve(x).as_f64()).collect();
            (v.len() == 4 && v.iter().all(|x| x.is_finite())).then(|| [v[0].min(v[2]), v[1].min(v[3]), v[0].max(v[2]), v[1].max(v[3])])
        });
        let ascent = num(b"Ascent").unwrap_or(900.0).max(0.0);
        let descent = num(b"Descent").unwrap_or(-250.0).min(0.0);
        match bbox {
            // A believable box: taller than the descriptor's line, not absurd.
            Some([x0, y0, x1, y1]) if y1 > y0 && y1 - y0 < 4000.0 && y1 >= 300.0 => Self {
                up: (y1.max(ascent)) / 1000.0,
                down: (y0.min(descent)) / 1000.0,
                left: (x0.min(0.0)) / 1000.0,
                right: ((x1 - 1000.0).max(0.0).min(500.0)) / 1000.0,
            },
            _ => Self { up: ascent / 1000.0 + 0.2, down: descent / 1000.0 - 0.2, left: -0.1, right: 0.2 },
        }
    }
}
