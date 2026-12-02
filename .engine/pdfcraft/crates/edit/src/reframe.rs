//! Turning a page's content by any angle and fitting pages to a sheet of paper (A4, Letter).
//!
//! Both put the page's whole drawing under one transformation and move everything else that is
//! placed on the page by its coordinates with it, so links, comments, form fields and bookmarks
//! keep pointing at what they pointed at:
//!
//! - Content: one small stream before the page's own (`q`, the matrix, and a clip to the box the
//!   page showed, so nothing it hid comes into view) and one after it (`Q`). The page's own
//!   streams stay as they are, byte for byte. A `Q` too many in them meets a spare `q` instead of
//!   ours, and a `q` or marked-content sequence they leave open is closed at the end.
//! - Patterns: a pattern the page's own content paints with is laid out in the page's default
//!   space, not the space a `cm` sets (§8.7.2), so each gets a copy with the matrix after its own
//!   `/Matrix`, in the page's own resources. Patterns inside forms follow the form, as the rest.
//! - Annotations: links, markup, shapes and the rest turn with the page: their box becomes the box
//!   around the turned one, their points (quadrilaterals, ink, vertices, lines) turn, and so does
//!   their appearance, through its form's `/Matrix`. Form fields, pop-ups and annotations flagged
//!   NoRotate stay upright and only move to where the page took them (a field stays one a person
//!   can type into); NoZoom ones keep their size.
//! - Destinations that name a changed page (bookmarks, links on any page, named destinations,
//!   the open action) have their coordinates mapped.
//! - A turn keeps the page's boxes. A fit makes the media box the sheet (in the page's own
//!   orientation), drops the crop box, and maps the bleed, trim and art boxes onto the sheet.
//!
//! The rotation of the page itself (`/Rotate`) is untouched: a turn by a right angle that should
//! turn the sheet too is `rotate_pages`.

use std::collections::{HashMap, HashSet};

use kurbo::{Affine, Point};
use pdfcraft_cos::{Dict, Document, ObjRef, Object, Stream};

use crate::EditError;
use crate::place::{check, contents, page_list};

/// What to do to the pages.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Reframe {
    /// Turn the content clockwise, as the page is displayed, by `degrees` around the centre of
    /// the visible area. `shrink` scales it down just enough that the whole turned page stays
    /// inside the box; without it the corners are cut off.
    Turn { degrees: f64, shrink: bool },
    /// Scale the visible area to a sheet `width` x `height` points (given either way round: the
    /// page's own orientation decides), centred. `fill` covers the whole sheet, cutting off what
    /// overflows; without it the whole page shows, with bands on two sides.
    Fit { width: f64, height: f64, fill: bool },
}

/// The widest turn asked for, either way.
const MAX_DEGREES: f64 = 360.0;
/// A sheet's sides, in points: an inch to 200 inches, as PDF allows.
const MIN_SHEET: f64 = 72.0;
const MAX_SHEET: f64 = 14_400.0;
/// Annotation flags (ISO 32000-2 §12.5.3, Table 167).
const NO_ZOOM: i64 = 8;
const NO_ROTATE: i64 = 16;
/// Destination name trees and outlines deeper than this are not followed (cycles, abuse).
const MAX_DEPTH: usize = 64;

/// What one page gets: the matrix from its old user space to the new one, and its new media box
/// when it changes size.
struct Plan {
    page: ObjRef,
    matrix: Affine,
    /// The visible area before, in user space: the clip, and the centre a destination's
    /// missing coordinate is taken from.
    crop: [f64; 4],
    media: Option<[f64; 4]>,
}

/// Turn or fit `pages` (0-based). Every page is planned before anything changes, so a refusal
/// leaves the document as it was.
pub fn reframe_pages(doc: &mut Document, pages: &[usize], how: Reframe) -> Result<(), EditError> {
    let all = page_list(doc);
    check(pages, all.len())?;
    validate(how)?;
    let mut plans: Vec<Plan> = Vec::new();
    let mut seen = HashSet::new();
    for &i in pages {
        let page = &all[i];
        if !seen.insert(page.obj) {
            continue;
        }
        let crop = page.crop(doc);
        let (matrix, media) = match how {
            Reframe::Turn { degrees, shrink } => (turn_matrix(crop, degrees, shrink), None),
            Reframe::Fit { width, height, fill } => {
                let u = page.user_unit(doc);
                let (m, media) = fit_matrix(crop, width / u, height / u, fill);
                (m, Some(media))
            }
        };
        plans.push(Plan { page: page.obj, matrix, crop, media });
    }
    for (plan, &i) in plans.iter().zip(pages) {
        let page = &page_list(doc)[i];
        wrap_content(doc, page, plan)?;
        move_patterns(doc, page, plan.matrix)?;
        move_annotations(doc, page, plan.matrix)?;
        if let Some(media) = plan.media {
            set_boxes(doc, page, plan.matrix, media)?;
        }
        // A stored thumbnail shows the page as it was.
        doc.update_dict(plan.page, |d| {
            d.remove(b"Thumb");
        })?;
    }
    let maps: HashMap<ObjRef, (Affine, [f64; 4])> = plans.iter().map(|p| (p.page, (p.matrix, p.crop))).collect();
    map_destinations(doc, &maps)
}

fn validate(how: Reframe) -> Result<(), EditError> {
    match how {
        Reframe::Turn { degrees, .. } => {
            if !degrees.is_finite() || degrees.abs() > MAX_DEGREES {
                return Err(EditError::Invalid(format!("turn by at most {MAX_DEGREES} degrees either way")));
            }
            if (degrees / 360.0).fract().abs() < 1e-9 {
                return Err(EditError::Invalid("a turn by a whole circle changes nothing".into()));
            }
        }
        Reframe::Fit { width, height, .. } => {
            let ok = |v: f64| v.is_finite() && (MIN_SHEET..=MAX_SHEET).contains(&v);
            if !ok(width) || !ok(height) {
                return Err(EditError::Invalid(format!("a sheet is {MIN_SHEET} to {MAX_SHEET} points each way")));
            }
        }
    }
    Ok(())
}

