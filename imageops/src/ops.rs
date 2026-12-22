//! The operations of a render (job::Op), one function each, on the shared
//! RGBA buffer. Fractions (crops, boxes) become pixels here, each rounded
//! the same way the editor rounds them, and redaction rounds outwards so a
//! box always covers at least what the person drew.

use std::path::Path;

use anyhow::{Context, Result, bail};
use fast_image_resize as fir;
use rayon::prelude::*;
use serde::{Deserialize, Serialize};

use crate::job::{self, Axis, Limits, Op};
use crate::pixels::{Rgba, parse_color};
use crate::{adjust, decode, svg};

/// A watermark: a line of text or a picture from the job's folder.
#[derive(Deserialize, Serialize, Clone, Debug)]
#[serde(deny_unknown_fields)]
pub struct Watermark {
    /// The text to write; or
    pub text: Option<String>,
    /// a picture's file name in the folder.
    pub file: Option<String>,
    /// Where: tl, tc, tr, cl, c, cr, bl, bc, br, or tile.
    pub anchor: String,
    /// Its width as a fraction of the picture's width (0.02 to 1).
    pub size: f64,
    /// 0 (invisible) to 1.
    pub opacity: f64,
    /// Text colour, "#rrggbb".
    #[serde(default = "white")]
    pub color: String,
}

fn white() -> String {
    "#ffffff".into()
}

/// apply runs one operation.
pub fn apply(root: &Path, img: Rgba, op: &Op, lim: &Limits) -> Result<Rgba> {
    match op {
        Op::Rotate { turns } => Ok(rotate(img, *turns)),
        Op::Flip { axis } => Ok(flip(img, *axis)),
        Op::Straighten { degrees } => straighten(img, *degrees),
        Op::Angle { degrees, fill } => angle(img, *degrees, fill, lim.max_pixels),
        Op::Crop { x, y, w, h } => crop(img, *x, *y, *w, *h),
        Op::Adjust(a) => {
            let mut img = img;
            adjust::apply(&mut img, a)?;
            Ok(img)
        }
        Op::Redact { rects, color } => redact(img, rects, color),
        Op::Overlay { file } => {
            let data = std::fs::read(job::in_root(root, file)?).context("reading the layer")?;
            let layer = svg::layer(&data, img.w, img.h, lim.max_pixels)?;
            Ok(composite(img, &layer, 0, 0, 1.0))
        }
        Op::Watermark(wm) => watermark(root, img, wm, lim),
        Op::Resize(spec) => crate::resize::apply(img, spec, lim.max_pixels),
        Op::Pad { ratio_w, ratio_h, fill, position } => {
            let (ax, ay) = crate::resize::anchor(position.as_deref())?;
            crate::frame::pad(img, *ratio_w, *ratio_h, ax, ay, fill, lim.max_pixels)
        }
        Op::Border { size, fill } => crate::frame::border(img, *size, fill, lim.max_pixels),
    }
}

/// rotate turns clockwise by quarter turns.
pub fn rotate(img: Rgba, turns: u8) -> Rgba {
    let turns = turns % 4;
    if turns == 0 {
        return img;
    }
    let (w, h) = (img.w as usize, img.h as usize);
    let (nw, nh) = if turns == 2 { (w, h) } else { (h, w) };
    let mut out = vec![0u8; img.px.len()];
    out.par_chunks_mut(nw * 4).enumerate().for_each(|(ny, row)| {
        for nx in 0..nw {
            // The source pixel that lands at (nx, ny).
            let (sx, sy) = match turns {
                1 => (ny, h - 1 - nx),
                2 => (w - 1 - nx, h - 1 - ny),
                _ => (w - 1 - ny, nx),
            };
            let s = (sy * w + sx) * 4;
            row[nx * 4..nx * 4 + 4].copy_from_slice(&img.px[s..s + 4]);
        }
    });
    Rgba { w: nw as u32, h: nh as u32, px: out }
}

/// flip mirrors.
pub fn flip(mut img: Rgba, axis: Axis) -> Rgba {
    let stride = img.stride();
    match axis {
        Axis::H => img.px.par_chunks_mut(stride).for_each(|row| {
            let n = row.len() / 4;
            for i in 0..n / 2 {
                for c in 0..4 {
                    row.swap(i * 4 + c, (n - 1 - i) * 4 + c);
                }
            }
        }),
        Axis::V => {
            let h = img.h as usize;
            for y in 0..h / 2 {
                let (top, bottom) = img.px.split_at_mut((h - 1 - y) * stride);
                top[y * stride..(y + 1) * stride].swap_with_slice(&mut bottom[..stride]);
            }
        }
    }
    img
}

