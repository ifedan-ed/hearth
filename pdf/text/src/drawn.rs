//! What a draft looks like on the page, drawn by the PDF renderer itself.
//!
//! The editor shows a draft over the page drawn without the block. Its
//! glyphs are taken from the draft's own copy of the document, interpreted
//! by the renderer the page backgrounds are drawn with (hayro, through
//! craft-pdf): every glyph the rewrite wrote, in the font the file holds
//! (TrueType, OpenType, bare CFF, Type 1 or Type 3, subset or whole), with
//! the code the rewrite chose for it and in the colour the renderer gives
//! it (Separation and DeviceN inks through their tint transforms, ICC and
//! Lab spaces). Nothing is looked up again by character, so what is drawn
//! is what the saved page will show.
//!
//! Kept: glyphs whose origin lies in one of the draft's rows (each shape
//! says which), and filled paths that lie within the area the block and
//! the draft cover (the cover a rewrite of recognised text paints over the
//! scanned words). The rest of the page is already in the background.
//! What cannot be kept as a path (a Type 3 glyph drawn as an image mask)
//! leaves its row without shapes, and the editor then shows the page's own
//! text rather than a draft it cannot draw (web textedit/model.ts,
//! drawable).

use std::fmt::Write as _;
use std::sync::Arc;

use craft_pdf::interpret::font::Glyph;
use craft_pdf::interpret::{
    BlendMode, ClipPath, Context, Device, FillRule, GlyphDrawMode, Image, InterpreterCache, InterpreterSettings, Paint, PathDrawMode, RectExt, SoftMask,
    TransformExt,
};
use kurbo::{Affine, BezPath, PathEl, Point, Rect, Shape as _};

/// One shape of a draft: a path, its paint as RGBA (0 to 1), how it is
/// painted, and the draft row it belongs to (`None`: a cover).
///
/// The path is either written out in view space (points from the page's
/// top-left corner as displayed: Type 3 procedures, covers) or, for a
/// glyph of an outline font, an entry of the session's glyph table (the
/// glyph's outline in its own space, kept across drafts) placed by a
/// matrix: a paragraph of a thousand letters uses a few dozen outlines, and
/// each is read from the font program and written out once per block.
#[derive(Clone, Debug, PartialEq)]
pub struct Shape {
    pub path: Option<String>,
    pub glyph: Option<usize>,
    /// Glyph space to view space, `[a, b, c, d, e, f]` (SVG's matrix).
    pub matrix: [f64; 6],
    pub rgba: [f64; 4],
    /// The fill rule is even-odd (SVG's `evenodd`) rather than non-zero.
    pub even_odd: bool,
    /// Stroked (outline text, `2 Tr`'s outline, a stroked Type 3 path)
    /// with this line width in view space, rather than filled.
    pub stroke: Option<f64>,
    pub row: Option<usize>,
}

/// The most shapes one draft is drawn with: a block of several thousand
/// glyphs is drawn whole, a page of runaway Type 3 procedures is not.
const MAX_SHAPES: usize = 20_000;

/// The most outlines a glyph table keeps; past it, it starts again.
const MAX_GLYPHS: usize = 8_192;

/// The outlines of the glyphs a block's drafts have drawn, by font and
/// glyph (the font's object, so the same across the drafts' copies of
/// the file): SVG path data in glyph space.
#[derive(Default)]
pub struct Glyphs {
    index: std::collections::HashMap<(u128, u32), usize>,
    pub paths: Vec<String>,
}

/// The shapes of page `page` (0-based) of the PDF `bytes` that draw the
/// draft: glyphs whose origin lies inside one of `rows`, and filled paths
/// inside `area` (all view space, `[x0, y0, x1, y1]`). The whole file is
/// parsed and its fonts read again: the way for a draft whose rewrite
/// added resources (a stand-in face) the opened document lacks.
pub fn shapes_in(bytes: Arc<Vec<u8>>, page: usize, rows: &[Row], area: [f64; 4], glyphs: &mut Glyphs) -> Result<Vec<Shape>, String> {
    Renderer::open(bytes)?.shapes(page, None, rows, area, glyphs)
}

