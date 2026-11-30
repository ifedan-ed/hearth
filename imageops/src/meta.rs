//! A picture's details: EXIF (camera, date, place), the colour profile and
//! XMP. Read from the source, summarised for the viewer's sidebar,
//! carried into a rendered copy as the person chose, or removed from a
//! file without decoding it.
//!
//! What is never carried into a rendered copy, whatever was chosen: the
//! EXIF preview picture (it would show the picture as it was before a
//! crop or a redaction), the orientation (the pixels are upright now) and
//! the stored pixel size (it would be wrong). Removing the place also
//! removes XMP, which can hold the place a second time.

use anyhow::{Context, Result, bail};
use exif::{In, Tag, Value};
use img_parts::{Bytes, DynImage, ImageEXIF, ImageICC};
use image::metadata::Orientation;
use serde::Serialize;

use crate::job::{Keep, Strip};

/// The details as found in the source.
#[derive(Default, Clone)]
pub struct Source {
    /// EXIF as TIFF data (starting "II*" or "MM*").
    pub exif: Option<Vec<u8>>,
    pub icc: Option<Vec<u8>>,
    pub xmp: Option<Vec<u8>>,
}

/// What a rendered copy carries.
#[derive(Default)]
pub struct Carried {
    pub exif: Option<Vec<u8>>,
    pub icc: Option<Vec<u8>>,
    pub xmp: Option<Vec<u8>>,
}

const XMP_JPEG: &[u8] = b"http://ns.adobe.com/xap/1.0/\0";

/// strip_exif_prefix drops the "Exif\0\0" some containers put in front.
pub fn strip_exif_prefix(mut d: Vec<u8>) -> Vec<u8> {
    if d.starts_with(b"Exif\0\0") {
        d.drain(..6);
    }
    d
}

impl Source {
    /// from_jpeg reads the segments before the picture data.
    pub fn from_jpeg(data: &[u8]) -> Source {
        let Ok(j) = img_parts::jpeg::Jpeg::from_bytes(Bytes::copy_from_slice(data)) else {
            return Source::default();
        };
        let xmp = j
            .segments_by_marker(img_parts::jpeg::markers::APP1)
            .find(|s| s.contents().starts_with(XMP_JPEG))
            .map(|s| s.contents()[XMP_JPEG.len()..].to_vec());
        Source { exif: j.exif().map(|b| b.to_vec()), icc: j.icc_profile().map(|b| b.to_vec()), xmp }
    }

    /// from_heif reads the primary picture's metadata blocks.
    pub fn from_heif(h: &libheif_rs::ImageHandle) -> Source {
        let mut s = Source::default();
        for m in h.all_metadata() {
            match &m.item_type.0 {
                // An Exif block starts with the offset of the TIFF header.
                b"Exif" if m.raw_data.len() > 4 => {
                    let off = u32::from_be_bytes([m.raw_data[0], m.raw_data[1], m.raw_data[2], m.raw_data[3]]) as usize;
                    if let Some(t) = m.raw_data.get(4 + off..) {
                        s.exif = Some(t.to_vec());
                    }
                }
                b"mime" if m.content_type == "application/rdf+xml" => s.xmp = Some(m.raw_data.clone()),
                _ => {}
            }
        }
        if let Some(libheif_rs::ColorProfileRaw { data, .. }) = h.color_profile_raw() {
            s.icc = Some(data);
        }
        s
    }

    fn parsed(&self) -> Option<exif::Exif> {
        let raw = self.exif.as_ref()?;
        exif::Reader::new().continue_on_error(true).read_raw(raw.clone()).or_else(|e| e.distill_partial_result(|_| {})).ok()
    }

    /// The EXIF orientation (upright when there is none).
    pub fn orientation(&self) -> Orientation {
        self.parsed()
            .and_then(|e| e.get_field(Tag::Orientation, In::PRIMARY).and_then(|f| f.value.get_uint(0)))
            .and_then(|v| Orientation::from_exif(v as u8))
            .unwrap_or(Orientation::NoTransforms)
    }