/// The turn of `crop`'s content clockwise by `degrees` about its centre (user space has y up,
/// so clockwise is kurbo's negative angle), scaled down to keep the whole turned box inside
/// when `shrink`.
fn turn_matrix(crop: [f64; 4], degrees: f64, shrink: bool) -> Affine {
    let (w, h) = (crop[2] - crop[0], crop[3] - crop[1]);
    let centre = Point::new((crop[0] + crop[2]) / 2.0, (crop[1] + crop[3]) / 2.0);
    let (sin, cos) = degrees.to_radians().sin_cos();
    let k = if shrink {
        let (bw, bh) = (w * cos.abs() + h * sin.abs(), w * sin.abs() + h * cos.abs());
        (w / bw).min(h / bh).min(1.0)
    } else {
        1.0
    };
    Affine::translate(centre.to_vec2()) * Affine::scale(k) * Affine::rotate(-degrees.to_radians()) * Affine::translate(-centre.to_vec2())
}

/// The fit of `crop` to a `sw` x `sh` sheet (user units, either way round) and the sheet's box:
/// a landscape page gets a landscape sheet, centred, scaled to show all of it or, with `fill`,
/// to cover the sheet.
fn fit_matrix(crop: [f64; 4], sw: f64, sh: f64, fill: bool) -> (Affine, [f64; 4]) {
    let (w, h) = (crop[2] - crop[0], crop[3] - crop[1]);
    let (long, short) = (sw.max(sh), sw.min(sh));
    let (sw, sh) = if w > h { (long, short) } else { (short, long) };
    let k = if fill { (sw / w).max(sh / h) } else { (sw / w).min(sh / h) };
    let centre = Point::new((crop[0] + crop[2]) / 2.0, (crop[1] + crop[3]) / 2.0);
    let m = Affine::translate((sw / 2.0, sh / 2.0)) * Affine::scale(k) * Affine::translate(-centre.to_vec2());
    (m, [0.0, 0.0, sw, sh])
}

/// A number as content operators write it: six decimals, no trailing zeros.
fn num(v: f64) -> String {
    let s = format!("{v:.6}");
    let s = s.trim_end_matches('0').trim_end_matches('.');
    if s == "-0" || s.is_empty() { "0".into() } else { s.into() }
}

/// The page's own content under the plan's matrix, clipped to the area it showed.
fn wrap_content(doc: &mut Document, page: &pdfcraft_model::Page, plan: &Plan) -> Result<(), EditError> {
    let list = contents(doc, page)?;
    let depth = Depth::of(doc, &list);
    let c = plan.matrix.as_coeffs();
    let [x0, y0, x1, y1] = plan.crop;
    let mut open = format!(
        "q\n{} {} {} {} {} {} cm\n{} {} {} {} re W n\n",
        num(c[0]),
        num(c[1]),
        num(c[2]),
        num(c[3]),
        num(c[4]),
        num(c[5]),
        num(x0),
        num(y0),
        num(x1 - x0),
        num(y1 - y0)
    );
    // Spare levels for the `Q`s the content has too many of: they pop these, never ours.
    open.push_str(&"q\n".repeat(depth.spare));
    // The leading end of line ends a comment the content may leave open.
    let mut close = String::from("\n");
    close.push_str(&"EMC\n".repeat(depth.marked));
    close.push_str(&"Q\n".repeat(depth.closing()));
    let mut list2 = Vec::with_capacity(list.len() + 2);
    list2.push(Object::Ref(doc.add(Object::Stream(Stream::from_raw(Dict::new(), open.into_bytes())))));
    list2.extend(list);
    list2.push(Object::Ref(doc.add(Object::Stream(Stream::from_raw(Dict::new(), close.into_bytes())))));
    doc.update_dict(page.obj, |d| d.set(b"Contents".to_vec(), Object::Array(list2)))?;
    Ok(())
}

/// How the page's content leaves the graphics state stack: the `Q`s it has beyond its `q`s at
/// its lowest (`spare`), where it ends relative to where it began, and the marked-content
/// sequences it leaves open.
struct Depth {
    spare: usize,
    end: i64,
    marked: usize,
}

impl Depth {
    /// Read from the page's streams joined (an operator may not span two, but a `q` in one and
    /// its `Q` in another is normal). A stream that does not decode draws nothing and counts
    /// nothing.
    fn of(doc: &Document, list: &[Object]) -> Depth {
        let data: Vec<Vec<u8>> = list
            .iter()
            .filter_map(|o| match &*doc.resolve(o) {
                Object::Stream(s) => s.decoded().ok(),
                _ => None,
            })
            .collect();
        let parsed = pdfcraft_content::Pieces::join(&data).parse();
        let (mut depth, mut low, mut marked) = (0i64, 0i64, 0i64);
        for op in &parsed.ops {
            match op.op.as_slice() {
                b"q" => depth += 1,
                b"Q" => {
                    depth -= 1;
                    low = low.min(depth);
                }
                b"BMC" | b"BDC" => marked += 1,
                b"EMC" => marked = (marked - 1).max(0),
                _ => {}
            }
        }
        Depth { spare: usize::try_from(-low).unwrap_or(0), end: depth, marked: usize::try_from(marked).unwrap_or(0) }
    }