/// The renderer's reading of one version of the file, kept for a block's
/// drafts: the file is parsed once and each font read once, and a draft
/// is drawn by interpreting its page's new content with the page's own
/// resources (the rewrite adds objects only for a stand-in face, which
/// takes [`shapes_in`]). This keeps a keystroke's drawing to the glyphs of
/// one page, instead of parsing the whole file and every font's program
/// again.
pub struct Renderer {
    // Declared first: the cache borrows the document `owned` holds, and is
    // emptied before it is freed (Drop).
    cache: InterpreterCache<'static>,
    pdf: &'static craft_pdf::syntax::Pdf,
    owned: *mut craft_pdf::syntax::Pdf,
}

impl Renderer {
    /// Parses `bytes` (shared with the editor's document, not copied).
    pub fn open(bytes: Arc<Vec<u8>>) -> Result<Self, String> {
        let pdf = craft_pdf::open_with_options(bytes, None, &craft_pdf::OpenOptions::default()).map_err(|e| e.to_string())?;
        let owned = Box::into_raw(Box::new(pdf));
        // SAFETY: `owned` stays allocated until Drop, which first replaces
        // the only lasting borrower of it (`cache`; the contexts made from
        // it live within one call), then frees it. The reference is never
        // handed out beyond `self`.
        let pdf: &'static craft_pdf::syntax::Pdf = unsafe { &*owned };
        Ok(Self { cache: InterpreterCache::new(), pdf, owned })
    }

    /// The shapes of page `page` drawing the draft. `content`, when given,
    /// is the page's content after the rewrite, interpreted with the page's
    /// resources as this file has them; otherwise the page's own content.
    pub fn shapes(&mut self, page: usize, content: Option<&[u8]>, rows: &[Row], area: [f64; 4], glyphs: &mut Glyphs) -> Result<Vec<Shape>, String> {
        if glyphs.paths.len() > MAX_GLYPHS {
            *glyphs = Glyphs::default();
        }
        if rows.is_empty() {
            return Ok(Vec::new());
        }
        let pages = self.pdf.pages();
        let p = pages.get(page).ok_or_else(|| format!("there is no page {}", page + 1))?;
        // Annotations are not the page's text: only the page content is read.
        let settings = InterpreterSettings { render_annotations: false, ..InterpreterSettings::default() };
        let crop = p.intersected_crop_box().to_kurbo();
        let mut context = Context::new(p.initial_transform(true).to_kurbo(), crop, &self.cache, self.pdf.xref(), settings);
        let area = Rect::new(area[0], area[1], area[2], area[3]).inflate(3.0, 3.0);
        let mut device = Collector { rows, area, shapes: Vec::new(), type3: None, glyphs };
        match content {
            Some(ops) => craft_pdf::interpret::interpret(craft_pdf::syntax::content::TypedIter::new(ops), p.resources(), &mut context, &mut device),
            None => craft_pdf::interpret_page(p, &mut context, &mut device).map_err(|e| e.to_string())?,
        }
        Ok(device.shapes)
    }
}

impl Drop for Renderer {
    fn drop(&mut self) {
        // The cache, which borrows the document, goes first.
        self.cache = InterpreterCache::new();
        // SAFETY: `owned` came from Box::into_raw in `open` and is freed once.
        drop(unsafe { Box::from_raw(self.owned) });
    }
}

/// One draft row as the collector finds its glyphs: its ink box and the
/// pen's positions along its baseline (view space), where its glyphs start.
pub struct Row {
    pub ink: [f64; 4],
    pub stops: Vec<[f64; 2]>,
}

/// Keeps the shapes that draw the draft.
struct Collector<'r> {
    rows: &'r [Row],
    area: Rect,
    shapes: Vec<Shape>,
    /// Inside a Type 3 glyph's procedure: the glyph's row and paint (a
    /// procedure that sets no colour of its own, `d1`, paints in it).
    type3: Option<(Option<usize>, [f64; 4])>,
    glyphs: &'r mut Glyphs,
}

