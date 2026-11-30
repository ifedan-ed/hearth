//! Resizing: what size a picture becomes, and getting it there well.
//!
//! One request names the size in one of three ways: a percentage, the
//! longest side, or a width and/or height with a fit (inside the box
//! keeping proportions, filling the box and cutting the rest at a chosen
//! position, or taking the box's shape exactly). `plan` turns the request
//! into pixels for a given picture; it is used twice: by the render
//! before decoding (so a large JPEG can be decoded already shrunk: see
//! `load_box`), and by the operation itself.
//!
//! The scaling is Lanczos3 (fast_image_resize, SIMD); a shrunk picture can
//! be given a light unsharp mask afterwards, as photo tools do, because
//! any good downscaling filter softens fine detail a little.

use anyhow::{Result, bail};
use serde::{Deserialize, Serialize};

use crate::pixels::Rgba;
use crate::{adjust, ops};

/// The largest side a resize may produce (WebP's own limit is lower and
/// checked when writing WebP).
pub const MAX_SIDE: u32 = 30000;

/// How a width and height box is used.
#[derive(Deserialize, Serialize, Clone, Copy, Debug, PartialEq, Eq, Default)]
#[serde(rename_all = "snake_case")]
pub enum Fit {
    /// Keep proportions and fit inside the box (one side may be left out).
    #[default]
    Inside,
    /// Take the box's shape, stretching if the proportions differ.
    Exact,
    /// Keep proportions and fill the box, cutting what sticks out at
    /// `position`.
    Cover,
    /// Keep proportions, fit inside the box, and fill the rest of the box
    /// with `fill`, the picture at `position`.
    Contain,
}

/// A resize request. Exactly one of `percent`, `long_side` or
/// (`width` and/or `height`) is given.
#[derive(Deserialize, Serialize, Clone, Debug, Default)]
#[serde(deny_unknown_fields, default)]
pub struct Spec {
    pub width: Option<u32>,
    pub height: Option<u32>,
    /// 1 to 1000 percent of the picture's size.
    pub percent: Option<f64>,
    /// The longer of the two sides, in pixels.
    pub long_side: Option<u32>,
    pub fit: Fit,
    /// cover: which part is kept (tl, tc, tr, cl, c, cr, bl, bc, br);
    /// the middle when left out.
    pub position: Option<String>,
    /// contain: the colour around the picture ("#rrggbb", or with alpha
    /// "#rrggbbaa"); white when left out.
    pub fill: Option<String>,
    /// Never make the picture larger than it is.
    pub no_enlarge: bool,
    /// A light unsharp mask after shrinking.
    pub sharpen: bool,
}

/// A request turned into pixels for one picture: an optional cut first
/// (fractions of the picture, for cover), then the size, then for contain
/// the box it is placed in (width, height, left, top).
#[derive(Debug, Clone, Copy, PartialEq)]
pub struct Plan {
    pub crop: Option<(f64, f64, f64, f64)>,
    pub w: u32,
    pub h: u32,
    pub canvas: Option<(u32, u32, u32, u32)>,
}