    /// The `Q`s that bring the stack back to where it was before our `q`: ours, the spares, and
    /// whatever the content left open.
    fn closing(&self) -> usize {
        usize::try_from(1 + self.spare as i64 + self.end).unwrap_or(1).max(1)
    }
}

/// The page's own patterns, laid out again under `m` (see the module doc): copies, in a copy of
/// the page's resources, as another page or a form may share them.
fn move_patterns(doc: &mut Document, page: &pdfcraft_model::Page, m: Affine) -> Result<(), EditError> {
    let Some(mut res) = page.dict.get(b"Resources").map(|r| doc.resolve(r)).and_then(|r| r.as_dict().cloned()) else { return Ok(()) };
    let Some(patterns) = res.get(b"Pattern").map(|p| doc.resolve(p)).and_then(|p| p.as_dict().cloned()) else { return Ok(()) };
    let mut moved = Dict::new();
    for (name, entry) in patterns.iter() {
        let obj = doc.resolve(entry);
        let matrix = |d: &Dict| {
            let own = d
                .get(b"Matrix")
                .map(|v| doc.resolve(v))
                .and_then(|v| {
                    let n: Vec<f64> = v.as_array()?.iter().filter_map(|x| doc.resolve(x).as_f64()).collect();
                    <[f64; 6]>::try_from(n).ok()
                })
                .map_or(Affine::IDENTITY, Affine::new);
            Object::Array((m * own).as_coeffs().iter().map(|v| Object::Real(*v)).collect())
        };
        let copy = match &*obj {
            Object::Stream(st) => {
                let mut dict = st.dict.clone();
                dict.set(b"Matrix".to_vec(), matrix(&st.dict));
                Object::Ref(doc.add(Object::Stream(Stream { dict, raw: st.raw.clone() })))
            }
            Object::Dict(d) => {
                let mut d2 = d.clone();
                d2.set(b"Matrix".to_vec(), matrix(d));
                Object::Ref(doc.add(Object::Dict(d2)))
            }
            _ => entry.clone(),
        };
        moved.set(name.clone(), copy);
    }
    res.set(b"Pattern".to_vec(), Object::Dict(moved));
    doc.update_dict(page.obj, |d| d.set(b"Resources".to_vec(), Object::Dict(res)))?;
    Ok(())
}

/// A rectangle from an array of four numbers, normalised.
fn rect_of(doc: &Document, o: Option<&Object>) -> Option<[f64; 4]> {
    let o = doc.resolve(o?);
    let v: Vec<f64> = o.as_array()?.iter().filter_map(|x| doc.resolve(x).as_f64()).collect();
    let [a, b, c, d] = <[f64; 4]>::try_from(v).ok()?;
    [a, b, c, d].iter().all(|x| x.is_finite()).then(|| [a.min(c), b.min(d), a.max(c), b.max(d)])
}

fn rect_obj(r: [f64; 4]) -> Object {
    Object::Array(r.iter().map(|v| Object::Real(*v)).collect())
}

/// The box around `r` after `m`.
fn bbox(m: Affine, r: [f64; 4]) -> [f64; 4] {
    let pts = [(r[0], r[1]), (r[2], r[1]), (r[2], r[3]), (r[0], r[3])].map(|(x, y)| m * Point::new(x, y));
    let xs = pts.map(|p| p.x);
    let ys = pts.map(|p| p.y);
    let min = |a: [f64; 4]| a.iter().copied().fold(f64::INFINITY, f64::min);
    let max = |a: [f64; 4]| a.iter().copied().fold(f64::NEG_INFINITY, f64::max);
    [min(xs), min(ys), max(xs), max(ys)]
}

/// Whether `m` turns (anything but scaling and moving).
fn turns(m: Affine) -> bool {
    let c = m.as_coeffs();
    c[1].abs() > 1e-9 || c[2].abs() > 1e-9
}

/// `m`'s scale, for a box that keeps its shape (an upright field).
fn scale_of(m: Affine) -> f64 {
    m.determinant().abs().sqrt()
}

/// Move every annotation of the page with the content (see the module doc).
fn move_annotations(doc: &mut Document, page: &pdfcraft_model::Page, m: Affine) -> Result<(), EditError> {
    let obj = doc.get(page.obj);
    let Some(annots) = obj.as_dict().and_then(|d| d.get(b"Annots")).cloned() else { return Ok(()) };
    let (holder, list) = match &annots {
        Object::Ref(r) => (Some(*r), doc.get(*r).as_array().cloned().unwrap_or_default()),
        Object::Array(a) => (None, a.clone()),
        _ => return Ok(()),
    };
    let mut direct_changed = false;
    let mut out = Vec::with_capacity(list.len());
    for entry in list {
        match entry {
            Object::Ref(r) => {
                let current = doc.get(r);
                if let Some(d) = current.as_dict() {
                    let moved = moved_annotation(doc, d, m)?;
                    doc.update_dict(r, |x| *x = moved)?;
                }
                out.push(Object::Ref(r));
            }
            Object::Dict(d) => {
                out.push(Object::Dict(moved_annotation(doc, &d, m)?));
                direct_changed = true;
            }
            other => out.push(other),
        }
    }
    if direct_changed {
        match holder {
            Some(r) => doc.set_existing(r, Object::Array(out))?,
            None => doc.update_dict(page.obj, |d| d.set(b"Annots".to_vec(), Object::Array(out)))?,
        }
    }
    Ok(())
}

