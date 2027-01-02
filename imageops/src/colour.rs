//! Colour profiles: converting a picture's pixels from its embedded
//! profile (Display P3 from phones, Adobe RGB from cameras) to sRGB.
//!
//! A picture's colours mean what its profile says. Kept with its
//! profile, a copy looks right wherever profiles are read; but much of the
//! web, many mail programs and AVIF as written here (ravif writes no
//! profile) treat every picture as sRGB, and there a wide-gamut photo
//! looks dull. Converting to sRGB makes the numbers themselves sRGB, so
//! the picture looks the same everywhere, and the profile can then be
//! left out. The conversion is moxcms's (pure Rust, the colour engine the
//! image crate itself uses), perceptual intent.

use anyhow::{Context, Result};
use moxcms::{ColorProfile, DataColorSpace, Layout, TransformOptions};
use rayon::prelude::*;

use crate::pixels::Rgba;

/// What to_srgb did.
#[derive(Debug, PartialEq, Eq)]
pub enum Outcome {
    /// The pixels were converted; the profile no longer applies.
    Converted,
    /// Nothing to do: no profile, or the profile is sRGB already.
    AlreadySrgb,
    /// The profile is not for RGB pixels (a grey or CMYK one: the decoder
    /// already turned those pixels into RGB its own way): it no longer
    /// describes them, so it is dropped as well.
    NotRgb,
}

/// not_rgb says a profile is for grey or CMYK pixels: it does not describe
/// the RGB ones a picture has once decoded, and is not written with them.
pub fn not_rgb(icc: &[u8]) -> bool {
    ColorProfile::new_from_slice(icc).is_ok_and(|p| p.color_space != DataColorSpace::Rgb)
}

/// to_srgb converts img from the profile icc to sRGB in place.
pub fn to_srgb(img: &mut Rgba, icc: Option<&[u8]>) -> Result<Outcome> {
    let Some(icc) = icc else { return Ok(Outcome::AlreadySrgb) };
    let src = ColorProfile::new_from_slice(icc).context("reading the colour profile")?;
    if src.color_space != DataColorSpace::Rgb {
        return Ok(Outcome::NotRgb);
    }
    if is_srgb(&src) {
        return Ok(Outcome::AlreadySrgb);
    }
    let dst = ColorProfile::new_srgb();
    let t = src
        .create_transform_8bit(Layout::Rgba, &dst, Layout::Rgba, TransformOptions::default())
        .context("preparing the colour conversion")?;
    // Rows of a few hundred lines each, in parallel: the transform is
    // shared and holds no state between calls.
    let stride = img.stride();
    let band = stride * 256;
    let mut out = vec![0u8; img.px.len()];
    out.par_chunks_mut(band).zip(img.px.par_chunks(band)).try_for_each(|(d, s)| t.transform(s, d)).map_err(|e| anyhow::anyhow!("converting colours: {e:?}"))?;
    img.px = out;
    Ok(Outcome::Converted)
}

/// is_srgb says whether a profile is sRGB in all but name: its primaries
/// and white point equal sRGB's within the rounding ICC files use, and its
/// curves match (compared on a few values, which tells sRGB's curve from a
/// plain 2.2 gamma and from linear).
fn is_srgb(p: &ColorProfile) -> bool {
    let s = ColorProfile::new_srgb();
    let near = |a: moxcms::Xyzd, b: moxcms::Xyzd| (a.x - b.x).abs() < 0.002 && (a.y - b.y).abs() < 0.002 && (a.z - b.z).abs() < 0.002;
    if !(near(p.red_colorant, s.red_colorant) && near(p.green_colorant, s.green_colorant) && near(p.blue_colorant, s.blue_colorant)) {
        return false;
    }
    // Same primaries: compare the curves by converting a few greys.
    let Ok(t) = p.create_transform_8bit(Layout::Rgba, &s, Layout::Rgba, TransformOptions::default()) else { return false };
    let probe: Vec<u8> = [16u8, 64, 128, 192, 240].iter().flat_map(|v| [*v, *v, *v, 255]).collect();
    let mut out = vec![0u8; probe.len()];
    if t.transform(&probe, &mut out).is_err() {
        return false;
    }
    probe.iter().zip(&out).all(|(a, b)| (*a as i32 - *b as i32).abs() <= 1)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn flat(rgb: [u8; 3]) -> Rgba {
        Rgba::from_vec(4, 4, (0..16).flat_map(|_| [rgb[0], rgb[1], rgb[2], 255]).collect()).unwrap()
    }

    #[test]
    fn no_profile_and_srgb_are_left_alone() {
        let mut img = flat([200, 30, 30]);
        assert_eq!(to_srgb(&mut img, None).unwrap(), Outcome::AlreadySrgb);
        let srgb = ColorProfile::new_srgb().encode().unwrap();
        assert_eq!(to_srgb(&mut img, Some(&srgb)).unwrap(), Outcome::AlreadySrgb);
        assert_eq!(img.px[..4], [200, 30, 30, 255]);
    }

    #[test]
    fn display_p3_red_becomes_a_stronger_srgb_red() {
        // P3's pure red lies outside sRGB: in sRGB numbers it is the
        // strongest red there is, with green and blue at or near zero; a
        // P3 mid-red needs more red in sRGB to look the same.
        let p3 = ColorProfile::new_display_p3().encode().unwrap();
        let mut img = flat([200, 40, 40]);
        assert_eq!(to_srgb(&mut img, Some(&p3)).unwrap(), Outcome::Converted);
        let p = &img.px[..4];
        assert!(p[0] > 200, "red {p:?}");
        assert!(p[1] < 40 && p[2] < 40, "green and blue {p:?}");
        assert_eq!(p[3], 255);
        // Greys stay grey.
        let mut grey = flat([128, 128, 128]);
        to_srgb(&mut grey, Some(&p3)).unwrap();
        let g = &grey.px[..3];
        assert!((g[0] as i32 - g[1] as i32).abs() <= 1 && (g[1] as i32 - g[2] as i32).abs() <= 1, "{g:?}");
    }

    #[test]
    fn only_a_profile_for_other_pixels_is_not_rgb() {
        let grey = ColorProfile::new_gray_with_gamma(2.2).encode().unwrap();
        assert!(not_rgb(&grey));
        assert!(!not_rgb(&ColorProfile::new_display_p3().encode().unwrap()));
        assert!(!not_rgb(b"not a profile"));
    }

    #[test]
    fn a_broken_profile_is_an_error() {
        let mut img = flat([1, 2, 3]);
        assert!(to_srgb(&mut img, Some(b"not a profile")).is_err());
    }
}
