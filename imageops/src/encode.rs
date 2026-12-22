//! Encoding the result: JPEG through libjpeg-turbo (optimised Huffman
//! tables, full colour detail at quality 90 and above), PNG through the
//! image crate, WebP through libwebp (lossy; lossless at quality 100) and
//! AVIF through ravif (rav1e, pure Rust). The carried details (meta.rs) are
//! written into JPEG, PNG and WebP afterwards; AVIF gets none (ravif writes
//! no colour profile or EXIF: docs/decisions.md lists it).
//!
//! GIF, BMP, TIFF and ICO are for converting copies (a GIF for an old
//! system, a BMP or TIFF for a program that wants one, an icon for a
//! website): the image crate writes them, without details or a profile,
//! so their colours are converted to sRGB first (job.rs). GIF is
//! quantised to 256 colours (NeuQuant); ICO holds the picture squared on a
//! transparent canvas at 256, 128, 64, 48, 32 and 16 pixels (as far as the
//! picture is large), each as PNG, which every current system reads.

use anyhow::{Context, Result, bail};
use image::ImageEncoder;
use serde::Deserialize;

use crate::meta::{self, Carried};
use crate::pixels::Rgba;

#[derive(Deserialize, Clone, Copy, PartialEq, Eq, Debug)]
#[serde(rename_all = "snake_case")]
pub enum Format {
    Jpeg,
    Png,
    Webp,
    Avif,
    Gif,
    Bmp,
    Tiff,
    Ico,
}

impl Format {
    pub fn mime(self) -> &'static str {
        match self {
            Format::Jpeg => "image/jpeg",
            Format::Png => "image/png",
            Format::Webp => "image/webp",
            Format::Avif => "image/avif",
            Format::Gif => "image/gif",
            Format::Bmp => "image/bmp",
            Format::Tiff => "image/tiff",
            Format::Ico => "image/vnd.microsoft.icon",
        }
    }

    /// has_quality says whether the quality setting changes the file
    /// (the others are lossless or, for GIF, fixed to 256 colours).
    pub fn has_quality(self) -> bool {
        matches!(self, Format::Jpeg | Format::Webp | Format::Avif)
    }

    /// carries_profile says whether the file keeps the picture's colour
    /// profile and details (meta.rs attaches them); the rest are written
    /// in sRGB without details.
    pub fn carries_profile(self) -> bool {
        matches!(self, Format::Jpeg | Format::Png | Format::Webp)
    }
}

/// The sides an icon holds, largest first.
const ICON_SIDES: [u32; 6] = [256, 128, 64, 48, 32, 16];