impl Collector<'_> {
    /// The draft row a glyph whose origin is `at` (view space) belongs to:
    /// the row with a pen position there (the engine's stops are where each
    /// glyph starts; two runs of one row touch, so boxes alone cannot tell
    /// them apart), else the row whose ink box holds it.
    fn row_of(&self, at: Point) -> Option<usize> {
        // Only rows whose box holds the point are searched (most glyphs of
        // the page lie in none).
        let boxed = |r: &Row| Rect::new(r.ink[0], r.ink[1], r.ink[2], r.ink[3]).inflate(1.0, 1.0).contains(at);
        let near = self
            .rows
            .iter()
            .enumerate()
            .filter(|(_, r)| boxed(r))
            // A row's last stop is where its pen ends, not a glyph's start: two runs of one row
            // touch there (a link and the full stop after it), and the glyph starting at that
            // point is the next run's.
            .flat_map(|(i, r)| r.stops[..r.stops.len().saturating_sub(1)].iter().map(move |s| (i, (s[0] - at.x).hypot(s[1] - at.y))))
            .filter(|(_, d)| *d < 0.5)
            .min_by(|a, b| a.1.total_cmp(&b.1));
        near.map(|(i, _)| i).or_else(|| self.rows.iter().position(boxed))
    }

    fn push(&mut self, path: &BezPath, rgba: [f64; 4], even_odd: bool, stroke: Option<f64>, row: Option<usize>) {
        if self.shapes.len() < MAX_SHAPES && !path.is_empty() {
            self.shapes.push(Shape { path: Some(svg(path)), glyph: None, matrix: [1.0, 0.0, 0.0, 1.0, 0.0, 0.0], rgba, even_odd, stroke, row });
        }
    }
}

/// A paint as RGBA (a pattern, which a draft never needs, as black).
fn rgba(paint: &Paint<'_>) -> [f64; 4] {
    match paint {
        Paint::Color(c) => c.to_rgba().components().map(f64::from),
        Paint::Pattern(_) => [0.0, 0.0, 0.0, 1.0],
    }
}

/// A line width in view space: `width` in the space `t` maps from (the
/// mean scale of the transform).
fn width_in(t: Affine, width: f32) -> f64 {
    let [a, b, c, d, _, _] = t.as_coeffs();
    f64::from(width).max(0.0) * (a * d - b * c).abs().sqrt()
}

