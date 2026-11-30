//! info: what a picture is, read from its header and details without
//! decoding its pixels (except an SVG, which is parsed to know its size).
//! The viewer's sidebar and the editor's start both come from here.

use std::io::Cursor;

use anyhow::{Context, Result};
use image::{AnimationDecoder, ImageDecoder, metadata::Orientation};
use serde::Serialize;

use crate::decode::{self, Kind};
use crate::job::Limits;
use crate::meta;

#[derive(Serialize)]
pub struct Info {
    pub format: &'static str,
    pub mime: &'static str,
    /// The size as shown (turned upright).
    pub width: u32,
    pub height: u32,
    /// The EXIF orientation found (1 upright to 8); the size above already
    /// accounts for it.
    pub orientation: u8,
    pub alpha: bool,
    /// More than one frame (animated GIF, WebP or PNG).
    pub animated: bool,
    pub color_profile: bool,
    pub xmp: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub camera: Option<meta::Summary>,
}

/// read describes a picture.
pub fn read(data: &[u8], lim: &Limits) -> Result<Info> {
    let kind = decode::sniff(data)?;
    let mut info = Info {
        format: kind.name(),
        mime: kind.mime(),
        width: 0,
        height: 0,
        orientation: 1,
        alpha: false,
        animated: false,
        color_profile: false,
        xmp: false,
        camera: None,
    };
    let src: meta::Source;
    let mut orientation = Orientation::NoTransforms;
    match kind {
        Kind::Jpeg => {
            let h = turbojpeg::read_header(data).context("reading the JPEG header")?;
            (info.width, info.height) = (h.width as u32, h.height as u32);
            src = meta::Source::from_jpeg(data);
            orientation = src.orientation();
        }
        Kind::Heif | Kind::Avif => {
            let ctx = libheif_rs::HeifContext::read_from_bytes(data).context("reading the HEIF container")?;
            let p = ctx.primary_image_handle()?;
            // libheif reports the size after the file's own rotation.
            (info.width, info.height, info.alpha) = (p.width(), p.height(), p.has_alpha_channel());
            info.animated = ctx.has_sequence();
            src = meta::Source::from_heif(&p);
        }
        Kind::Svg => {
            // The drawing's own size, as its width, height and viewBox say.
            (info.width, info.height) = crate::svg::natural_size(data, lim.max_pixels)?;
            info.alpha = true;
            src = meta::Source::default();
        }
        _ => {
            let fmt = match kind {
                Kind::Png => image::ImageFormat::Png,
                Kind::Gif => image::ImageFormat::Gif,
                Kind::WebP => image::ImageFormat::WebP,
                Kind::Tiff => image::ImageFormat::Tiff,
                _ => image::ImageFormat::Bmp,
            };
            let mut dec = image::ImageReader::with_format(Cursor::new(data), fmt).into_decoder()?;
            (info.width, info.height) = dec.dimensions();
            info.alpha = dec.color_type().has_alpha();
            orientation = dec.orientation().unwrap_or(Orientation::NoTransforms);
            src = meta::Source {
                exif: dec.exif_metadata().ok().flatten().map(meta::strip_exif_prefix),
                icc: dec.icc_profile().ok().flatten(),
                xmp: dec.xmp_metadata().ok().flatten(),
            };
            info.animated = match kind {
                Kind::Gif => image::codecs::gif::GifDecoder::new(Cursor::new(data))
                    .map(|d| d.into_frames().take(2).filter(|f| f.is_ok()).count() > 1)
                    .unwrap_or(false),
                Kind::WebP => image::codecs::webp::WebPDecoder::new(Cursor::new(data)).map(|d| d.has_animation()).unwrap_or(false),
                Kind::Png => image::codecs::png::PngDecoder::new(Cursor::new(data)).and_then(|d| d.is_apng()).unwrap_or(false),
                _ => false,
            };
        }
    }
    if kind != Kind::Svg {
        decode::check(info.width as u64, info.height as u64, lim)?;
    }
    info.orientation = orientation.to_exif();
    if matches!(orientation, Orientation::Rotate90 | Orientation::Rotate270 | Orientation::Rotate90FlipH | Orientation::Rotate270FlipH) {
        (info.width, info.height) = (info.height, info.width);
    }
    info.color_profile = src.icc.is_some();
    info.xmp = src.xmp.is_some();
    info.camera = src.summary();
    Ok(info)
}
