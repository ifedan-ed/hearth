//! Light and colour. The editor previews these live in the browser
//! (web/src/screens/files/image/preview.ts, a WebGL shader) and the
//! server's render must match it, so the formulas are written once here in
//! plain terms and mirrored there line by line; a test renders both and
//! compares them.
//!
//! Per pixel, on values 0 to 1, in this order:
//! 1. To linear light (the sRGB curve).
//! 2. Exposure: multiply by 2^(exposure/50) (-100..100 is -2..+2 stops).
//! 3. Warmth: red times 1 + 0.2 t, blue times 1 - 0.2 t (t = warmth/100).
//! 4. Back to sRGB, clamped.
//! 5. Shadows and highlights move the brightness L (Rec. 709 weights) by
//!    0.9 s L (1-L)^2 and 0.9 h L^2 (1-L): each acts where it is named and
//!    leaves pure black and white alone; the change is added to R, G and B.
//! 6. Contrast: (c - 0.5)(1 + contrast/100) + 0.5.
//! 7. Saturation: L + (c - L)(1 + saturation/100).
//! 8. Clamp to 0..1.
//!
//! Sharpness is an unsharp mask after that: the picture plus amount times
//! (picture - blurred picture), with a Gaussian blur whose radius grows
//! with the picture (sigma = longest side / 2000, at least 0.5), so the
//! effect looks the same on the preview and on the full picture.

use rayon::prelude::*;
use serde::{Deserialize, Serialize};

use crate::pixels::Rgba;

/// The adjustment sliders; 0 leaves each alone.
#[derive(Deserialize, Serialize, Clone, Copy, Debug, Default)]
#[serde(deny_unknown_fields, default)]
pub struct Adjust {
    pub exposure: f32,
    pub contrast: f32,
    pub highlights: f32,
    pub shadows: f32,
    pub saturation: f32,
    pub warmth: f32,
    pub sharpness: f32,
}

impl Adjust {
    fn colour_is_identity(&self) -> bool {
        [self.exposure, self.contrast, self.highlights, self.shadows, self.saturation, self.warmth].iter().all(|v| *v == 0.0)
    }

    /// The sliders, each clamped to its range.
    fn clamped(&self) -> Adjust {
        let c = |v: f32| if v.is_finite() { v.clamp(-100.0, 100.0) } else { 0.0 };
        Adjust {
            exposure: c(self.exposure),
            contrast: c(self.contrast),
            highlights: c(self.highlights),
            shadows: c(self.shadows),
            saturation: c(self.saturation),
            warmth: c(self.warmth),
            sharpness: c(self.sharpness).max(0.0),
        }
    }
}

#[inline]
fn to_linear(c: f32) -> f32 {
    if c <= 0.04045 { c / 12.92 } else { ((c + 0.055) / 1.055).powf(2.4) }
}

#[inline]
fn to_srgb(c: f32) -> f32 {
    if c <= 0.0031308 { c * 12.92 } else { 1.055 * c.powf(1.0 / 2.4) - 0.055 }
}

/// apply changes img in place.
pub fn apply(img: &mut Rgba, a: &Adjust) -> anyhow::Result<()> {
    let a = a.clamped();
    if !a.colour_is_identity() {
        colour(img, &a);
    }
    if a.sharpness > 0.0 {
        sharpen(img, a.sharpness / 100.0)?;
    }
    Ok(())
}

/// The colour steps 1 to 8, with lookup tables for the two curves.
fn colour(img: &mut Rgba, a: &Adjust) {
    let lin: Vec<f32> = (0..256).map(|i| to_linear(i as f32 / 255.0)).collect();
    // linear to sRGB, sampled finely enough that rounding to 8 bits is exact.
    const N: usize = 16384;
    let srgb: Vec<f32> = (0..=N).map(|i| to_srgb(i as f32 / N as f32)).collect();
    let gain = 2f32.powf(a.exposure / 50.0);
    let t = a.warmth / 100.0;
    let (gr, gb) = (gain * (1.0 + 0.2 * t), gain * (1.0 - 0.2 * t));
    let (s, h) = (a.shadows / 100.0, a.highlights / 100.0);
    let k = 1.0 + a.contrast / 100.0;
    let sat = 1.0 + a.saturation / 100.0;
    let stride = img.stride();
    img.px.par_chunks_mut(stride).for_each(|row| {
        for p in row.chunks_exact_mut(4) {
            let mut c = [0f32; 3];
            for (i, g) in [gr, gain, gb].into_iter().enumerate() {
                let v = (lin[p[i] as usize] * g).clamp(0.0, 1.0);
                c[i] = srgb[(v * N as f32 + 0.5) as usize];
            }
            let l = 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
            let d = 0.9 * s * l * (1.0 - l) * (1.0 - l) + 0.9 * h * l * l * (1.0 - l);
            let mut out = [0f32; 3];
            for i in 0..3 {
                out[i] = ((c[i] + d) - 0.5) * k + 0.5;
            }
            let l2 = 0.2126 * out[0] + 0.7152 * out[1] + 0.0722 * out[2];
            for i in 0..3 {
                let v = (l2 + (out[i] - l2) * sat).clamp(0.0, 1.0);
                p[i] = (v * 255.0 + 0.5) as u8;
            }
        }
    });
}