/// One annotation's dictionary after the page moved under `m`.
fn moved_annotation(doc: &mut Document, d: &Dict, m: Affine) -> Result<Dict, EditError> {
    let mut d = d.clone();
    let Some(rect) = rect_of(doc, d.get(b"Rect")) else { return Ok(d) };
    let flags = d.get(b"F").and_then(|f| doc.resolve(f).as_int()).unwrap_or(0);
    let subtype = d.name(b"Subtype").unwrap_or_default().to_vec();
    let upright = matches!(subtype.as_slice(), b"Widget" | b"Popup") || flags & NO_ROTATE != 0;
    let fixed_size = flags & NO_ZOOM != 0;
    let new_rect = if upright || fixed_size {
        let (w, h) = (rect[2] - rect[0], rect[3] - rect[1]);
        let k = if fixed_size { 1.0 } else { scale_of(m) };
        if subtype == b"Widget" || subtype == b"Popup" {
            // A field or pop-up goes where its centre went.
            let c = m * Point::new((rect[0] + rect[2]) / 2.0, (rect[1] + rect[3]) / 2.0);
            [c.x - w * k / 2.0, c.y - h * k / 2.0, c.x + w * k / 2.0, c.y + h * k / 2.0]
        } else {
            // NoRotate and NoZoom annotations hang from their upper-left corner (§12.5.3).
            let c = m * Point::new(rect[0], rect[3]);
            [c.x, c.y - h * k, c.x + w * k, c.y]
        }
    } else {
        bbox(m, rect)
    };
    // The points a viewer redraws the annotation from move with the page.
    for key in [&b"QuadPoints"[..], b"Vertices", b"L", b"CL"] {
        if let Some(v) = d.get(key).map(|v| doc.resolve(v)) {
            if let Some(arr) = v.as_array() {
                d.set(key.to_vec(), Object::Array(points(doc, arr, m)));
            }
        }
    }
    if let Some(ink) = d.get(b"InkList").map(|v| doc.resolve(v)) {
        if let Some(paths) = ink.as_array() {
            let moved = paths.iter().map(|p| doc.resolve(p).as_array().map_or_else(|| p.clone(), |a| Object::Array(points(doc, a, m)))).collect();
            d.set(b"InkList".to_vec(), Object::Array(moved));
        }
    }
    if turns(m) && !upright && !fixed_size {
        turn_appearances(doc, &mut d, rect, m)?;
    }
    d.set(b"Rect".to_vec(), rect_obj(new_rect));
    Ok(d)
}

/// Pairs of numbers moved by `m`; anything that is not a number pair is kept.
fn points(doc: &Document, arr: &[Object], m: Affine) -> Vec<Object> {
    let nums: Vec<Option<f64>> = arr.iter().map(|o| doc.resolve(o).as_f64()).collect();
    if arr.len() % 2 != 0 || nums.iter().any(Option::is_none) {
        return arr.to_vec();
    }
    nums.chunks(2)
        .flat_map(|p| {
            let q = m * Point::new(p[0].unwrap_or_default(), p[1].unwrap_or_default());
            [Object::Real(q.x), Object::Real(q.y)]
        })
        .collect()
}

/// Turn the annotation's appearances with the page. A viewer draws an appearance by mapping its
/// box, through its `/Matrix`, onto the annotation's rectangle by scaling and moving only
/// (§12.5.5). So each appearance form gets the old mapping's scale and the page's turn after its
/// own matrix; mapped onto the new rectangle (the box around the turned one) it then lands where
/// the turned page put it. Appearances are copied, never changed in place: another annotation,
/// on a page left as it was, may share one.
fn turn_appearances(doc: &mut Document, d: &mut Dict, rect: [f64; 4], m: Affine) -> Result<(), EditError> {
    let Some(ap) = d.get(b"AP").map(|a| doc.resolve(a)) else { return Ok(()) };
    let Some(ap) = ap.as_dict().cloned() else { return Ok(()) };
    let c = m.as_coeffs();
    let linear = Affine::new([c[0], c[1], c[2], c[3], 0.0, 0.0]);
    let mut out = ap.clone();
    for key in [&b"N"[..], b"R", b"D"] {
        let Some(entry) = ap.get(key).cloned() else { continue };
        let value = match &*doc.resolve(&entry) {
            Object::Stream(_) => turned_form(doc, &entry, rect, linear),
            Object::Dict(states) => {
                let mut s = states.clone();
                for (state, form) in states.iter() {
                    if let Some(t) = turned_form(doc, form, rect, linear) {
                        s.set(state.clone(), t);
                    }
                }
                Some(Object::Dict(s))
            }
            _ => None,
        };
        if let Some(v) = value {
            out.set(key.to_vec(), v);
        }
    }
    d.set(b"AP".to_vec(), Object::Dict(out));
    Ok(())
}

/// A copy of the appearance form `form` drawn turned by `linear` into an annotation that was
/// `rect`; `None` when it is not a form with a box.
fn turned_form(doc: &mut Document, form: &Object, rect: [f64; 4], linear: Affine) -> Option<Object> {
    let obj = doc.resolve(form);
    let Object::Stream(s) = &*obj else { return None };
    let bb = rect_of(doc, s.dict.get(b"BBox"))?;
    let own = s
        .dict
        .get(b"Matrix")
        .map(|v| doc.resolve(v))
        .and_then(|v| {
            let n: Vec<f64> = v.as_array()?.iter().filter_map(|x| doc.resolve(x).as_f64()).collect();
            <[f64; 6]>::try_from(n).ok()
        })
        .map_or(Affine::IDENTITY, Affine::new);
    let shown = bbox(own, bb);
    let (bw, bh) = (shown[2] - shown[0], shown[3] - shown[1]);
    if bw <= 0.0 || bh <= 0.0 {
        return None;
    }
    let fit = Affine::scale_non_uniform((rect[2] - rect[0]) / bw, (rect[3] - rect[1]) / bh);
    let matrix = (linear * fit * own).as_coeffs();
    let mut dict = s.dict.clone();
    dict.set(b"Matrix".to_vec(), Object::Array(matrix.iter().map(|v| Object::Real(*v)).collect()));
    let copy = Stream { dict, raw: s.raw.clone() };
    Some(Object::Ref(doc.add(Object::Stream(copy))))
}