/// encode writes img in fmt; carried details are attached when given.
pub fn encode(img: &Rgba, fmt: Format, quality: u8, carried: Option<&Carried>) -> Result<Vec<u8>> {
    let q = quality.clamp(1, 100);
    let bytes = match fmt {
        Format::Jpeg => jpeg(img, q)?,
        Format::Png => {
            let mut out = Vec::new();
            image::codecs::png::PngEncoder::new_with_quality(&mut out, image::codecs::png::CompressionType::Default, image::codecs::png::FilterType::Adaptive)
                .write_image(&img.px, img.w, img.h, image::ExtendedColorType::Rgba8)
                .context("writing PNG")?;
            out
        }
        Format::Webp => {
            if img.w > 16383 || img.h > 16383 {
                bail!("WebP pictures can be at most 16383 pixels on a side");
            }
            let enc = webp::Encoder::from_rgba(&img.px, img.w, img.h);
            // Method 3 of libwebp's 0 to 6: about twice as fast as its
            // default 4 for a file a few percent larger.
            let mut cfg = webp::WebPConfig::new().map_err(|_| anyhow::anyhow!("WebP settings"))?;
            cfg.method = 3;
            cfg.thread_level = 1;
            if q == 100 {
                cfg.lossless = 1;
                cfg.quality = 75.0;
            } else {
                cfg.quality = q as f32;
            }
            enc.encode_advanced(&cfg).map_err(|e| anyhow::anyhow!("writing WebP: {e:?}"))?.to_vec()
        }
        Format::Avif => {
            let mut out = Vec::new();
            image::codecs::avif::AvifEncoder::new_with_speed_quality(&mut out, 7, q)
                .write_image(&img.px, img.w, img.h, image::ExtendedColorType::Rgba8)
                .context("writing AVIF")?;
            out
        }
        Format::Gif => {
            if img.w > 65535 || img.h > 65535 {
                bail!("GIF pictures can be at most 65535 pixels on a side");
            }
            let mut out = Vec::new();
            // Speed 10 of NeuQuant's 1 to 30: its usual balance.
            image::codecs::gif::GifEncoder::new_with_speed(&mut out, 10)
                .encode(&img.px, img.w, img.h, image::ExtendedColorType::Rgba8)
                .context("writing GIF")?;
            out
        }
        Format::Bmp => {
            let mut out = Vec::new();
            // An opaque picture as 24-bit, which every program reads; one
            // with transparency as 32-bit.
            let (px, ct) = opaque_rgb(img);
            image::codecs::bmp::BmpEncoder::new(&mut out).write_image(px.as_deref().unwrap_or(&img.px[..]), img.w, img.h, ct).context("writing BMP")?;
            out
        }
        Format::Tiff => {
            let mut out = std::io::Cursor::new(Vec::new());
            let (px, ct) = opaque_rgb(img);
            image::codecs::tiff::TiffEncoder::new(&mut out).write_image(px.as_deref().unwrap_or(&img.px[..]), img.w, img.h, ct).context("writing TIFF")?;
            out.into_inner()
        }
        Format::Ico => icon(img)?,
    };
    match (fmt, carried) {
        (f, Some(c)) if f.carries_profile() => meta::attach(bytes, c),
        _ => Ok(bytes),
    }
}

/// opaque_rgb drops the alpha channel of a picture that has no
/// transparency: (the RGB bytes, Rgb8), or (None, Rgba8) to use the
/// picture's own.
fn opaque_rgb(img: &Rgba) -> (Option<Vec<u8>>, image::ExtendedColorType) {
    if !img.is_opaque() {
        return (None, image::ExtendedColorType::Rgba8);
    }
    let rgb = img.px.chunks_exact(4).flat_map(|p| [p[0], p[1], p[2]]).collect();
    (Some(rgb), image::ExtendedColorType::Rgb8)
}

/// icon_side is the largest side an icon of a w x h picture holds (its
/// directory's first entry): what a render reports as its size.
pub fn icon_side(w: u32, h: u32) -> u32 {
    let side = w.max(h).max(16);
    ICON_SIDES.into_iter().find(|&s| s <= side).unwrap_or(16)
}

/// icon writes an ICO: the picture centred on a transparent square, at
/// each of ICON_SIDES no larger than the square (16 at least).
fn icon(img: &Rgba) -> Result<Vec<u8>> {
    let side = img.w.max(img.h);
    let square = crate::frame::canvas(img, side, side, (side - img.w) / 2, (side - img.h) / 2, "#00000000")?;
    let mut pngs = Vec::new();
    for s in ICON_SIDES.into_iter().filter(|&s| s <= side.max(16)) {
        let px = if s == side { square.clone() } else { crate::ops::resize_px(&square, s, s)? };
        let mut png = Vec::new();
        image::codecs::png::PngEncoder::new(&mut png).write_image(&px.px, s, s, image::ExtendedColorType::Rgba8).context("writing the icon")?;
        pngs.push((png, s));
    }
    let frames = pngs
        .iter()
        .map(|(png, s)| image::codecs::ico::IcoFrame::with_encoded(png.as_slice(), *s, *s, image::ExtendedColorType::Rgba8))
        .collect::<Result<Vec<_>, _>>()
        .context("writing the icon")?;
    let mut out = Vec::new();
    image::codecs::ico::IcoEncoder::new(&mut out).encode_images(&frames).context("writing the icon")?;
    Ok(out)
}