/// The size a w x h picture has after straightening by `deg`: the
/// largest rectangle of the same proportions inside the turned picture.
/// The editor computes the same (preview.ts, straightenedSize).
pub fn straightened_size(w: u32, h: u32, deg: f64) -> (u32, u32) {
    let t = deg.to_radians().abs();
    let (c, s) = (t.cos(), t.sin());
    let (wf, hf) = (w as f64, h as f64);
    let k = (wf / (wf * c + hf * s)).min(hf / (wf * s + hf * c));
    (((wf * k).round() as u32).max(1), ((hf * k).round() as u32).max(1))
}

/// straighten turns by a small angle about the centre (bilinear) and
/// keeps the inner rectangle.
pub fn straighten(img: Rgba, deg: f64) -> Result<Rgba> {
    if !deg.is_finite() || deg.abs() > 45.0 {
        bail!("straightening is limited to 45 degrees either way");
    }
    if deg == 0.0 {
        return Ok(img);
    }
    let (nw, nh) = straightened_size(img.w, img.h, deg);
    let (cx, cy) = (img.w as f64 / 2.0, img.h as f64 / 2.0);
    let (ncx, ncy) = (nw as f64 / 2.0, nh as f64 / 2.0);
    // Output to source: turn back by -deg (clockwise positive on screen).
    let (s, c) = (-deg).to_radians().sin_cos();
    let mut out = vec![0u8; crate::pixels::checked_len(nw, nh)?];
    out.par_chunks_mut(nw as usize * 4).enumerate().for_each(|(y, row)| {
        for x in 0..nw as usize {
            let dx = x as f64 + 0.5 - ncx;
            let dy = y as f64 + 0.5 - ncy;
            let sx = c * dx - s * dy + cx - 0.5;
            let sy = s * dx + c * dy + cy - 0.5;
            row[x * 4..x * 4 + 4].copy_from_slice(&bilinear(&img, sx, sy));
        }
    });
    Rgba::from_vec(nw, nh, out)
}

/// The size a w x h picture has after turning by `deg` with its corners
/// kept: the box around the turned picture. The editor computes the same
/// (editState.ts, turnedSize).
pub fn angled_size(w: u32, h: u32, deg: f64) -> (u32, u32) {
    let (s, c) = deg.to_radians().sin_cos();
    let (wf, hf) = (w as f64, h as f64);
    let nw = (wf * c.abs() + hf * s.abs()).round().max(1.0) as u32;
    let nh = (wf * s.abs() + hf * c.abs()).round().max(1.0) as u32;
    (nw, nh)
}

/// angle turns the picture by any angle (clockwise positive, up to 180
/// either way) about its centre and keeps all of it: the canvas grows to
/// the box around the turned picture and the corners are filled with
/// `fill` (transparent with "#rrggbbaa"). Whole quarter turns are exact
/// (rotate); other angles are sampled bilinearly with premultiplied
/// alpha, so the edge blends into the fill without a dark or light seam.
pub fn angle(img: Rgba, deg: f64, fill: &str, max_pixels: u64) -> Result<Rgba> {
    if !deg.is_finite() || deg.abs() > 180.0 {
        bail!("the angle is -180 to 180 degrees");
    }
    let d = deg.rem_euclid(360.0);
    for (q, turns) in [(0.0, 0u8), (90.0, 1), (180.0, 2), (270.0, 3), (360.0, 0)] {
        if (d - q).abs() < 1e-9 {
            return Ok(rotate(img, turns));
        }
    }
    let bg = parse_color(fill)?;
    let (nw, nh) = angled_size(img.w, img.h, deg);
    if nw as u64 * nh as u64 > max_pixels {
        bail!("the result would be too large ({nw} x {nh} pixels)");
    }
    let (cx, cy) = (img.w as f64 / 2.0, img.h as f64 / 2.0);
    let (ncx, ncy) = (nw as f64 / 2.0, nh as f64 / 2.0);
    let (s, c) = (-deg).to_radians().sin_cos();
    let mut out = vec![0u8; crate::pixels::checked_len(nw, nh)?];
    out.par_chunks_mut(nw as usize * 4).enumerate().for_each(|(y, row)| {
        for x in 0..nw as usize {
            let dx = x as f64 + 0.5 - ncx;
            let dy = y as f64 + 0.5 - ncy;
            let sx = c * dx - s * dy + cx - 0.5;
            let sy = s * dx + c * dy + cy - 0.5;
            row[x * 4..x * 4 + 4].copy_from_slice(&bilinear_over(&img, sx, sy, bg));
        }
    });
    Rgba::from_vec(nw, nh, out)
}

