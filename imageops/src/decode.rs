//! Decoding: from a file's bytes to upright RGBA pixels and the details
//! (EXIF, colour profile, XMP) a rendered copy may carry on.
//!
//! Every format is recognised by its first bytes, never by its name, and
//! every picture's size is read from its header and checked against the
//! job's pixel limit before a single pixel is decoded: a 100000 x 100000
//! PNG is a few kilobytes on disk and 40 GB decoded.
//!
//! JPEG goes through libjpeg-turbo, which can decode at 1/2, 1/4 or 1/8 of
//! the size directly (the main reason thumbnails of 50-megapixel photos are
//! quick); HEIC, HEIF and AVIF through libheif (with libde265 and dav1d),
//! which applies the file's own rotation and mirroring; SVG through resvg
//! (svg.rs); PNG, GIF (the first frame), WebP, TIFF (the first page) and
//! BMP through the image crate. JPEG, PNG, WebP and TIFF are turned upright
//! from their EXIF orientation here, so nothing after this sees a sideways
//! picture.

use std::io::Cursor;

use anyhow::{Context, Result, bail};
use image::{DynamicImage, ImageDecoder, ImageReader, metadata::Orientation};

use crate::job::Limits;
use crate::meta;
use crate::pixels::Rgba;
use crate::svg;

/// The formats the engine reads, for `hearth-image version`.
pub const FORMATS: &[&str] = &["jpeg", "png", "gif", "webp", "tiff", "bmp", "heif", "avif", "svg"];

/// A recognised format.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Kind {
    Jpeg,
    Png,
    Gif,
    WebP,
    Tiff,
    Bmp,
    Heif,
    Avif,
    Svg,
}

impl Kind {
    pub fn name(self) -> &'static str {
        match self {
            Kind::Jpeg => "jpeg",
            Kind::Png => "png",
            Kind::Gif => "gif",
            Kind::WebP => "webp",
            Kind::Tiff => "tiff",
            Kind::Bmp => "bmp",
            Kind::Heif => "heif",
            Kind::Avif => "avif",
            Kind::Svg => "svg",
        }
    }

    pub fn mime(self) -> &'static str {
        match self {
            Kind::Jpeg => "image/jpeg",
            Kind::Png => "image/png",
            Kind::Gif => "image/gif",
            Kind::WebP => "image/webp",
            Kind::Tiff => "image/tiff",
            Kind::Bmp => "image/bmp",
            Kind::Heif => "image/heic",
            Kind::Avif => "image/avif",
            Kind::Svg => "image/svg+xml",
        }
    }
}

/// sniff recognises a picture by its first bytes.
pub fn sniff(d: &[u8]) -> Result<Kind> {
    if d.starts_with(&[0xFF, 0xD8, 0xFF]) {
        return Ok(Kind::Jpeg);
    }
    if d.starts_with(b"\x89PNG\r\n\x1a\n") {
        return Ok(Kind::Png);
    }
    if d.starts_with(b"GIF87a") || d.starts_with(b"GIF89a") {
        return Ok(Kind::Gif);
    }
    if d.len() >= 12 && &d[0..4] == b"RIFF" && &d[8..12] == b"WEBP" {
        return Ok(Kind::WebP);
    }
    if d.starts_with(b"II*\0") || d.starts_with(b"MM\0*") {
        return Ok(Kind::Tiff);
    }
    if d.starts_with(b"BM") && d.len() > 26 {
        return Ok(Kind::Bmp);
    }
    if d.len() >= 12 && &d[4..8] == b"ftyp" {
        // The major brand, then the compatible brands, decide between AV1
        // (AVIF) and HEVC (HEIC) inside the same HEIF container.
        let size = u32::from_be_bytes([d[0], d[1], d[2], d[3]]) as usize;
        let end = size.clamp(12, d.len().min(256));
        let brands: Vec<&[u8]> = std::iter::once(&d[8..12]).chain(d[16.min(end)..end].chunks_exact(4)).collect();
        if brands.iter().any(|b| *b == b"avif" || *b == b"avis") {
            return Ok(Kind::Avif);
        }
        if brands.iter().any(|b| matches!(*b, b"heic" | b"heix" | b"hevc" | b"hevx" | b"heim" | b"heis" | b"mif1" | b"msf1")) {
            return Ok(Kind::Heif);
        }
    }
    if svg::looks_like_svg(d) {
        return Ok(Kind::Svg);
    }
    bail!("not a picture this server reads")
}