/// jpeg flattens transparency onto white (JPEG has none) and compresses.
fn jpeg(img: &Rgba, q: u8) -> Result<Vec<u8>> {
    let mut rgb = Vec::with_capacity(img.w as usize * img.h as usize * 3);
    for p in img.px.chunks_exact(4) {
        let a = p[3] as u32;
        for c in 0..3 {
            rgb.push(((p[c] as u32 * a + 255 * (255 - a) + 127) / 255) as u8);
        }
    }
    let mut c = turbojpeg::Compressor::new()?;
    c.set_quality(q as i32)?;
    c.set_optimize(true)?;
    c.set_subsamp(if q >= 90 { turbojpeg::Subsamp::None } else { turbojpeg::Subsamp::Sub2x2 })?;
    let image = turbojpeg::Image { pixels: rgb.as_slice(), width: img.w as usize, pitch: img.w as usize * 3, height: img.h as usize, format: turbojpeg::PixelFormat::RGB };
    Ok(c.compress_to_vec(image).context("writing JPEG")?)
}

/// A picture written to fit a size: the pixels as written (smaller than
/// asked when even a low quality was too large), the file and the quality
/// chosen.
pub struct Sized {
    pub pixels: Rgba,
    pub bytes: Vec<u8>,
    pub quality: u8,
}

/// The lowest quality to_size goes down to before it makes the picture
/// smaller instead: under it JPEG and WebP show blocks and smears that
/// look worse than fewer pixels.
const MIN_QUALITY: u8 = 40;