/// bilinear_over samples (x, y) where anything outside the picture is
/// the colour bg, interpolating premultiplied colours.
fn bilinear_over(img: &Rgba, x: f64, y: f64, bg: [u8; 4]) -> [u8; 4] {
    let (x0, y0) = (x.floor(), y.floor());
    let (fx, fy) = (x - x0, y - y0);
    let px = |xi: f64, yi: f64| -> [u8; 4] {
        if xi < 0.0 || yi < 0.0 || xi >= img.w as f64 || yi >= img.h as f64 { bg } else { img.at(xi as u32, yi as u32) }
    };
    let corners = [(px(x0, y0), (1.0 - fx) * (1.0 - fy)), (px(x0 + 1.0, y0), fx * (1.0 - fy)), (px(x0, y0 + 1.0), (1.0 - fx) * fy), (px(x0 + 1.0, y0 + 1.0), fx * fy)];
    let mut acc = [0f64; 4];
    for (p, wgt) in corners {
        let a = p[3] as f64 / 255.0;
        for i in 0..3 {
            acc[i] += p[i] as f64 * a * wgt;
        }
        acc[3] += a * wgt;
    }
    if acc[3] <= 1e-9 {
        return [bg[0], bg[1], bg[2], 0];
    }
    let a = acc[3];
    [(acc[0] / a).round().clamp(0.0, 255.0) as u8, (acc[1] / a).round().clamp(0.0, 255.0) as u8, (acc[2] / a).round().clamp(0.0, 255.0) as u8, (a * 255.0).round().clamp(0.0, 255.0) as u8]
}

fn bilinear(img: &Rgba, x: f64, y: f64) -> [u8; 4] {
    let x = x.clamp(0.0, (img.w - 1) as f64);
    let y = y.clamp(0.0, (img.h - 1) as f64);
    let (x0, y0) = (x.floor() as u32, y.floor() as u32);
    let (x1, y1) = ((x0 + 1).min(img.w - 1), (y0 + 1).min(img.h - 1));
    let (fx, fy) = (x - x0 as f64, y - y0 as f64);
    let (a, b, c, d) = (img.at(x0, y0), img.at(x1, y0), img.at(x0, y1), img.at(x1, y1));
    let mut o = [0u8; 4];
    for i in 0..4 {
        let top = a[i] as f64 * (1.0 - fx) + b[i] as f64 * fx;
        let bot = c[i] as f64 * (1.0 - fx) + d[i] as f64 * fx;
        o[i] = (top * (1.0 - fy) + bot * fy).round() as u8;
    }
    o
}

/// The pixel rectangle of a fractional one: start rounded, size rounded,
/// clamped inside the picture (the editor rounds the same way).
fn pixel_rect(w: u32, h: u32, x: f64, y: f64, rw: f64, rh: f64) -> Result<(u32, u32, u32, u32)> {
    if ![x, y, rw, rh].iter().all(|v| v.is_finite()) {
        bail!("a rectangle has an invalid number");
    }
    let px = ((x * w as f64).round().max(0.0) as u32).min(w - 1);
    let py = ((y * h as f64).round().max(0.0) as u32).min(h - 1);
    let pw = ((rw * w as f64).round().max(1.0) as u32).min(w - px);
    let ph = ((rh * h as f64).round().max(1.0) as u32).min(h - py);
    Ok((px, py, pw, ph))
}