/// What size the caller needs, so a decoder that can decode smaller does.
#[derive(Clone, Copy, Debug)]
pub enum Want {
    /// Every pixel.
    Full,
    /// Something that will be scaled to fit this box: decoding may stop at
    /// any size not smaller than that.
    Fit(u32, u32),
    /// An SVG drawn this wide.
    SvgWidth(u32),
}

/// A decoded picture: upright pixels and its details.
pub struct Picture {
    pub pixels: Rgba,
    pub meta: meta::Source,
}

/// decode reads a picture whole.
pub fn decode(data: &[u8], lim: &Limits, want: Want) -> Result<Picture> {
    let kind = sniff(data)?;
    match kind {
        Kind::Jpeg => jpeg(data, lim, want),
        Kind::Heif | Kind::Avif => heif(kind, data, lim, want),
        Kind::Svg => {
            let px = svg::rasterise(data, lim, want)?;
            Ok(Picture { pixels: px, meta: meta::Source::default() })
        }
        _ => generic(kind, data, lim),
    }
}

/// check refuses a size over the limit.
pub fn check(w: u64, h: u64, lim: &Limits) -> Result<()> {
    if w == 0 || h == 0 {
        bail!("the picture has no pixels");
    }
    if w.saturating_mul(h) > lim.max_pixels {
        bail!("the picture is too large ({w} x {h} pixels; the limit is {} megapixels)", lim.max_pixels / 1_000_000);
    }
    Ok(())
}

/// The box a picture on its side must fill before it is turned upright.
fn unrotated_box(o: Orientation, w: u32, h: u32) -> (u32, u32) {
    match o {
        Orientation::Rotate90 | Orientation::Rotate270 | Orientation::Rotate90FlipH | Orientation::Rotate270FlipH => (h, w),
        _ => (w, h),
    }
}

fn jpeg(data: &[u8], lim: &Limits, want: Want) -> Result<Picture> {
    let hdr = turbojpeg::read_header(data).context("reading the JPEG header")?;
    check(hdr.width as u64, hdr.height as u64, lim)?;
    let src = meta::Source::from_jpeg(data);
    let orientation = src.orientation();
    let mut hdr = hdr;
    let mut scale = turbojpeg::ScalingFactor::ONE;
    // A lossless JPEG is always decoded whole: libjpeg-turbo takes a scale
    // for one and then ignores it.
    if let Want::Fit(bw, bh) = want && !hdr.is_lossless {
        // The smallest of libjpeg-turbo's eighths that still covers the
        // box (turned to the file's own orientation).
        let (bw, bh) = unrotated_box(orientation, bw, bh);
        scale = fit_scale(hdr.width, hdr.height, bw as usize, bh as usize);
        hdr = hdr.scaled(scale);
    }
    let (w, h) = (hdr.width, hdr.height);
    let mut pixels = vec![0u8; crate::pixels::checked_len(w as u32, h as u32)?];
    match hdr.colorspace {
        turbojpeg::Colorspace::CMYK | turbojpeg::Colorspace::YCCK => {
            // CMYK photos from print workflows: decode as CMYK (Adobe's
            // inverted form) and convert simply; good enough to show and edit.
            draw(data, scale, w, turbojpeg::PixelFormat::CMYK, &mut pixels)?;
            for p in pixels.chunks_exact_mut(4) {
                let k = p[3] as u32;
                p[0] = (p[0] as u32 * k / 255) as u8;
                p[1] = (p[1] as u32 * k / 255) as u8;
                p[2] = (p[2] as u32 * k / 255) as u8;
                p[3] = 255;
            }
        }
        _ => {
            draw(data, scale, w, turbojpeg::PixelFormat::RGBA, &mut pixels)?;
            if pixels.last() != Some(&255) {
                bail!("decoding the JPEG: it is too damaged to draw");
            }
        }
    }
    let px = Rgba::from_vec(w as u32, h as u32, pixels)?;
    Ok(Picture { pixels: upright(px, orientation), meta: src })
}