/// sharpen applies the unsharp mask (amount 0 to 1). A wide blur (a
/// large picture) is made on a copy shrunk by a whole factor and scaled
/// back: the same soft picture for a fraction of the work (a 50-megapixel
/// photo's 27-tap blur took seconds at full size).
fn sharpen(img: &mut Rgba, amount: f32) -> anyhow::Result<()> {
    let sigma = (img.w.max(img.h) as f32 / 2000.0).max(0.5);
    let f = ((sigma / 1.5).floor() as u32).clamp(1, 8);
    let blurred = if f == 1 {
        gaussian(img, sigma)
    } else {
        let (sw, sh) = ((img.w / f).max(1), (img.h / f).max(1));
        let small = crate::ops::resize_px(img, sw, sh)?;
        let b = Rgba { w: sw, h: sh, px: gaussian(&small, sigma / f as f32) };
        crate::ops::resize_bilinear(&b, img.w, img.h)?.px
    };
    blend(img, &blurred, amount);
    Ok(())
}

/// unsharp is the plain unsharp mask at a given radius (sigma, pixels):
/// the resize's light sharpening after shrinking uses it with a small one.
pub fn unsharp(img: &mut Rgba, sigma: f32, amount: f32) -> anyhow::Result<()> {
    let blurred = gaussian(img, sigma);
    blend(img, &blurred, amount);
    Ok(())
}

/// blend adds amount times the difference from the blurred copy.
fn blend(img: &mut Rgba, blurred: &[u8], amount: f32) {
    img.px.par_chunks_mut(img.w as usize * 4).zip(blurred.par_chunks(img.w as usize * 4)).for_each(|(row, b)| {
        for (p, q) in row.chunks_exact_mut(4).zip(b.chunks_exact(4)) {
            for i in 0..3 {
                let v = p[i] as f32 + amount * (p[i] as f32 - q[i] as f32);
                p[i] = v.round().clamp(0.0, 255.0) as u8;
            }
        }
    });
}

/// gaussian blurs R, G and B (a separable kernel, both passes row by
/// row so memory is read in order: the vertical pass adds whole rows).
fn gaussian(img: &Rgba, sigma: f32) -> Vec<u8> {
    let r = (sigma * 3.0).ceil() as i32;
    let mut k: Vec<f32> = (-r..=r).map(|i| (-(i * i) as f32 / (2.0 * sigma * sigma)).exp()).collect();
    let sum: f32 = k.iter().sum();
    k.iter_mut().for_each(|v| *v /= sum);
    let (w, h) = (img.w as usize, img.h as usize);
    let stride = img.stride();
    // Horizontal, into floats.
    let mut tmp = vec![0f32; w * h * 3];
    tmp.par_chunks_mut(w * 3).enumerate().for_each(|(y, row)| {
        let src = &img.px[y * stride..(y + 1) * stride];
        for x in 0..w {
            let mut acc = [0f32; 3];
            for (j, kv) in k.iter().enumerate() {
                let sx = (x as i32 + j as i32 - r).clamp(0, w as i32 - 1) as usize * 4;
                acc[0] += kv * src[sx] as f32;
                acc[1] += kv * src[sx + 1] as f32;
                acc[2] += kv * src[sx + 2] as f32;
            }
            row[x * 3..x * 3 + 3].copy_from_slice(&acc);
        }
    });
    // Vertical: each output row is a weighted sum of whole input rows.
    let mut out = vec![0u8; img.px.len()];
    out.par_chunks_mut(stride).enumerate().for_each(|(y, row)| {
        let mut acc = vec![0f32; w * 3];
        for (j, kv) in k.iter().enumerate() {
            let sy = (y as i32 + j as i32 - r).clamp(0, h as i32 - 1) as usize;
            for (a, v) in acc.iter_mut().zip(&tmp[sy * w * 3..(sy + 1) * w * 3]) {
                *a += kv * v;
            }
        }
        for x in 0..w {
            for c in 0..3 {
                row[x * 4 + c] = (acc[x * 3 + c] + 0.5) as u8;
            }
        }
    });
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn zero_is_identity() {
        let mut img = Rgba::from_vec(2, 1, vec![10, 128, 250, 255, 0, 255, 1, 255]).unwrap();
        let before = img.px.clone();
        apply(&mut img, &Adjust::default()).unwrap();
        assert_eq!(img.px, before);
    }

    #[test]
    fn exposure_brightens_and_shadows_leave_black() {
        let mut img = Rgba::from_vec(2, 1, vec![100, 100, 100, 255, 0, 0, 0, 255]).unwrap();
        apply(&mut img, &Adjust { exposure: 50.0, shadows: 100.0, ..Default::default() }).unwrap();
        assert!(img.px[0] > 120, "{}", img.px[0]);
        assert_eq!(&img.px[4..7], &[0, 0, 0]);
    }

    #[test]
    fn saturation_minus_100_is_grey() {
        let mut img = Rgba::from_vec(1, 1, vec![200, 50, 20, 255]).unwrap();
        apply(&mut img, &Adjust { saturation: -100.0, ..Default::default() }).unwrap();
        assert!(img.px[0] == img.px[1] && img.px[1] == img.px[2], "{:?}", img.px);
    }
}
