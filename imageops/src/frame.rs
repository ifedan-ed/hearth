//! Framing: putting a picture on a larger canvas. Three uses share it:
//! a resize that fits a picture inside a box and fills the rest (resize.rs,
//! Fit::Contain), padding a picture out to a ratio without scaling it (a
//! square for a profile, 4:5 for a feed), and a border of even width.
//! The canvas is filled with one colour, which may be transparent
//! ("#rrggbbaa"; JPEG flattens transparency onto white when written).

use anyhow::{Result, bail};
use rayon::prelude::*;

use crate::ops::composite;
use crate::pixels::{Rgba, checked_len, parse_color};

/// canvas puts img on a cw x ch canvas of colour fill, its top left at
/// (ox, oy). A picture with transparency is laid over the colour.
pub fn canvas(img: &Rgba, cw: u32, ch: u32, ox: u32, oy: u32, fill: &str) -> Result<Rgba> {
    let c = parse_color(fill)?;
    let mut px = vec![0u8; checked_len(cw, ch)?];
    px.par_chunks_mut(4).for_each(|p| p.copy_from_slice(&c));
    let base = Rgba::from_vec(cw, ch, px)?;
    Ok(composite(base, img, ox as i64, oy as i64, 1.0))
}

/// offset is where a part of size inner sits in outer: at the start, the
/// middle or the end (anchor 0, 0.5 or 1).
pub fn offset(outer: u32, inner: u32, anchor: f64) -> u32 {
    ((outer.saturating_sub(inner)) as f64 * anchor).round() as u32
}

/// pad widens or heightens the canvas to the ratio rw:rh, the picture
/// unscaled at anchor (ax, ay). A picture already at the ratio is
/// returned as it is.
pub fn pad(img: Rgba, rw: f64, rh: f64, ax: f64, ay: f64, fill: &str, max_pixels: u64) -> Result<Rgba> {
    if !(rw > 0.0 && rh > 0.0 && rw.is_finite() && rh.is_finite()) || rw / rh > 100.0 || rh / rw > 100.0 {
        bail!("the ratio must be two positive numbers");
    }
    let (w, h) = (img.w as f64, img.h as f64);
    let target = rw / rh;
    let (cw, ch) = if w / h < target { ((h * target).round() as u32, img.h) } else { (img.w, (w / target).round() as u32) };
    if (cw, ch) == (img.w, img.h) {
        return Ok(img);
    }
    if (cw as u64) * (ch as u64) > max_pixels {
        bail!("the result would be too large ({cw} x {ch} pixels)");
    }
    canvas(&img, cw, ch, offset(cw, img.w, ax), offset(ch, img.h, ay), fill)
}

/// border adds a frame of even width around the picture: size is a
/// fraction of the shorter side (0.01 to 0.5), so a batch of pictures of
/// different sizes gets borders that look alike.
pub fn border(img: Rgba, size: f64, fill: &str, max_pixels: u64) -> Result<Rgba> {
    if !(0.001..=0.5).contains(&size) {
        bail!("the border is 0.1 % to 50 % of the shorter side");
    }
    let b = ((img.w.min(img.h) as f64 * size).round() as u32).max(1);
    let (cw, ch) = (img.w + 2 * b, img.h + 2 * b);
    if (cw as u64) * (ch as u64) > max_pixels {
        bail!("the result would be too large ({cw} x {ch} pixels)");
    }
    canvas(&img, cw, ch, b, b, fill)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn red(w: u32, h: u32) -> Rgba {
        Rgba::from_vec(w, h, (0..w * h).flat_map(|_| [200, 0, 0, 255]).collect()).unwrap()
    }

    #[test]
    fn pad_to_a_square_centres_the_picture() {
        let out = pad(red(40, 20), 1.0, 1.0, 0.5, 0.5, "#ffffff", 1 << 30).unwrap();
        assert_eq!((out.w, out.h), (40, 40));
        assert_eq!(out.at(20, 5), [255, 255, 255, 255]);
        assert_eq!(out.at(20, 20), [200, 0, 0, 255]);
        assert_eq!(out.at(20, 35), [255, 255, 255, 255]);
        // At the top: the band is all below.
        let top = pad(red(40, 20), 1.0, 1.0, 0.5, 0.0, "#000000", 1 << 30).unwrap();
        assert_eq!(top.at(20, 5), [200, 0, 0, 255]);
        assert_eq!(top.at(20, 30), [0, 0, 0, 255]);
        // A picture already at the ratio is left alone.
        let same = pad(red(30, 30), 1.0, 1.0, 0.5, 0.5, "#ffffff", 1 << 30).unwrap();
        assert_eq!((same.w, same.h), (30, 30));
    }

    #[test]
    fn border_is_even_and_can_be_transparent() {
        let out = border(red(100, 50), 0.1, "#ffffff00", 1 << 30).unwrap();
        assert_eq!((out.w, out.h), (110, 60));
        assert_eq!(out.at(2, 2)[3], 0);
        assert_eq!(out.at(55, 30), [200, 0, 0, 255]);
        assert!(border(red(10, 10), 0.9, "#fff", 1 << 30).is_err());
    }
}