/// crop keeps a rectangle.
pub fn crop(img: Rgba, x: f64, y: f64, w: f64, h: f64) -> Result<Rgba> {
    let (px, py, pw, ph) = pixel_rect(img.w, img.h, x, y, w, h)?;
    if (px, py, pw, ph) == (0, 0, img.w, img.h) {
        return Ok(img);
    }
    let stride = img.stride();
    let mut out = Vec::with_capacity(crate::pixels::checked_len(pw, ph)?);
    for row in img.px.chunks_exact(stride).skip(py as usize).take(ph as usize) {
        out.extend_from_slice(&row[px as usize * 4..(px + pw) as usize * 4]);
    }
    Rgba::from_vec(pw, ph, out)
}

/// redact fills boxes, rounding outwards. The pixels under a box are
/// replaced, not covered: nothing of them is left in the buffer.
pub fn redact(mut img: Rgba, rects: &[job::Rect], color: &str) -> Result<Rgba> {
    let c = parse_color(color)?;
    let c = [c[0], c[1], c[2], 255];
    let (w, h) = (img.w as f64, img.h as f64);
    for r in rects {
        if ![r.x, r.y, r.w, r.h].iter().all(|v| v.is_finite()) {
            bail!("a box has an invalid number");
        }
        let x0 = ((r.x * w).floor().max(0.0) as u32).min(img.w);
        let y0 = ((r.y * h).floor().max(0.0) as u32).min(img.h);
        let x1 = (((r.x + r.w) * w).ceil().max(0.0) as u32).min(img.w);
        let y1 = (((r.y + r.h) * h).ceil().max(0.0) as u32).min(img.h);
        let stride = img.stride();
        for y in y0..y1 {
            let row = &mut img.px[y as usize * stride..(y as usize + 1) * stride];
            for x in x0..x1 {
                row[x as usize * 4..x as usize * 4 + 4].copy_from_slice(&c);
            }
        }
    }
    Ok(img)
}

/// composite draws `top` over `img` at (ox, oy) with an extra opacity.
pub fn composite(mut img: Rgba, top: &Rgba, ox: i64, oy: i64, opacity: f64) -> Rgba {
    let op = opacity.clamp(0.0, 1.0) as f32;
    let stride = img.stride();
    let iw = img.w as i64;
    img.px.par_chunks_mut(stride).enumerate().for_each(|(y, row)| {
        let ty = y as i64 - oy;
        if ty < 0 || ty >= top.h as i64 {
            return;
        }
        for x in ox.max(0)..(ox + top.w as i64).min(iw) {
            let t = top.at((x - ox) as u32, ty as u32);
            let a = t[3] as f32 / 255.0 * op;
            if a <= 0.0 {
                continue;
            }
            let p = &mut row[x as usize * 4..x as usize * 4 + 4];
            let pa = p[3] as f32 / 255.0;
            let oa = a + pa * (1.0 - a);
            for c in 0..3 {
                let v = (t[c] as f32 * a + p[c] as f32 * pa * (1.0 - a)) / oa.max(1e-6);
                p[c] = v.round().clamp(0.0, 255.0) as u8;
            }
            p[3] = (oa * 255.0).round() as u8;
        }
    });
    img
}

/// watermark places a text or a picture.
fn watermark(root: &Path, img: Rgba, wm: &Watermark, lim: &Limits) -> Result<Rgba> {
    if !(0.02..=1.0).contains(&wm.size) || !wm.opacity.is_finite() {
        bail!("the watermark's size must be 0.02 to 1 of the picture's width");
    }
    let target_w = ((img.w as f64 * wm.size).round() as u32).max(1);
    let mark = match (&wm.text, &wm.file) {
        (Some(t), None) => {
            let t = t.trim();
            if t.is_empty() || t.chars().count() > 200 {
                bail!("the watermark text must be 1 to 200 characters");
            }
            text_mark(t, &wm.color, target_w, lim)?
        }
        (None, Some(f)) => {
            let data = std::fs::read(job::in_root(root, f)?).context("reading the watermark picture")?;
            let pic = decode::decode(&data, lim, decode::Want::Fit(target_w, img.h.max(1)))?.pixels;
            let th = ((pic.h as f64 * target_w as f64 / pic.w as f64).round() as u32).max(1);
            resize_px(&pic, target_w, th)?
        }
        _ => bail!("a watermark is a text or a picture"),
    };
    let margin = (img.w.min(img.h) as f64 * 0.03).round() as i64;
    let (iw, ih, mw, mh) = (img.w as i64, img.h as i64, mark.w as i64, mark.h as i64);
    if wm.anchor == "tile" {
        let (gx, gy) = (mw + margin * 4, mh + margin * 4);
        let mut out = img;
        let mut y = margin;
        while y < ih {
            let mut x = margin;
            while x < iw {
                out = composite(out, &mark, x, y, wm.opacity);
                x += gx;
            }
            y += gy;
        }
        return Ok(out);
    }
    let x = match wm.anchor.as_bytes().last() {
        Some(b'l') => margin,
        Some(b'r') => iw - mw - margin,
        _ => (iw - mw) / 2,
    };
    let y = match wm.anchor.as_bytes().first() {
        Some(b't') => margin,
        Some(b'b') => ih - mh - margin,
        _ => (ih - mh) / 2,
    };
    if !matches!(wm.anchor.as_str(), "tl" | "tc" | "tr" | "cl" | "c" | "cr" | "bl" | "bc" | "br") {
        bail!("unknown watermark position {:?}", wm.anchor);
    }
    Ok(composite(img, &mark, x, y, wm.opacity))
}