    /// summary is what the viewer's sidebar shows.
    pub fn summary(&self) -> Option<Summary> {
        let e = self.parsed()?;
        let text = |t: Tag| {
            e.get_field(t, In::PRIMARY).and_then(|f| match &f.value {
                Value::Ascii(v) => v.first().map(|s| String::from_utf8_lossy(s).trim().trim_end_matches('\0').to_string()),
                _ => None,
            })
            .filter(|s| !s.is_empty())
        };
        let rational = |t: Tag| {
            e.get_field(t, In::PRIMARY).and_then(|f| match &f.value {
                Value::Rational(v) => v.first().map(|r| r.to_f64()),
                _ => None,
            })
        };
        let uint = |t: Tag| e.get_field(t, In::PRIMARY).and_then(|f| f.value.get_uint(0));
        let taken = text(Tag::DateTimeOriginal).or_else(|| text(Tag::DateTime)).map(|d| {
            // "2024:05:01 10:20:30" to ISO 8601, with the offset when known.
            let mut iso = d.replacen(':', "-", 2).replacen(' ', "T", 1);
            if let Some(off) = text(Tag::OffsetTimeOriginal) {
                iso.push_str(&off);
            }
            iso
        });
        let s = Summary {
            make: text(Tag::Make),
            model: text(Tag::Model),
            lens: text(Tag::LensModel),
            taken,
            exposure: rational(Tag::ExposureTime),
            f_number: rational(Tag::FNumber),
            iso: uint(Tag::PhotographicSensitivity),
            focal_mm: rational(Tag::FocalLength),
            location: location(&e),
        };
        Some(s)
    }
}

/// The camera details the sidebar shows.
#[derive(Serialize, Default, Debug)]
pub struct Summary {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub make: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub model: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub lens: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub taken: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub exposure: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub f_number: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub iso: Option<u32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub focal_mm: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub location: Option<Location>,
}

/// Where a picture was taken, in degrees (south and west negative).
#[derive(Serialize, Debug)]
pub struct Location {
    pub lat: f64,
    pub lon: f64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub alt: Option<f64>,
}

fn location(e: &exif::Exif) -> Option<Location> {
    let dms = |t: Tag| {
        e.get_field(t, In::PRIMARY).and_then(|f| match &f.value {
            Value::Rational(v) if v.len() == 3 => Some(v[0].to_f64() + v[1].to_f64() / 60.0 + v[2].to_f64() / 3600.0),
            _ => None,
        })
    };
    let reference = |t: Tag| {
        e.get_field(t, In::PRIMARY).and_then(|f| match &f.value {
            Value::Ascii(v) => v.first().and_then(|s| s.first().copied()),
            _ => None,
        })
    };
    let mut lat = dms(Tag::GPSLatitude)?;
    let mut lon = dms(Tag::GPSLongitude)?;
    if reference(Tag::GPSLatitudeRef) == Some(b'S') {
        lat = -lat;
    }
    if reference(Tag::GPSLongitudeRef) == Some(b'W') {
        lon = -lon;
    }
    if !lat.is_finite() || !lon.is_finite() || lat.abs() > 90.0 || lon.abs() > 180.0 {
        return None;
    }
    let alt = e.get_field(Tag::GPSAltitude, In::PRIMARY).and_then(|f| match &f.value {
        Value::Rational(v) => v.first().map(|r| r.to_f64()),
        _ => None,
    });
    Some(Location { lat, lon, alt })
}

/// rebuild writes the source's EXIF again without the preview picture,
/// the pointers the writer makes itself, the orientation and pixel size
/// (after_render), and the place (drop_place).
fn rebuild(raw: &[u8], drop_place: bool, after_render: bool) -> Option<Vec<u8>> {
    let e = exif::Reader::new().continue_on_error(true).read_raw(raw.to_vec()).or_else(|e| e.distill_partial_result(|_| {})).ok()?;
    let mut w = exif::experimental::Writer::new();
    let mut any = false;
    for f in e.fields() {
        if f.ifd_num != In::PRIMARY {
            continue; // the preview picture's own IFD
        }
        let Tag(ctx, _) = f.tag;
        if drop_place && ctx == exif::Context::Gps {
            continue;
        }
        // A maker's notes can hold anything, a place included, in a form
        // only that maker reads: they go with the place.
        if drop_place && f.tag == Tag::MakerNote {
            continue;
        }
        if after_render && matches!(f.tag, Tag::Orientation | Tag::PixelXDimension | Tag::PixelYDimension | Tag::ImageWidth | Tag::ImageLength) {
            continue;
        }
        w.push_field(f);
        any = true;
    }
    if !any {
        return None;
    }
    let mut out = std::io::Cursor::new(Vec::new());
    w.write(&mut out, e.little_endian()).ok()?;
    Some(out.into_inner())
}