impl<'a> Device<'a> for Collector<'_> {
    fn set_soft_mask(&mut self, _: Option<SoftMask<'a>>) {}
    fn set_blend_mode(&mut self, _: BlendMode) {}

    /// Inside a Type 3 glyph's procedure every path is the glyph's.
    /// Elsewhere only filled paths within the block's area are kept: the
    /// cover a rewrite of recognised text paints. A path reaching outside it
    /// (a page's background, a table's rules) is in the background picture.
    fn draw_path(&mut self, path: &BezPath, transform: Affine, paint: &Paint<'a>, mode: &PathDrawMode) {
        let shape = transform * path.clone();
        match self.type3 {
            Some((row, glyph_paint)) => {
                let colour = if matches!(paint, Paint::Pattern(_)) { glyph_paint } else { rgba(paint) };
                match mode {
                    PathDrawMode::Fill(rule) => self.push(&shape, colour, matches!(rule, FillRule::EvenOdd), None, row),
                    PathDrawMode::Stroke(s) => self.push(&shape, colour, false, Some(width_in(transform, s.line_width)), row),
                }
            }
            None => {
                let PathDrawMode::Fill(rule) = mode else { return };
                if self.area.contains_rect(shape.bounding_box()) {
                    self.push(&shape, rgba(paint), matches!(rule, FillRule::EvenOdd), None, None);
                }
            }
        }
    }

    fn push_clip_path(&mut self, _: &ClipPath) {}
    fn push_transparency_group(&mut self, _: f32, _: Option<SoftMask<'a>>, _: BlendMode) {}

    fn draw_glyph(&mut self, glyph: &Glyph<'a>, transform: Affine, glyph_transform: Affine, paint: &Paint<'a>, mode: &GlyphDrawMode) {
        // Invisible and clipping text draws nothing on the page.
        let stroke = match mode {
            GlyphDrawMode::Fill => None,
            GlyphDrawMode::Stroke(s) => Some(width_in(transform, s.line_width)),
            _ => return,
        };
        let row = match self.type3 {
            Some((row, _)) => row,
            None => {
                let at = (transform * glyph_transform) * Point::ORIGIN;
                match self.row_of(at) {
                    Some(r) => Some(r),
                    None => return,
                }
            }
        };
        match glyph {
            Glyph::Outline(g) => {
                if self.shapes.len() >= MAX_SHAPES {
                    return;
                }
                let key = (g.font_cache_key(), g.glyph_id().to_u32());
                let index = match self.glyphs.index.get(&key) {
                    Some(&i) => i,
                    None => {
                        let i = self.glyphs.paths.len();
                        self.glyphs.paths.push(svg(&g.outline()));
                        self.glyphs.index.insert(key, i);
                        i
                    }
                };
                // A space (or any glyph with nothing to draw) is no shape.
                if self.glyphs.paths[index].is_empty() {
                    return;
                }
                let m = (transform * glyph_transform).as_coeffs();
                // A glyph's stroke width is in view space; the matrix scales the
                // outline, so the width is given back in glyph space.
                let scale = (m[0] * m[3] - m[1] * m[2]).abs().sqrt().max(1e-9);
                self.shapes.push(Shape { path: None, glyph: Some(index), matrix: m, rgba: rgba(paint), even_odd: false, stroke: stroke.map(|w| w / scale), row });
            }
            Glyph::Type3(g) => {
                let outer = self.type3.replace((row, rgba(paint)));
                g.interpret(self, transform, glyph_transform, paint);
                self.type3 = outer;
            }
        }
    }

    /// Pictures (a Type 3 glyph drawn as an image mask among them) are not
    /// kept: such a row has no shapes, and the editor knows it cannot draw it.
    fn draw_image(&mut self, _: Image<'a, '_>, _: Affine) {}
    fn pop_clip_path(&mut self) {}
    fn pop_transparency_group(&mut self) {}
}

/// SVG path data for `path`, to a hundredth of a point (finer than any
/// screen draws a glyph at the zooms the workspace offers).
fn svg(path: &BezPath) -> String {
    let mut out = String::with_capacity(path.elements().len() * 16);
    let r = |v: f64| (v * 100.0).round() / 100.0;
    for el in path.elements() {
        let _ = match *el {
            PathEl::MoveTo(p) => write!(out, "M{} {}", r(p.x), r(p.y)),
            PathEl::LineTo(p) => write!(out, "L{} {}", r(p.x), r(p.y)),
            PathEl::QuadTo(a, p) => write!(out, "Q{} {} {} {}", r(a.x), r(a.y), r(p.x), r(p.y)),
            PathEl::CurveTo(a, b, p) => write!(out, "C{} {} {} {} {} {}", r(a.x), r(a.y), r(b.x), r(b.y), r(p.x), r(p.y)),
            PathEl::ClosePath => write!(out, "Z"),
        };
    }
    out
}

/// The box of a shape in view space (for tests: where a draft's ink is).
#[cfg(test)]
pub(crate) fn shape_box(s: &Shape, glyphs: &Glyphs) -> Option<[f64; 4]> {
    let d = match (&s.path, s.glyph) {
        (Some(d), _) => d.clone(),
        (None, Some(g)) => glyphs.paths.get(g)?.clone(),
        _ => return None,
    };
    let path = Affine::new(s.matrix) * BezPath::from_svg(&d).ok()?;
    let b = path.bounding_box();
    (b.width() > 0.0 || b.height() > 0.0).then_some([b.x0, b.y0, b.x1, b.y1])
}