/// draw decodes a JPEG into pixels: rows of w, four bytes each, at the size
/// its header gives at this scale. libjpeg-turbo is called directly, not
/// through the crate's Decompressor, because a file with slight damage (cut
/// short, stray bytes before a marker) is drawn all the same, with a warning
/// the crate reports as a failure. Browsers show such files too. The crate's
/// own check of the size is not made here either: a lossless JPEG must come
/// with a scale of one.
fn draw(data: &[u8], scale: turbojpeg::ScalingFactor, w: usize, format: turbojpeg::PixelFormat, pixels: &mut [u8]) -> Result<()> {
    use turbojpeg::{libc::c_int, raw};
    let scale = raw::tjscalingfactor { num: scale.num() as c_int, denom: scale.denom() as c_int };
    // SAFETY: the decoder is made, used and freed here only. It reads
    // data.len() bytes of data, and writes as many rows as the header says at
    // this scale, each of w pixels of four bytes, which is what pixels was
    // sized from: every kind but the lossless one is scaled, rounded up as
    // ScalingFactor::scale does. A file of more than 8 bits a colour is
    // refused before a row is written.
    let failed = unsafe {
        let d = raw::tj3Init(raw::TJINIT_TJINIT_DECOMPRESS as c_int);
        if d.is_null() {
            bail!("starting the JPEG decoder");
        }
        // A progressive JPEG can hold thousands of tiny scans, each a full
        // pass over the picture: a known way to make decoders spin.
        let drawn = raw::tj3Set(d, raw::TJPARAM_TJPARAM_SCANLIMIT as c_int, 500) == 0
            && raw::tj3SetScalingFactor(d, scale) == 0
            && (raw::tj3Decompress8(d, data.as_ptr(), data.len() as raw::size_t, pixels.as_mut_ptr(), (w * 4) as c_int, format as c_int) == 0
                || raw::tj3GetErrorCode(d) == raw::TJERR_TJERR_WARNING as c_int);
        let failed = (!drawn).then(|| std::ffi::CStr::from_ptr(raw::tj3GetErrorStr(d)).to_string_lossy().into_owned());
        raw::tj3Destroy(d);
        failed
    };
    match failed {
        Some(why) => bail!("decoding the JPEG: {why}"),
        None => Ok(()),
    }
}

/// fit_scale picks the smallest DCT scaling (1/8 to 1) that keeps a
/// w x h picture at least as large as the box on both sides.
fn fit_scale(w: usize, h: usize, bw: usize, bh: usize) -> turbojpeg::ScalingFactor {
    let mut best = turbojpeg::ScalingFactor::ONE;
    for n in 1..=8 {
        let f = turbojpeg::ScalingFactor::new(n, 8);
        if f.scale(w) >= bw.min(w) && f.scale(h) >= bh.min(h) {
            best = f;
            break;
        }
    }
    best
}

fn heif(kind: Kind, data: &[u8], lim: &Limits, want: Want) -> Result<Picture> {
    use libheif_rs::{ColorSpace, DecodingOptions, HeifContext, LibHeif, RgbChroma, SecurityLimits};
    let lib = LibHeif::new();
    let mut ctx = HeifContext::new()?;
    let mut sl = SecurityLimits::new();
    sl.set_max_image_size_pixels(lim.max_pixels);
    sl.set_max_total_memory(2 << 30);
    ctx.set_security_limits(&sl)?;
    ctx.set_max_decoding_threads(lim.threads.clamp(1, 16) as u32);
    ctx.read_bytes(data).context("reading the HEIF container")?;
    let primary = ctx.primary_image_handle().context("the file has no picture")?;
    check(primary.width() as u64, primary.height() as u64, lim)?;
    let src = meta::Source::from_heif(&primary);
    // A small request is served from the file's own preview when that is
    // large enough: phones store one, and decoding it is many times faster.
    let mut handle = primary;
    if let Want::Fit(bw, bh) = want {
        let mut ids = vec![0; handle.number_of_thumbnails()];
        handle.thumbnail_ids(&mut ids);
        for id in ids {
            if let Ok(t) = handle.thumbnail(id) {
                if t.width() >= bw.min(handle.width()) && t.height() >= bh.min(handle.height()) {
                    handle = t;
                    break;
                }
            }
        }
    }
    let mut opts = DecodingOptions::new().context("decoding options")?;
    opts.set_convert_hdr_to_8bit(true);
    let img = lib
        .decode(&handle, ColorSpace::Rgb(RgbChroma::Rgba), Some(opts))
        .with_context(|| format!("decoding the {} picture", kind.name()))?;
    let plane = img.planes().interleaved.context("no pixels")?;
    let (w, h) = (plane.width, plane.height);
    let mut px = Vec::with_capacity(crate::pixels::checked_len(w, h)?);
    for row in plane.data.chunks(plane.stride).take(h as usize) {
        px.extend_from_slice(&row[..(w as usize * 4)]);
    }
    Ok(Picture { pixels: Rgba::from_vec(w, h, px)?, meta: src })
}