/// plan works out the result's size for a sw x sh picture.
pub fn plan(sw: u32, sh: u32, s: &Spec) -> Result<Plan> {
    if sw == 0 || sh == 0 {
        bail!("the picture has no pixels");
    }
    let modes = s.percent.is_some() as u8 + s.long_side.is_some() as u8 + (s.width.is_some() || s.height.is_some()) as u8;
    if modes != 1 {
        bail!("resize takes one of: a percentage, the longest side, or a width and height");
    }
    let (fw, fh) = (sw as f64, sh as f64);
    // A whole-picture scale, capped at 1 when the picture may not grow.
    let scaled = |k: f64| -> Result<Plan> {
        if !(k.is_finite() && k > 0.0) {
            bail!("the size must be more than zero");
        }
        let k = if s.no_enlarge { k.min(1.0) } else { k };
        sized(None, fw * k, fh * k)
    };
    if let Some(p) = s.percent {
        if !(p > 0.0 && p <= 1000.0) {
            bail!("the percentage must be more than 0 and at most 1000");
        }
        return scaled(p / 100.0);
    }
    if let Some(l) = s.long_side {
        if l == 0 {
            bail!("the longest side must be at least 1 pixel");
        }
        return scaled(l as f64 / fw.max(fh));
    }
    let (bw, bh) = (s.width.filter(|v| *v > 0), s.height.filter(|v| *v > 0));
    match (s.fit, bw, bh) {
        (_, None, None) => bail!("resize needs a width or a height"),
        (Fit::Exact, Some(w), Some(h)) => {
            let (w, h) = if s.no_enlarge { (w.min(sw), h.min(sh)) } else { (w, h) };
            sized(None, w as f64, h as f64)
        }
        (Fit::Cover, Some(w), Some(h)) => {
            // Cut the picture to the box's proportions first (less to
            // scale), at the chosen position, then scale the cut.
            let (bw, bh) = (w as f64, h as f64);
            let k = (bw / fw).max(bh / fh);
            let (cw, ch) = ((bw / k / fw).min(1.0), (bh / k / fh).min(1.0));
            let (ax, ay) = anchor(s.position.as_deref())?;
            let crop = ((1.0 - cw) * ax, (1.0 - ch) * ay, cw, ch);
            let crop = if cw >= 1.0 && ch >= 1.0 { None } else { Some(crop) };
            if s.no_enlarge && k > 1.0 {
                // Keep the box's shape at the picture's own resolution.
                return sized(crop, bw / k, bh / k);
            }
            sized(crop, bw, bh)
        }
        (Fit::Contain, Some(w), Some(h)) => {
            let k = (w as f64 / fw).min(h as f64 / fh);
            let k = if s.no_enlarge { k.min(1.0) } else { k };
            let inner = sized(None, fw * k, fh * k)?;
            let (ax, ay) = anchor(s.position.as_deref())?;
            let (iw, ih) = (inner.w.min(w), inner.h.min(h));
            let canvas = Some((w, h, crate::frame::offset(w, iw, ax), crate::frame::offset(h, ih, ay)));
            Ok(Plan { w: iw, h: ih, canvas, ..inner })
        }
        (Fit::Exact | Fit::Cover | Fit::Contain, _, _) => bail!("this fit needs both a width and a height"),
        (Fit::Inside, w, h) => {
            let kw = w.map(|v| v as f64 / fw).unwrap_or(f64::INFINITY);
            let kh = h.map(|v| v as f64 / fh).unwrap_or(f64::INFINITY);
            scaled(kw.min(kh))
        }
    }
}

/// sized rounds a size and checks it.
fn sized(crop: Option<(f64, f64, f64, f64)>, w: f64, h: f64) -> Result<Plan> {
    let (w, h) = ((w.round() as u32).max(1), (h.round() as u32).max(1));
    if w > MAX_SIDE || h > MAX_SIDE {
        bail!("the result would be {w} x {h} pixels; the most is {MAX_SIDE} on a side");
    }
    Ok(Plan { crop, w, h, canvas: None })
}

/// anchor is where a cut sits: 0 left or top, 0.5 the middle, 1 right or
/// bottom.
pub fn anchor(p: Option<&str>) -> Result<(f64, f64)> {
    let p = p.unwrap_or("c");
    if !matches!(p, "tl" | "tc" | "tr" | "cl" | "c" | "cr" | "bl" | "bc" | "br") {
        bail!("unknown position {p:?}");
    }
    let x = match p.as_bytes().last() {
        Some(b'l') => 0.0,
        Some(b'r') => 1.0,
        _ => 0.5,
    };
    let y = match p.as_bytes().first() {
        Some(b't') => 0.0,
        Some(b'b') => 1.0,
        _ => 0.5,
    };
    Ok((x, y))
}

/// apply resizes a picture as the request says.
pub fn apply(img: Rgba, s: &Spec, max_pixels: u64) -> Result<Rgba> {
    let p = plan(img.w, img.h, s)?;
    let out = to_plan(img, &p, s.sharpen, max_pixels)?;
    match p.canvas {
        Some((cw, ch, _, _)) if (cw as u64) * (ch as u64) > max_pixels => bail!("the result would be too large ({cw} x {ch} pixels)"),
        Some((cw, ch, ox, oy)) => crate::frame::canvas(&out, cw, ch, ox, oy, s.fill.as_deref().unwrap_or("#ffffff")),
        None => Ok(out),
    }
}

/// to_plan carries out a plan already worked out, up to its size (the
/// canvas of a contain is apply's).
pub fn to_plan(img: Rgba, p: &Plan, sharpen: bool, max_pixels: u64) -> Result<Rgba> {
    if (p.w as u64).saturating_mul(p.h as u64) > max_pixels {
        bail!("the result would be too large ({} x {} pixels; the limit is {} megapixels)", p.w, p.h, max_pixels / 1_000_000);
    }
    let img = match p.crop {
        Some((x, y, w, h)) => ops::crop(img, x, y, w, h)?,
        None => img,
    };
    if (p.w, p.h) == (img.w, img.h) {
        return Ok(img);
    }
    let shrunk = (p.w as u64) * (p.h as u64) < (img.w as u64) * (img.h as u64);
    let mut out = ops::resize_px(&img, p.w, p.h)?;
    if sharpen && shrunk {
        // A small radius and a light amount: enough to bring back the
        // crispness the filter takes, too little to draw halos.
        adjust::unsharp(&mut out, 0.6, 0.45)?;
    }
    Ok(out)
}