/// text_mark draws a line of text about `w` pixels wide, with a faint
/// shadow so it reads on light and dark pictures alike.
fn text_mark(text: &str, color: &str, w: u32, lim: &Limits) -> Result<Rgba> {
    parse_color(color)?;
    let esc = text.replace('&', "&amp;").replace('<', "&lt;").replace('>', "&gt;");
    // DejaVu Sans averages about 0.6 em a character; the box is sized for
    // that and the text is fitted to it exactly by textLength.
    let n = text.chars().count().max(1) as f64;
    let (vw, fs) = (n * 60.0, 100.0);
    let vh = fs * 1.3;
    let svg_doc = format!(
        r##"<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {vw} {vh}"><text x="3" y="{y1}" font-family="DejaVu Sans" font-weight="bold" font-size="{fs}" textLength="{tl}" lengthAdjust="spacingAndGlyphs" fill="#000" fill-opacity="0.35">{esc}</text><text x="0" y="{y0}" font-family="DejaVu Sans" font-weight="bold" font-size="{fs}" textLength="{tl}" lengthAdjust="spacingAndGlyphs" fill="{color}">{esc}</text></svg>"##,
        y0 = fs,
        y1 = fs + 3.0,
        tl = vw - 6.0,
    );
    let h = ((w as f64 * vh / vw).round() as u32).max(1);
    svg::layer(svg_doc.as_bytes(), w, h, lim.max_pixels)
}

/// resize_px scales with Lanczos3 (alpha-aware: colours under transparent
/// pixels do not bleed into the edges).
pub fn resize_px(img: &Rgba, nw: u32, nh: u32) -> Result<Rgba> {
    let src = fir::images::ImageRef::new(img.w, img.h, &img.px, fir::PixelType::U8x4)?;
    let mut dst = fir::images::Image::new(nw, nh, fir::PixelType::U8x4);
    let opts = fir::ResizeOptions::new().resize_alg(fir::ResizeAlg::Convolution(fir::FilterType::Lanczos3)).use_alpha(!img.is_opaque());
    fir::Resizer::new().resize(&src, &mut dst, &opts).context("resizing")?;
    Rgba::from_vec(nw, nh, dst.into_vec())
}

/// resize_bilinear scales with a bilinear filter (for the sharpening's
/// soft copy, where Lanczos's ringing would show as halos).
pub fn resize_bilinear(img: &Rgba, nw: u32, nh: u32) -> Result<Rgba> {
    let src = fir::images::ImageRef::new(img.w, img.h, &img.px, fir::PixelType::U8x4)?;
    let mut dst = fir::images::Image::new(nw, nh, fir::PixelType::U8x4);
    let opts = fir::ResizeOptions::new().resize_alg(fir::ResizeAlg::Convolution(fir::FilterType::Bilinear)).use_alpha(false);
    fir::Resizer::new().resize(&src, &mut dst, &opts).context("resizing")?;
    Rgba::from_vec(nw, nh, dst.into_vec())
}

