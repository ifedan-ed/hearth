//! How far a font's glyphs reach above and below the baseline, read from the outlines of its
//! embedded program rather than from the `/FontDescriptor`.
//!
//! A descriptor's `/Ascent` and `/Descent` are often the whole face's box (Office writes Calibri's
//! as 1.026 and -0.312 em, Cambria Math's as 3.1 and -2.5), taller than the line spacing, so a
//! glyph box built from them reaches into the lines above and below. Redaction hit-tests glyphs
//! with such boxes: marking one line then removed letters of its neighbours that nothing covered
//! (HUD-52517, the MMWR's footnotes). The outlines say where ink can be: every point of every
//! glyph, control points included, lies between the two numbers returned here, so a box built
//! from them still holds all of each glyph's ink.

use pdfcraft_cos::{DecodeBudget, Dict, Document, Object};
use skrifa::raw::TableProvider as _;
use skrifa::{GlyphId, MetadataProvider as _};

use super::{MAX_SFNT, dict};

/// More glyphs than this are not drawn one by one (a CFF program; TrueType's boxes are read from
/// the `glyf` headers whatever their number): the face then keeps its descriptor's metrics.
const MAX_DRAWN: u32 = 8192;

/// The lowest and highest point (in text space per unit of font size, as [`super::Metrics`]'s
/// `descent` and `ascent`) that any glyph of `font`'s embedded program reaches, or `None` when
/// there is no program this can read (a Type 1 `/FontFile`, a standard face, a Type 3 font), it
/// has more glyphs than are drawn here, or no glyph draws anything. The program is decoded
/// against `budget`.
pub fn ink_extent_within(doc: &Document, font: &Dict, budget: &mut DecodeBudget) -> Option<[f64; 2]> {
    let descendant = dict(doc, font.get(b"DescendantFonts").and_then(|o| doc.resolve(o).as_array().and_then(|a| a.first()).cloned()).as_ref());
    let descriptor = dict(doc, descendant.as_ref().unwrap_or(font).get(b"FontDescriptor"))?;
    for key in [b"FontFile2".as_slice(), b"FontFile3".as_slice()] {
        let Some(object) = descriptor.get(key) else { continue };
        let object = doc.resolve(object);
        let Object::Stream(stream) = object.as_ref() else { continue };
        let bytes = budget.decode_stages_within(doc, stream, MAX_SFNT).ok()?;
        return match skrifa::FontRef::from_index(&bytes, 0) {
            Ok(face) => sfnt_extent(&face),
            // `/FontFile3` with `/Subtype /Type1C` or `/CIDFontType0C`: a bare CFF program.
            Err(_) => cff_extent(&bytes),
        };
    }
    None
}

/// An OpenType or TrueType program: the `glyf` headers' boxes, or the CFF outlines drawn.
fn sfnt_extent(face: &skrifa::FontRef<'_>) -> Option<[f64; 2]> {
    let upem = f64::from(face.head().ok()?.units_per_em());
    let count = u32::from(face.maxp().ok()?.num_glyphs());
    if upem <= 0.0 {
        return None;
    }
    let mut ink = Ink::default();
    if let Ok(glyf) = face.glyf() {
        let loca = face.loca(None).ok()?;
        for gid in 0..count {
            // A subset keeps the ids of the glyphs it drops, empty: they draw nothing.
            if let Ok(Some(glyph)) = loca.get_glyf(GlyphId::new(gid), &glyf) {
                ink.reach(f64::from(glyph.y_min()));
                ink.reach(f64::from(glyph.y_max()));
            }
        }
    } else {
        if count > MAX_DRAWN {
            return None;
        }
        let outlines = face.outline_glyphs();
        let settings = || skrifa::outline::DrawSettings::unhinted(skrifa::instance::Size::unscaled(), skrifa::instance::LocationRef::default());
        for gid in 0..count {
            if let Some(glyph) = outlines.get(GlyphId::new(gid)) {
                let _ = glyph.draw(settings(), &mut ink);
            }
        }
    }
    ink.extent(upem)
}

/// A bare CFF program, drawn at 1000 units per em through its font matrix.
fn cff_extent(bytes: &[u8]) -> Option<[f64; 2]> {
    use skrifa::raw::ps::cff::CffFontRef;
    const EM: f32 = 1000.0;
    let font = CffFontRef::new(bytes, 0, None).ok()?;
    let count = font.num_glyphs();
    if count > MAX_DRAWN {
        return None;
    }
    let mut ink = Ink::default();
    let mut subfonts = std::collections::HashMap::new();
    for gid in (0..count).map(GlyphId::new) {
        let Some(index) = font.subfont_index(gid) else { continue };
        let subfont = subfonts.entry(index).or_insert_with(|| font.subfont(index, &[]).ok());
        if let Some(subfont) = subfont.as_ref() {
            let _ = font.draw(subfont, gid, &[], Some(EM), &mut ink);
        }
    }
    ink.extent(f64::from(EM))
}

/// The vertical reach of the points drawn, in font units.
#[derive(Default)]
struct Ink {
    low: Option<f64>,
    high: Option<f64>,
}

impl Ink {
    fn reach(&mut self, y: f64) {
        if y.is_finite() {
            self.low = Some(self.low.map_or(y, |l| l.min(y)));
            self.high = Some(self.high.map_or(y, |h| h.max(y)));
        }
    }

    /// In units of the em, `None` when nothing was drawn or nothing has height.
    fn extent(&self, units_per_em: f64) -> Option<[f64; 2]> {
        let (low, high) = (self.low?, self.high?);
        (high > low).then(|| [low / units_per_em, high / units_per_em])
    }
}

/// A curve stays inside the hull of its points, so its control points are counted as reached:
/// the extent may be a little taller than the ink, never shorter.
impl skrifa::outline::OutlinePen for Ink {
    fn move_to(&mut self, _x: f32, y: f32) {
        self.reach(f64::from(y));
    }

    fn line_to(&mut self, _x: f32, y: f32) {
        self.reach(f64::from(y));
    }

    fn quad_to(&mut self, _cx0: f32, cy0: f32, _x: f32, y: f32) {
        self.reach(f64::from(cy0));
        self.reach(f64::from(y));
    }

    fn curve_to(&mut self, _cx0: f32, cy0: f32, _cx1: f32, cy1: f32, _x: f32, y: f32) {
        self.reach(f64::from(cy0));
        self.reach(f64::from(cy1));
        self.reach(f64::from(y));
    }

    fn close(&mut self) {}
}