/// The box a picture must still fill when decoded, so that what remains
/// of the shrinking is done by Lanczos and not by the decoder alone: twice
/// the size it is needed at, on both sides (libjpeg-turbo's scaled
/// decoding is good, but a final Lanczos pass from at least twice the size
/// keeps edges as clean as a full decode). None when the picture is needed
/// at more than half its size.
pub fn load_box(sw: u32, sh: u32, p: &Plan) -> Option<(u32, u32)> {
    let (cw, ch) = p.crop.map(|c| (c.2, c.3)).unwrap_or((1.0, 1.0));
    let k = (p.w as f64 / (cw * sw as f64)).max(p.h as f64 / (ch * sh as f64));
    if k * 2.0 >= 1.0 {
        return None;
    }
    Some((((sw as f64 * k * 2.0).ceil() as u32).max(1), ((sh as f64 * k * 2.0).ceil() as u32).max(1)))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn spec() -> Spec {
        Spec::default()
    }

    #[test]
    fn percent_scales_both_sides() {
        let p = plan(4000, 3000, &Spec { percent: Some(25.0), ..spec() }).unwrap();
        assert_eq!((p.w, p.h, p.crop), (1000, 750, None));
    }

    #[test]
    fn long_side_takes_the_longer_side_of_a_portrait() {
        // The bug this replaced: "longest side 1920" sent as a width made a
        // portrait 1920 wide and 2560 tall.
        let p = plan(3000, 4000, &Spec { long_side: Some(1920), ..spec() }).unwrap();
        assert_eq!((p.w, p.h), (1440, 1920));
        let p = plan(4000, 3000, &Spec { long_side: Some(1920), ..spec() }).unwrap();
        assert_eq!((p.w, p.h), (1920, 1440));
    }

    #[test]
    fn inside_keeps_proportions_with_one_side_or_both() {
        let p = plan(4000, 3000, &Spec { width: Some(800), ..spec() }).unwrap();
        assert_eq!((p.w, p.h), (800, 600));
        let p = plan(4000, 3000, &Spec { width: Some(800), height: Some(800), ..spec() }).unwrap();
        assert_eq!((p.w, p.h), (800, 600));
        let p = plan(3000, 4000, &Spec { width: Some(800), height: Some(800), ..spec() }).unwrap();
        assert_eq!((p.w, p.h), (600, 800));
    }

    #[test]
    fn exact_takes_the_box() {
        let p = plan(4000, 3000, &Spec { width: Some(500), height: Some(500), fit: Fit::Exact, ..spec() }).unwrap();
        assert_eq!((p.w, p.h, p.crop), (500, 500, None));
    }

    #[test]
    fn cover_cuts_at_the_position() {
        let s = Spec { width: Some(1000), height: Some(1000), fit: Fit::Cover, ..spec() };
        let p = plan(4000, 2000, &s).unwrap();
        assert_eq!((p.w, p.h), (1000, 1000));
        let (x, y, w, h) = p.crop.unwrap();
        assert!((x - 0.25).abs() < 1e-9 && y == 0.0 && (w - 0.5).abs() < 1e-9 && h == 1.0);
        let p = plan(4000, 2000, &Spec { position: Some("cl".into()), ..s.clone() }).unwrap();
        assert_eq!(p.crop.unwrap().0, 0.0);
        let p = plan(4000, 2000, &Spec { position: Some("br".into()), ..s.clone() }).unwrap();
        assert!((p.crop.unwrap().0 - 0.5).abs() < 1e-9);
        assert!(plan(4000, 2000, &Spec { position: Some("middle".into()), ..s }).is_err());
    }

    #[test]
    fn no_enlarge_holds_every_mode_to_the_picture() {
        let small = |s: Spec| plan(800, 600, &Spec { no_enlarge: true, ..s }).unwrap();
        assert_eq!(small(Spec { long_side: Some(1920), ..spec() }), Plan { crop: None, w: 800, h: 600, canvas: None });
        assert_eq!(small(Spec { percent: Some(200.0), ..spec() }), Plan { crop: None, w: 800, h: 600, canvas: None });
        assert_eq!(small(Spec { width: Some(1600), ..spec() }), Plan { crop: None, w: 800, h: 600, canvas: None });
        let p = small(Spec { width: Some(1200), height: Some(1200), fit: Fit::Cover, ..spec() });
        assert_eq!((p.w, p.h), (600, 600));
        // Without it, a picture grows.
        let p = plan(800, 600, &Spec { long_side: Some(1600), ..spec() }).unwrap();
        assert_eq!((p.w, p.h), (1600, 1200));
    }

    #[test]
    fn contain_fits_and_places_in_the_box() {
        let s = Spec { width: Some(1000), height: Some(1000), fit: Fit::Contain, ..spec() };
        let p = plan(4000, 2000, &s).unwrap();
        assert_eq!((p.w, p.h, p.canvas), (1000, 500, Some((1000, 1000, 0, 250))));
        let p = plan(4000, 2000, &Spec { position: Some("tc".into()), ..s.clone() }).unwrap();
        assert_eq!(p.canvas, Some((1000, 1000, 0, 0)));
        // Never enlarged: a small picture sits in the middle of the box.
        let p = plan(400, 200, &Spec { no_enlarge: true, ..s }).unwrap();
        assert_eq!((p.w, p.h, p.canvas), (400, 200, Some((1000, 1000, 300, 400))));
        let img = Rgba::from_vec(40, 20, (0..800).flat_map(|_| [200, 0, 0, 255]).collect()).unwrap();
        let out = apply(img, &Spec { width: Some(10), height: Some(10), fit: Fit::Contain, fill: Some("#000000".into()), ..spec() }, 1 << 30).unwrap();
        assert_eq!((out.w, out.h), (10, 10));
        assert_eq!(out.at(5, 0), [0, 0, 0, 255]);
        assert_eq!(out.at(5, 5)[0], 200);
    }

    #[test]
    fn bad_requests_are_refused() {
        assert!(plan(100, 100, &spec()).is_err());
        assert!(plan(100, 100, &Spec { percent: Some(50.0), long_side: Some(10), ..spec() }).is_err());
        assert!(plan(100, 100, &Spec { percent: Some(0.0), ..spec() }).is_err());
        assert!(plan(100, 100, &Spec { width: Some(10), fit: Fit::Cover, ..spec() }).is_err());
        assert!(plan(100, 100, &Spec { percent: Some(1000.0), ..spec() }).is_ok());
        assert!(plan(10000, 10000, &Spec { percent: Some(1000.0), ..spec() }).is_err());
    }

    #[test]
    fn load_box_leaves_twice_the_size() {
        let p = plan(8000, 6000, &Spec { long_side: Some(1000), ..spec() }).unwrap();
        assert_eq!(load_box(8000, 6000, &p), Some((2000, 1500)));
        let p = plan(8000, 6000, &Spec { long_side: Some(5000), ..spec() }).unwrap();
        assert_eq!(load_box(8000, 6000, &p), None);
        // A cover cut needs the cut part at twice the size.
        let p = plan(8000, 4000, &Spec { width: Some(500), height: Some(500), fit: Fit::Cover, ..spec() }).unwrap();
        assert_eq!(load_box(8000, 4000, &p), Some((2000, 1000)));
    }

    #[test]
    fn sharpen_only_after_shrinking_and_stays_in_range() {
        let mut px = Vec::new();
        for y in 0..64u32 {
            for x in 0..64u32 {
                let v = if (x / 4 + y / 4) % 2 == 0 { 30 } else { 220 };
                px.extend_from_slice(&[v, v, v, 255]);
            }
        }
        let img = Rgba::from_vec(64, 64, px).unwrap();
        let soft = apply(img.clone(), &Spec { width: Some(32), ..spec() }, 1 << 30).unwrap();
        let crisp = apply(img.clone(), &Spec { width: Some(32), sharpen: true, ..spec() }, 1 << 30).unwrap();
        assert_eq!((crisp.w, crisp.h), (32, 32));
        let spread = |i: &Rgba| {
            let (lo, hi) = i.px.chunks_exact(4).fold((255u8, 0u8), |(lo, hi), p| (lo.min(p[0]), hi.max(p[0])));
            hi as i32 - lo as i32
        };
        assert!(spread(&crisp) >= spread(&soft));
        // Growing is never sharpened.
        let big = apply(img.clone(), &Spec { width: Some(128), sharpen: true, ..spec() }, 1 << 30).unwrap();
        let big_plain = apply(img, &Spec { width: Some(128), ..spec() }, 1 << 30).unwrap();
        assert_eq!(big.px, big_plain.px);
    }
}