/// A fitted page's boxes: the media box is the sheet, the crop box goes (the whole sheet shows),
/// and the bleed, trim and art boxes are where they landed on it.
fn set_boxes(doc: &mut Document, page: &pdfcraft_model::Page, m: Affine, media: [f64; 4]) -> Result<(), EditError> {
    let mut boxes = Vec::new();
    for key in [&b"BleedBox"[..], b"TrimBox", b"ArtBox"] {
        if let Some(r) = rect_of(doc, page.dict.get(key)) {
            let b = bbox(m, r);
            let clipped = [b[0].max(media[0]), b[1].max(media[1]), b[2].min(media[2]), b[3].min(media[3])];
            boxes.push((key, (clipped[2] > clipped[0] && clipped[3] > clipped[1]).then_some(clipped)));
        }
    }
    // A crop box inherited from the page tree would come back once removed: the page then
    // gets one of its own, the sheet.
    let own_dict = doc.get(page.obj);
    let inherits_crop = own_dict.as_dict().is_some_and(|d| d.get(b"CropBox").is_none()) && page.dict.get(b"CropBox").is_some();
    doc.update_dict(page.obj, |d| {
        d.set(b"MediaBox".to_vec(), rect_obj(media));
        if inherits_crop {
            d.set(b"CropBox".to_vec(), rect_obj(media));
        } else {
            d.remove(b"CropBox");
        }
        for (key, value) in boxes {
            match value {
                Some(r) => d.set(key.to_vec(), rect_obj(r)),
                None => {
                    d.remove(key);
                }
            }
        }
    })?;
    Ok(())
}

/// Map every destination that names a changed page: the outline's, those of link annotations
/// and actions on every page, the named ones, and the open action.
fn map_destinations(doc: &mut Document, maps: &HashMap<ObjRef, (Affine, [f64; 4])>) -> Result<(), EditError> {
    let mut seen = HashSet::new();
    let Some(root) = doc.root() else { return Ok(()) };
    let catalog = doc.get(root).as_dict().cloned().unwrap_or_default();
    // The outline, item by item (iterative, cycle-safe).
    if let Some(top) = catalog.reference(b"Outlines") {
        let mut stack = vec![(top, 0usize)];
        let mut items = HashSet::new();
        while let Some((r, depth)) = stack.pop() {
            if depth > MAX_DEPTH || !items.insert(r) {
                continue;
            }
            let item = doc.get(r).as_dict().cloned().unwrap_or_default();
            fix_holder(doc, r, &item, maps, &mut seen)?;
            for key in [&b"First"[..], b"Next"] {
                if let Some(n) = item.reference(key) {
                    stack.push((n, if key == b"First" { depth + 1 } else { depth }));
                }
            }
        }
    }
    // Links and actions on every page: a link on page 1 can point at a page turned here.
    for page in page_list(doc) {
        let annots = page.dict.get(b"Annots").map(|a| doc.resolve(a)).and_then(|a| a.as_array().cloned()).unwrap_or_default();
        for a in annots {
            if let Object::Ref(r) = a {
                let d = doc.get(r).as_dict().cloned().unwrap_or_default();
                fix_holder(doc, r, &d, maps, &mut seen)?;
            }
        }
    }
    if let Some(open) = catalog.get(b"OpenAction").cloned() {
        if let Some(v) = fix(doc, &open, maps, &mut seen)? {
            doc.update_dict(root, |c| c.set(b"OpenAction".to_vec(), v))?;
        }
    }
    // Named destinations: the PDF 1.1 dictionary and the name tree.
    if let Some(dests) = catalog.get(b"Dests").cloned() {
        fix_dests_dict(doc, root, b"Dests", &dests, maps, &mut seen)?;
    }
    let names = catalog.get(b"Names").map(|n| doc.resolve(n)).and_then(|n| n.as_dict().cloned());
    if let Some(tree) = names.and_then(|n| n.reference(b"Dests")) {
        fix_name_tree(doc, tree, maps, &mut seen)?;
    }
    Ok(())
}

/// Fix the `/Dest` and `/A` of an indirect dictionary (an outline item, an annotation).
fn fix_holder(doc: &mut Document, r: ObjRef, d: &Dict, maps: &HashMap<ObjRef, (Affine, [f64; 4])>, seen: &mut HashSet<ObjRef>) -> Result<(), EditError> {
    let mut changes = Vec::new();
    for key in [&b"Dest"[..], b"A"] {
        if let Some(v) = d.get(key).cloned() {
            if let Some(new) = fix(doc, &v, maps, seen)? {
                changes.push((key, new));
            }
        }
    }
    if !changes.is_empty() {
        doc.update_dict(r, |x| {
            for (k, v) in changes {
                x.set(k.to_vec(), v);
            }
        })?;
    }
    Ok(())
}

/// The PDF 1.1 `/Dests` dictionary (direct in the catalog or its own object).
fn fix_dests_dict(
    doc: &mut Document,
    root: ObjRef,
    key: &[u8],
    dests: &Object,
    maps: &HashMap<ObjRef, (Affine, [f64; 4])>,
    seen: &mut HashSet<ObjRef>,
) -> Result<(), EditError> {
    let Some(d) = doc.resolve(dests).as_dict().cloned() else { return Ok(()) };
    let mut out = d.clone();
    let mut changed = false;
    for (name, v) in d.iter() {
        if let Some(new) = fix(doc, v, maps, seen)? {
            out.set(name.clone(), new);
            changed = true;
        }
    }
    if changed {
        match dests {
            Object::Ref(r) => doc.set_existing(*r, Object::Dict(out))?,
            _ => doc.update_dict(root, |c| c.set(key.to_vec(), Object::Dict(out)))?,
        }
    }
    Ok(())
}