/// to_size writes img in fmt at the highest quality (up to `quality`)
/// whose file, details included, is at most max bytes. When even
/// MIN_QUALITY is too large (and always for PNG, which has no quality), the
/// picture is scaled down by the square root of how far off it was, a
/// little more, and tried again; at most eight times.
///
/// The quality is found by bisection (about six writes); the search stops
/// early once a file is within 3 % under the limit, close enough that a
/// higher quality would not show.
pub fn to_size(img: Rgba, fmt: Format, quality: u8, max: u64, carried: &Carried) -> Result<Sized> {
    if max < 1024 {
        bail!("the size limit must be at least 1 KB");
    }
    if fmt == Format::Ico {
        bail!("an icon's size is set by its sides, not a size limit");
    }
    let top = quality.clamp(1, 100);
    let fits = |b: &Vec<u8>| b.len() as u64 <= max;
    let mut img = img;
    for _ in 0..8 {
        let first = encode(&img, fmt, top, Some(carried))?;
        if fits(&first) {
            return Ok(Sized { pixels: img, bytes: first, quality: top });
        }
        let mut smallest = first.len() as u64;
        if fmt.has_quality() && top > MIN_QUALITY {
            let (mut lo, mut hi) = (MIN_QUALITY, top - 1);
            let mut best: Option<(Vec<u8>, u8)> = None;
            while lo <= hi {
                let mid = lo + (hi - lo) / 2;
                let b = encode(&img, fmt, mid, Some(carried))?;
                smallest = smallest.min(b.len() as u64);
                if fits(&b) {
                    let close = (max - b.len() as u64) * 100 <= max * 3;
                    best = Some((b, mid));
                    if close {
                        break;
                    }
                    lo = mid + 1;
                } else {
                    if mid == MIN_QUALITY {
                        break;
                    }
                    hi = mid - 1;
                }
            }
            if let Some((bytes, q)) = best {
                return Ok(Sized { pixels: img, bytes, quality: q });
            }
        }
        // The file shrinks about as the pixels do; a little more than
        // that ratio so the next round usually fits.
        let k = ((max as f64 / smallest as f64).sqrt() * 0.95).clamp(0.25, 0.9);
        let (nw, nh) = (((img.w as f64 * k).round() as u32).max(1), ((img.h as f64 * k).round() as u32).max(1));
        if nw < 16 || nh < 16 {
            break;
        }
        img = crate::ops::resize_px(&img, nw, nh)?;
    }
    bail!("the picture cannot be made that small; try a larger size limit")
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A photo-like picture: smooth gradients with fine noise, which
    /// compresses about as a photo does.
    fn photo(w: u32, h: u32) -> Rgba {
        let mut px = Vec::with_capacity((w * h * 4) as usize);
        let mut seed = 7u32;
        for y in 0..h {
            for x in 0..w {
                seed = seed.wrapping_mul(1_103_515_245).wrapping_add(12345);
                let n = ((seed >> 16) % 40) as i32 - 20;
                let c = |v: u32| ((v as i32 + n).clamp(0, 255)) as u8;
                px.extend_from_slice(&[c(x * 255 / w), c(y * 255 / h), c((x + y) * 127 / (w + h)), 255]);
            }
        }
        Rgba::from_vec(w, h, px).unwrap()
    }

    #[test]
    fn to_size_lowers_quality_first() {
        let img = photo(600, 400);
        let full = encode(&img, Format::Jpeg, 90, None).unwrap().len() as u64;
        let max = full * 6 / 10;
        let s = to_size(img, Format::Jpeg, 90, max, &Carried::default()).unwrap();
        assert!(s.bytes.len() as u64 <= max);
        assert!(s.quality < 90 && s.quality >= MIN_QUALITY);
        assert_eq!((s.pixels.w, s.pixels.h), (600, 400));
    }

    #[test]
    fn to_size_makes_it_smaller_when_quality_is_not_enough() {
        let img = photo(800, 600);
        let s = to_size(img, Format::Jpeg, 85, 20 * 1024, &Carried::default()).unwrap();
        assert!(s.bytes.len() as u64 <= 20 * 1024);
        assert!(s.pixels.w < 800 && s.pixels.h < 600);
        // Proportions kept.
        let r = s.pixels.w as f64 / s.pixels.h as f64;
        assert!((r - 800.0 / 600.0).abs() < 0.02, "{r}");
        // PNG has no quality: only the size moves.
        let s = to_size(photo(400, 300), Format::Png, 85, 60 * 1024, &Carried::default()).unwrap();
        assert!(s.bytes.len() as u64 <= 60 * 1024 && s.pixels.w < 400);
    }

    #[test]
    fn the_other_formats_are_written() {
        let img = photo(300, 200);
        for (fmt, magic) in [(Format::Gif, &b"GIF89a"[..]), (Format::Bmp, &b"BM"[..]), (Format::Tiff, &b"II*\0"[..]), (Format::Ico, &[0u8, 0, 1, 0][..])] {
            let b = encode(&img, fmt, 80, Some(&Carried::default())).unwrap();
            assert!(b.starts_with(magic), "{fmt:?}");
            if fmt != Format::Ico {
                let back = image::load_from_memory(&b).unwrap();
                assert_eq!((back.width(), back.height()), (300, 200), "{fmt:?}");
            }
        }
        assert_eq!((icon_side(300, 200), icon_side(100, 40), icon_side(8, 8)), (256, 64, 16));
        // The icon: 256 down to 16, square.
        let ico = encode(&img, Format::Ico, 80, None).unwrap();
        assert_eq!(u16::from_le_bytes([ico[4], ico[5]]), 6);
        assert_eq!(ico[6], 0); // 0 means 256 in an icon's directory
        // GIF has no quality: a size limit makes it smaller instead.
        let s = to_size(photo(400, 300), Format::Gif, 80, 40 * 1024, &Carried::default()).unwrap();
        assert!(s.bytes.len() as u64 <= 40 * 1024 && s.pixels.w < 400);
        assert!(to_size(photo(64, 64), Format::Ico, 80, 40 * 1024, &Carried::default()).is_err());
    }

    #[test]
    fn to_size_keeps_a_file_that_already_fits() {
        let s = to_size(photo(100, 100), Format::Webp, 80, 10 << 20, &Carried::default()).unwrap();
        assert_eq!(s.quality, 80);
        assert_eq!((s.pixels.w, s.pixels.h), (100, 100));
    }
}