/// carry decides what a rendered copy keeps.
pub fn carry(src: &Source, keep: Keep) -> Carried {
    match keep {
        Keep::None => Carried { icc: src.icc.clone(), ..Default::default() },
        Keep::NoLocation => Carried { exif: src.exif.as_deref().and_then(|r| rebuild(r, true, true)), icc: src.icc.clone(), xmp: None },
        Keep::All => Carried { exif: src.exif.as_deref().and_then(|r| rebuild(r, false, true)), icc: src.icc.clone(), xmp: src.xmp.clone() },
    }
}

/// attach writes carried details into an encoded JPEG, PNG or WebP.
pub fn attach(encoded: Vec<u8>, c: &Carried) -> Result<Vec<u8>> {
    if c.exif.is_none() && c.icc.is_none() && c.xmp.is_none() {
        return Ok(encoded);
    }
    let mut img = DynImage::from_bytes(Bytes::from(encoded)).context("re-reading the encoded picture")?.context("unknown container")?;
    if let Some(xmp) = &c.xmp {
        put_xmp(&mut img, xmp);
    }
    img.set_icc_profile(c.icc.clone().map(Bytes::from));
    img.set_exif(c.exif.clone().map(Bytes::from));
    let mut out = Vec::new();
    img.encoder().write_to(&mut out).context("writing the details")?;
    Ok(out)
}

fn put_xmp(img: &mut DynImage, xmp: &[u8]) {
    match img {
        DynImage::Jpeg(j) => {
            let mut contents = XMP_JPEG.to_vec();
            contents.extend_from_slice(xmp);
            if contents.len() < 65533 {
                let seg = img_parts::jpeg::JpegSegment::new_with_contents(img_parts::jpeg::markers::APP1, Bytes::from(contents));
                // After the first segments (JFIF), before the picture data.
                let at = j.segments().len().min(1);
                j.segments_mut().insert(at, seg);
            }
        }
        DynImage::Png(p) => {
            let mut contents = b"XML:com.adobe.xmp\0\0\0\0\0".to_vec();
            contents.extend_from_slice(xmp);
            let at = p.chunks().len().saturating_sub(1).max(1);
            p.chunks_mut().insert(at, img_parts::png::PngChunk::new(*b"iTXt", Bytes::from(contents)));
        }
        DynImage::WebP(w) => {
            w.chunks_mut().push(img_parts::riff::RiffChunk::new(*b"XMP ", img_parts::riff::RiffContent::Data(Bytes::copy_from_slice(xmp))));
        }
    }
}

/// strip_in_place removes the place, or every detail but the colour
/// profile, from a JPEG, PNG or WebP without decoding its pixels: the
/// picture stays exactly as it was. Returns the file and its type.
pub fn strip_in_place(data: &[u8], strip: Strip) -> Result<(Vec<u8>, String)> {
    let Some(mut img) = DynImage::from_bytes(Bytes::copy_from_slice(data)).context("reading the file")? else {
        bail!("details can be removed in place from JPEG, PNG and WebP files only");
    };
    let exif = img.exif();
    let mime = match &mut img {
        DynImage::Jpeg(j) => {
            // XMP and other APP1 blocks, IPTC (APP13) and comments go;
            // the EXIF block is put back below when only the place goes.
            j.segments_mut().retain(|s| {
                let m = s.marker();
                !(m == img_parts::jpeg::markers::APP1 || m == img_parts::jpeg::markers::APP13 || m == img_parts::jpeg::markers::COM)
            });
            "image/jpeg"
        }
        DynImage::Png(p) => {
            p.chunks_mut().retain(|c| !matches!(&c.kind(), b"tEXt" | b"zTXt" | b"iTXt" | b"eXIf" | b"tIME"));
            "image/png"
        }
        DynImage::WebP(w) => {
            w.remove_chunks_by_id(*b"XMP ");
            "image/webp"
        }
    };
    let kept = match strip {
        Strip::All => None,
        Strip::Location => exif.as_deref().and_then(|r| rebuild(r, true, false)),
    };
    img.set_exif(kept.map(Bytes::from));
    let mut out = Vec::new();
    img.encoder().write_to(&mut out).context("writing the file")?;
    Ok((out, mime.into()))
}