/// The `/Names /Dests` name tree's leaves (indirect nodes; iterative, cycle-safe).
fn fix_name_tree(doc: &mut Document, top: ObjRef, maps: &HashMap<ObjRef, (Affine, [f64; 4])>, seen: &mut HashSet<ObjRef>) -> Result<(), EditError> {
    let mut stack = vec![(top, 0usize)];
    let mut nodes = HashSet::new();
    while let Some((r, depth)) = stack.pop() {
        if depth > MAX_DEPTH || !nodes.insert(r) {
            continue;
        }
        let node = doc.get(r).as_dict().cloned().unwrap_or_default();
        if let Some(kids) = node.get(b"Kids").map(|k| doc.resolve(k)).and_then(|k| k.as_array().cloned()) {
            stack.extend(kids.iter().filter_map(Object::as_ref).map(|k| (k, depth + 1)));
        }
        let Some(pairs) = node.get(b"Names").map(|n| doc.resolve(n)).and_then(|n| n.as_array().cloned()) else { continue };
        let mut out = pairs.clone();
        let mut changed = false;
        for i in (1..pairs.len()).step_by(2) {
            if let Some(new) = fix(doc, &pairs[i], maps, seen)? {
                out[i] = new;
                changed = true;
            }
        }
        if changed {
            match node.get(b"Names") {
                Some(Object::Ref(n)) => doc.set_existing(*n, Object::Array(out))?,
                _ => doc.update_dict(r, |x| x.set(b"Names".to_vec(), Object::Array(out)))?,
            }
        }
    }
    Ok(())
}

/// A destination or action `v` with its coordinates mapped: `Some(new value)` when the holder
/// must change (a direct value); an indirect one is changed in place and gives `None`, once.
fn fix(doc: &mut Document, v: &Object, maps: &HashMap<ObjRef, (Affine, [f64; 4])>, seen: &mut HashSet<ObjRef>) -> Result<Option<Object>, EditError> {
    if let Object::Ref(r) = v {
        if !seen.insert(*r) {
            return Ok(None);
        }
        let current = (*doc.get(*r)).clone();
        if let Some(new) = fix_direct(doc, &current, maps, seen)? {
            doc.set_existing(*r, new)?;
        }
        return Ok(None);
    }
    fix_direct(doc, v, maps, seen)
}

fn fix_direct(doc: &mut Document, v: &Object, maps: &HashMap<ObjRef, (Affine, [f64; 4])>, seen: &mut HashSet<ObjRef>) -> Result<Option<Object>, EditError> {
    match v {
        Object::Array(a) => Ok(map_dest(doc, a, maps).map(Object::Array)),
        // A destination dictionary, or a GoTo action: its `/D`.
        Object::Dict(d) if d.get(b"D").is_some() && d.name(b"S").is_none_or(|s| s == b"GoTo") => {
            let inner = d.get(b"D").cloned().unwrap_or(Object::Null);
            Ok(fix(doc, &inner, maps, seen)?.map(|new| {
                let mut d = d.clone();
                d.set(b"D".to_vec(), new);
                Object::Dict(d)
            }))
        }
        _ => Ok(None),
    }
}

