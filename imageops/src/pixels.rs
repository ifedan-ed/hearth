//! The one pixel buffer every stage passes along: 8-bit RGBA, rows top to
//! bottom, not premultiplied. One layout keeps each operation to one
//! implementation; 16-bit sources are brought to 8 bits on decoding
//! (docs/decisions.md says so).

use anyhow::{Result, bail};

#[derive(Clone)]
pub struct Rgba {
    pub w: u32,
    pub h: u32,
    pub px: Vec<u8>,
}

impl Rgba {
    /// Wraps pixels, checking the length matches.
    pub fn from_vec(w: u32, h: u32, px: Vec<u8>) -> Result<Rgba> {
        if px.len() != checked_len(w, h)? {
            bail!("pixel buffer of {} bytes is not {w}x{h}", px.len());
        }
        Ok(Rgba { w, h, px })
    }

    /// Whether every pixel is fully opaque (JPEG can then be used).
    pub fn is_opaque(&self) -> bool {
        self.px.chunks_exact(4).all(|p| p[3] == 255)
    }

    /// The pixel at (x, y).
    #[inline]
    pub fn at(&self, x: u32, y: u32) -> [u8; 4] {
        let i = ((y as usize) * (self.w as usize) + x as usize) * 4;
        [self.px[i], self.px[i + 1], self.px[i + 2], self.px[i + 3]]
    }

    /// Bytes per row.
    #[inline]
    pub fn stride(&self) -> usize {
        self.w as usize * 4
    }
}

/// The byte length of a w x h RGBA buffer, refusing empty and impossible
/// sizes.
pub fn checked_len(w: u32, h: u32) -> Result<usize> {
    if w == 0 || h == 0 {
        bail!("empty picture ({w}x{h})");
    }
    (w as usize).checked_mul(h as usize).and_then(|n| n.checked_mul(4)).ok_or_else(|| anyhow::anyhow!("picture too large"))
}

/// Parses "#rrggbb" or "#rrggbbaa".
pub fn parse_color(s: &str) -> Result<[u8; 4]> {
    let h = s.strip_prefix('#').unwrap_or("");
    let byte = |i: usize| u8::from_str_radix(&h[i..i + 2], 16);
    match h.len() {
        6 => Ok([byte(0)?, byte(2)?, byte(4)?, 255]),
        8 => Ok([byte(0)?, byte(2)?, byte(4)?, byte(6)?]),
        _ => bail!("{s:?} is not a colour (#rrggbb)"),
    }
}