fn generic(kind: Kind, data: &[u8], lim: &Limits) -> Result<Picture> {
    let fmt = match kind {
        Kind::Png => image::ImageFormat::Png,
        Kind::Gif => image::ImageFormat::Gif,
        Kind::WebP => image::ImageFormat::WebP,
        Kind::Tiff => image::ImageFormat::Tiff,
        Kind::Bmp => image::ImageFormat::Bmp,
        _ => bail!("no decoder for {}", kind.name()),
    };
    let mut r = ImageReader::with_format(Cursor::new(data), fmt);
    let mut l = image::Limits::default();
    l.max_alloc = Some(lim.max_pixels.saturating_mul(8));
    r.limits(l);
    let mut dec = r.into_decoder().context("reading the picture")?;
    let (w, h) = dec.dimensions();
    check(w as u64, h as u64, lim)?;
    let orientation = dec.orientation().unwrap_or(Orientation::NoTransforms);
    let src = meta::Source {
        exif: dec.exif_metadata().ok().flatten().map(meta::strip_exif_prefix),
        icc: dec.icc_profile().ok().flatten(),
        xmp: dec.xmp_metadata().ok().flatten(),
    };
    let px = DynamicImage::from_decoder(dec).context("decoding the picture")?;
    Ok(Picture { pixels: upright(into_rgba(px)?, orientation), meta: src })
}

/// upright turns a picture as its EXIF orientation says, with the
/// engine's own parallel turn and flip (the image crate's are one thread,
/// seconds on a 50-megapixel photo).
fn upright(px: Rgba, o: Orientation) -> Rgba {
    use crate::job::Axis;
    use crate::ops::{flip, rotate};
    match o {
        Orientation::NoTransforms => px,
        Orientation::FlipHorizontal => flip(px, Axis::H),
        Orientation::Rotate180 => rotate(px, 2),
        Orientation::FlipVertical => flip(px, Axis::V),
        Orientation::Rotate90FlipH => flip(rotate(px, 1), Axis::H),
        Orientation::Rotate90 => rotate(px, 1),
        Orientation::Rotate270FlipH => flip(rotate(px, 3), Axis::H),
        Orientation::Rotate270 => rotate(px, 3),
    }
}

fn into_rgba(img: DynamicImage) -> Result<Rgba> {
    let rgba = img.into_rgba8();
    let (w, h) = rgba.dimensions();
    Rgba::from_vec(w, h, rgba.into_raw())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_lossless_jpeg_is_decoded_whole_for_a_small_box() {
        let (w, h) = (64usize, 48usize);
        let rgb: Vec<u8> = (0..w * h * 3).map(|i| (i * 7 % 251) as u8).collect();
        let mut c = turbojpeg::Compressor::new().unwrap();
        c.set_lossless(true).unwrap();
        let image = turbojpeg::Image { pixels: rgb.as_slice(), width: w, pitch: w * 3, height: h, format: turbojpeg::PixelFormat::RGB };
        let file = c.compress_to_vec(image).unwrap();
        assert!(turbojpeg::read_header(&file).unwrap().is_lossless);
        let lim = Limits::default();
        let p = decode(&file, &lim, Want::Fit(8, 8)).unwrap().pixels;
        assert_eq!((p.w, p.h), (w as u32, h as u32));
        assert!(p.px.chunks_exact(4).zip(rgb.chunks_exact(3)).all(|(a, b)| a[..3] == *b && a[3] == 255));
    }
}