/// An explicit destination `[page /XYZ left top zoom]` (and the other kinds) on a changed page,
/// its coordinates mapped; `None` when it names no changed page. A coordinate left null stays
/// null (the reader keeps its own); one given is mapped with the page centre standing in for
/// the other.
fn map_dest(doc: &Document, a: &[Object], maps: &HashMap<ObjRef, (Affine, [f64; 4])>) -> Option<Vec<Object>> {
    let page = a.first()?.as_ref()?;
    let (m, crop) = maps.get(&page)?;
    let kind = doc.resolve(a.get(1)?).as_name()?.to_vec();
    let at = |i: usize| a.get(i).and_then(|o| doc.resolve(o).as_f64()).filter(|v| v.is_finite());
    let (cx, cy) = ((crop[0] + crop[2]) / 2.0, (crop[1] + crop[3]) / 2.0);
    let mut out = a.to_vec();
    match kind.as_slice() {
        b"XYZ" => {
            let (l, t) = (at(2), at(3));
            let p = *m * Point::new(l.unwrap_or(cx), t.unwrap_or(cy));
            if l.is_some() {
                out[2] = Object::Real(p.x);
            }
            if t.is_some() {
                out[3] = Object::Real(p.y);
            }
        }
        b"FitH" | b"FitBH" => {
            let t = at(2)?;
            out[2] = Object::Real((*m * Point::new(cx, t)).y);
        }
        b"FitV" | b"FitBV" => {
            let l = at(2)?;
            out[2] = Object::Real((*m * Point::new(l, cy)).x);
        }
        b"FitR" => {
            let r = [at(2)?, at(3)?, at(4)?, at(5)?];
            let b = bbox(*m, [r[0].min(r[2]), r[1].min(r[3]), r[0].max(r[2]), r[1].max(r[3])]);
            for (k, v) in b.iter().enumerate() {
                out[2 + k] = Object::Real(*v);
            }
        }
        _ => return None,
    }
    Some(out)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::Arc;

    /// A one-page document: content, a link to itself, a text field, a highlight with an
    /// appearance, an outline item and a named destination.
    fn doc(content: &str) -> Document {
        let objs: Vec<String> = vec![
            "<< /Type /Catalog /Pages 2 0 R /Outlines 7 0 R /Dests << /here [3 0 R /XYZ 100 700 0] >> >>".into(),
            "<< /Type /Pages /Kids [3 0 R] /Count 1 >>".into(),
            "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 800] /Contents 4 0 R /Annots [5 0 R 6 0 R 9 0 R] >>".into(),
            format!("<< /Length {} >>\nstream\n{content}\nendstream", content.len()),
            "<< /Type /Annot /Subtype /Link /Rect [100 600 200 620] /Dest [3 0 R /XYZ 100 700 0] >>".into(),
            "<< /Type /Annot /Subtype /Widget /FT /Tx /T (name) /Rect [300 100 400 120] >>".into(),
            "<< /Type /Outlines /First 8 0 R /Last 8 0 R /Count 1 >>".into(),
            "<< /Title (Top) /Parent 7 0 R /Dest [3 0 R /FitR 0 0 300 400] >>".into(),
            "<< /Type /Annot /Subtype /Highlight /Rect [50 50 150 70] /QuadPoints [50 70 150 70 50 50 150 50] /AP << /N 10 0 R >> >>".into(),
            "<< /Type /XObject /Subtype /Form /BBox [0 0 100 20] /Length 0 >>\nstream\n\nendstream".into(),
        ];
        let mut out = b"%PDF-1.7\n".to_vec();
        let mut offs = Vec::new();
        for (i, o) in objs.iter().enumerate() {
            offs.push(out.len());
            out.extend_from_slice(format!("{} 0 obj\n{o}\nendobj\n", i + 1).as_bytes());
        }
        let x = out.len();
        out.extend_from_slice(format!("xref\n0 {}\n0000000000 65535 f \n", objs.len() + 1).as_bytes());
        for o in offs {
            out.extend_from_slice(format!("{o:010} 00000 n \n").as_bytes());
        }
        out.extend_from_slice(format!("trailer\n<< /Size {} /Root 1 0 R >>\nstartxref\n{x}\n%%EOF\n", objs.len() + 1).as_bytes());
        Document::open(Arc::new(out)).unwrap()
    }

    fn page(d: &Document) -> Dict {
        d.get(ObjRef::new(3, 0)).as_dict().cloned().unwrap()
    }

    fn nums(d: &Document, o: &Object) -> Vec<f64> {
        d.resolve(o).as_array().unwrap().iter().filter_map(|v| d.resolve(v).as_f64()).collect()
    }

    fn close(a: &[f64], b: &[f64]) -> bool {
        a.len() == b.len() && a.iter().zip(b).all(|(x, y)| (x - y).abs() < 1e-6)
    }

    fn stream_text(d: &Document, o: &Object) -> String {
        match &*d.resolve(o) {
            Object::Stream(s) => String::from_utf8(s.decoded().unwrap()).unwrap(),
            _ => panic!("not a stream"),
        }
    }

    #[test]
    fn turning_keeps_the_page_content_and_wraps_it() {
        let mut d = doc("0 0 1 rg 10 10 50 50 re f");
        reframe_pages(&mut d, &[0], Reframe::Turn { degrees: 90.0, shrink: false }).unwrap();
        let p = page(&d);
        let list = p.get(b"Contents").unwrap().as_array().unwrap().clone();
        assert_eq!(list.len(), 3);
        // The page's own stream, unchanged, between ours.
        assert_eq!(list[1], Object::Ref(ObjRef::new(4, 0)));
        let open = stream_text(&d, &list[0]);
        // Clockwise by 90 about (300, 400): x' = y - 100, y' = 700 - x.
        assert!(open.starts_with("q\n0 -1 1 0 -100 700 cm\n0 0 600 800 re W n\n"), "{open}");
        assert_eq!(stream_text(&d, &list[2]), "\nQ\n");
        // The boxes stay.
        assert!(close(&nums(&d, p.get(b"MediaBox").unwrap()), &[0.0, 0.0, 600.0, 800.0]));
    }

    #[test]
    fn unbalanced_content_cannot_pop_the_turn() {
        let mut d = doc("Q Q q 1 0 0 rg q");
        reframe_pages(&mut d, &[0], Reframe::Turn { degrees: 10.0, shrink: true }).unwrap();
        let list = page(&d).get(b"Contents").unwrap().as_array().unwrap().clone();
        let open = stream_text(&d, &list[0]);
        assert!(open.ends_with("re W n\nq\nq\n"), "{open}");
        // Ours and the two spares: the content ends where it began (two down, two up).
        assert_eq!(stream_text(&d, &list[2]), "\nQ\nQ\nQ\n");
    }

    #[test]
    fn annotations_and_destinations_follow_a_turn() {
        let mut d = doc("");
        reframe_pages(&mut d, &[0], Reframe::Turn { degrees: 90.0, shrink: false }).unwrap();
        let m = |x: f64, y: f64| (y - 100.0, 700.0 - x);
        // The link's box is the turned box.
        let link = d.get(ObjRef::new(5, 0)).as_dict().cloned().unwrap();
        assert!(close(&nums(&d, link.get(b"Rect").unwrap()), &[500.0, 500.0, 520.0, 600.0]), "{:?}", nums(&d, link.get(b"Rect").unwrap()));
        let (x, y) = m(100.0, 700.0);
        assert!(close(&nums(&d, link.get(b"Dest").unwrap())[..2], &[x, y]));
        // The field stays upright and its centre moves: (350, 110) -> (10, 350).
        let field = d.get(ObjRef::new(6, 0)).as_dict().cloned().unwrap();
        assert!(close(&nums(&d, field.get(b"Rect").unwrap()), &[-40.0, 340.0, 60.0, 360.0]));
        // The highlight's points and appearance turn.
        let hl = d.get(ObjRef::new(9, 0)).as_dict().cloned().unwrap();
        let (a, b) = m(50.0, 70.0);
        assert!(close(&nums(&d, hl.get(b"QuadPoints").unwrap())[..2], &[a, b]));
        let ap = hl.get(b"AP").unwrap().as_dict().unwrap().get(b"N").unwrap().clone();
        assert_ne!(ap, Object::Ref(ObjRef::new(10, 0)), "a copy, the original left for others");
        let Object::Stream(s) = &*d.resolve(&ap) else { panic!() };
        assert!(close(&nums(&d, s.dict.get(b"Matrix").unwrap()), &[0.0, -1.0, 1.0, 0.0, 0.0, 0.0]));
        // The outline's FitR and the named destination.
        let item = d.get(ObjRef::new(8, 0)).as_dict().cloned().unwrap();
        assert!(close(&nums(&d, item.get(b"Dest").unwrap()), &[-100.0, 400.0, 300.0, 700.0]));
        let cat = d.get(ObjRef::new(1, 0)).as_dict().cloned().unwrap();
        let named = cat.get(b"Dests").unwrap().as_dict().unwrap().get(b"here").unwrap().clone();
        assert!(close(&nums(&d, &named)[..2], &[x, y]));
    }

    #[test]
    fn fitting_to_a4_scales_and_centres() {
        let mut d = doc("");
        // 600 x 800 to A4 (595.28 x 841.89): the width decides.
        reframe_pages(&mut d, &[0], Reframe::Fit { width: 841.89, height: 595.28, fill: false }).unwrap();
        let p = page(&d);
        assert!(close(&nums(&d, p.get(b"MediaBox").unwrap()), &[0.0, 0.0, 595.28, 841.89]));
        let k = 595.28 / 600.0;
        let field = d.get(ObjRef::new(6, 0)).as_dict().cloned().unwrap();
        let r = nums(&d, field.get(b"Rect").unwrap());
        assert!((r[2] - r[0] - 100.0 * k).abs() < 1e-6, "the field scales with the page");
        // Centred: the page's centre at the sheet's.
        let link = d.get(ObjRef::new(5, 0)).as_dict().cloned().unwrap();
        let lr = nums(&d, link.get(b"Rect").unwrap());
        let expect_x0 = 595.28 / 2.0 + (100.0 - 300.0) * k;
        assert!((lr[0] - expect_x0).abs() < 1e-6);
        // No appearance turned on a fit.
        let hl = d.get(ObjRef::new(9, 0)).as_dict().cloned().unwrap();
        assert_eq!(hl.get(b"AP").unwrap().as_dict().unwrap().get(b"N"), Some(&Object::Ref(ObjRef::new(10, 0))));
    }

    #[test]
    fn filling_covers_the_sheet() {
        let mut d = doc("");
        reframe_pages(&mut d, &[0], Reframe::Fit { width: 612.0, height: 792.0, fill: true }).unwrap();
        let list = page(&d).get(b"Contents").unwrap().as_array().unwrap().clone();
        let open = stream_text(&d, &list[0]);
        // max(612/600, 792/800) = 1.02.
        assert!(open.starts_with("q\n1.02 0 0 1.02 "), "{open}");
    }

    #[test]
    fn the_page_patterns_move_with_it() {
        let mut d = doc("/Pattern cs /P0 scn 0 0 100 100 re f");
        let pat = d.add(Object::Dict({
            let mut p = Dict::new();
            p.set(b"PatternType".to_vec(), Object::Int(2));
            p.set(b"Matrix".to_vec(), Object::Array([2.0, 0.0, 0.0, 2.0, 10.0, 0.0].map(Object::Real).to_vec()));
            p
        }));
        let mut pats = Dict::new();
        pats.set(b"P0".to_vec(), Object::Ref(pat));
        let mut res = Dict::new();
        res.set(b"Pattern".to_vec(), Object::Dict(pats));
        d.update_dict(ObjRef::new(3, 0), |p| p.set(b"Resources".to_vec(), Object::Dict(res))).unwrap();
        reframe_pages(&mut d, &[0], Reframe::Fit { width: 1200.0, height: 1600.0, fill: false }).unwrap();
        let res = page(&d).get(b"Resources").unwrap().as_dict().cloned().unwrap();
        let p0 = res.get(b"Pattern").unwrap().as_dict().unwrap().get(b"P0").unwrap().clone();
        assert_ne!(p0, Object::Ref(pat), "a copy");
        let m = d.resolve(&p0).as_dict().unwrap().get(b"Matrix").cloned().unwrap();
        // Scaled twice (600 x 800 to 1200 x 1600) after its own: x' = 2 (2 x + 10).
        assert!(close(&nums(&d, &m), &[4.0, 0.0, 0.0, 4.0, 20.0, 0.0]), "{:?}", nums(&d, &m));
        // The original is left for whoever else uses it.
        assert!(close(&nums(&d, d.get(pat).as_dict().unwrap().get(b"Matrix").unwrap()), &[2.0, 0.0, 0.0, 2.0, 10.0, 0.0]));
    }

    #[test]
    fn refuses_nothing_to_do_and_odd_sheets() {
        let mut d = doc("");
        assert!(reframe_pages(&mut d, &[0], Reframe::Turn { degrees: 360.0, shrink: false }).is_err());
        assert!(reframe_pages(&mut d, &[0], Reframe::Turn { degrees: f64::NAN, shrink: false }).is_err());
        assert!(reframe_pages(&mut d, &[0], Reframe::Fit { width: 10.0, height: 800.0, fill: false }).is_err());
        assert!(reframe_pages(&mut d, &[1], Reframe::Turn { degrees: 5.0, shrink: false }).is_err());
    }
}