/// fit_inside scales down to fit a box, never up.
pub fn fit_inside(img: &Rgba, bw: u32, bh: u32) -> Result<Rgba> {
    if img.w <= bw && img.h <= bh {
        return Ok(img.clone());
    }
    let k = (bw as f64 / img.w as f64).min(bh as f64 / img.h as f64);
    let (nw, nh) = (((img.w as f64 * k).round() as u32).max(1), ((img.h as f64 * k).round() as u32).max(1));
    resize_px(img, nw, nh)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn grid(w: u32, h: u32) -> Rgba {
        let mut px = Vec::new();
        for y in 0..h {
            for x in 0..w {
                px.extend_from_slice(&[x as u8, y as u8, 0, 255]);
            }
        }
        Rgba::from_vec(w, h, px).unwrap()
    }

    #[test]
    fn rotate_quarter_moves_corners() {
        let r = rotate(grid(3, 2), 1);
        assert_eq!((r.w, r.h), (2, 3));
        // The bottom-left source pixel (0,1) is now top-left.
        assert_eq!(r.at(0, 0), [0, 1, 0, 255]);
        assert_eq!(r.at(1, 0), [0, 0, 0, 255]);
        let back = rotate(rotate(rotate(r, 1), 1), 1);
        assert_eq!(back.px, grid(3, 2).px);
    }

    #[test]
    fn flips_are_their_own_inverse() {
        let g = grid(5, 3);
        assert_eq!(flip(flip(g.clone(), Axis::H), Axis::H).px, g.px);
        assert_eq!(flip(flip(g.clone(), Axis::V), Axis::V).px, g.px);
        assert_eq!(flip(g.clone(), Axis::H).at(0, 0), [4, 0, 0, 255]);
        assert_eq!(flip(g, Axis::V).at(0, 0), [0, 2, 0, 255]);
    }

    #[test]
    fn crop_rounds_fractions() {
        let c = crop(grid(10, 10), 0.2, 0.3, 0.5, 0.4).unwrap();
        assert_eq!((c.w, c.h), (5, 4));
        assert_eq!(c.at(0, 0), [2, 3, 0, 255]);
    }

    #[test]
    fn redact_replaces_every_pixel_under_the_box() {
        let r = redact(grid(10, 10), &[job::Rect { x: 0.15, y: 0.15, w: 0.2, h: 0.2 }], "#000000").unwrap();
        // floor(1.5)=1 .. ceil(3.5)=4: pixels 1..3 on both axes.
        for y in 1..4 {
            for x in 1..4 {
                assert_eq!(r.at(x, y), [0, 0, 0, 255]);
            }
        }
        assert_eq!(r.at(4, 4), [4, 4, 0, 255]);
    }

    #[test]
    fn angle_keeps_the_whole_picture() {
        // 30 degrees: the box around a 40 x 30 picture.
        let (w, h) = angled_size(40, 30, 30.0);
        assert_eq!((w, h), (50, 46));
        let a = angle(grid(40, 30), 30.0, "#ff000000", 1 << 30).unwrap();
        assert_eq!((a.w, a.h), (w, h));
        // The corners are the fill; the middle is the picture.
        assert_eq!(a.at(0, 0)[3], 0);
        assert_eq!(a.at(w - 1, h - 1)[3], 0);
        assert_eq!(a.at(w / 2, h / 2)[3], 255);
        let red = angle(grid(40, 30), -45.0, "#ff0000", 1 << 30).unwrap();
        assert_eq!(red.at(0, 0), [255, 0, 0, 255]);
        // Quarter turns are exact.
        assert_eq!(angle(grid(3, 2), 90.0, "#000000", 1 << 30).unwrap().px, rotate(grid(3, 2), 1).px);
        assert_eq!(angle(grid(3, 2), -90.0, "#000000", 1 << 30).unwrap().px, rotate(grid(3, 2), 3).px);
        assert_eq!(angle(grid(3, 2), 180.0, "#000000", 1 << 30).unwrap().px, rotate(grid(3, 2), 2).px);
        assert!(angle(grid(3, 2), 200.0, "#000000", 1 << 30).is_err());
        assert!(angle(grid(400, 300), 45.0, "#000000", 1000).is_err());
    }

    #[test]
    fn straighten_keeps_proportions() {
        let (w, h) = straightened_size(4000, 3000, 10.0);
        assert!((w as f64 / h as f64 - 4.0 / 3.0).abs() < 0.01);
        assert!(w < 4000);
        let s = straighten(grid(40, 30), 5.0).unwrap();
        assert_eq!((s.w, s.h), straightened_size(40, 30, 5.0));
    }
}
