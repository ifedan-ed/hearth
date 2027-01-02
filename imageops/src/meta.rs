//! A picture's details: EXIF (camera, date, place), the colour profile and
//! XMP. Read from the source, summarised for the viewer's sidebar,
//! carried into a rendered copy as the person chose, or removed from a
//! file without decoding it.
//!
//! What is never carried into a rendered copy, whatever was chosen: the
//! preview pictures in EXIF and XMP (they would show the picture as it was
//! before a crop or a redaction), the orientation (the pixels are upright
//! now) and the stored pixel size (it would be wrong). Removing the place
//! also removes XMP, which can hold the place a second time.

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
        // Details that say none of this (the way up alone) are none to show.
        (s != Summary::default()).then_some(s)
    }
}

/// The camera details the sidebar shows.
#[derive(Serialize, Default, Debug, PartialEq)]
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
#[derive(Serialize, Debug, PartialEq)]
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

/// without_previews is XMP without the small pictures some programs keep in
/// it, or None when they cannot be told from the rest.
fn without_previews(xmp: &[u8]) -> Option<Vec<u8>> {
    const NAME: &str = ":Thumbnails";
    let mut s = std::str::from_utf8(xmp).ok()?.to_string();
    while let Some(at) = s.find(NAME) {
        let open = s[..at].rfind('<')?;
        let close = format!("</{}>", &s[open + 1..at + NAME.len()]);
        let end = open + s[open..].find(&close)? + close.len();
        s.replace_range(open..end, "");
    }
    Some(s.into_bytes())
}

/// carry decides what a rendered copy keeps.
pub fn carry(src: &Source, keep: Keep) -> Carried {
    match keep {
        Keep::None => Carried { icc: src.icc.clone(), ..Default::default() },
        Keep::NoLocation => Carried { exif: src.exif.as_deref().and_then(|r| rebuild(r, true, true)), icc: src.icc.clone(), xmp: None },
        Keep::All => Carried { exif: src.exif.as_deref().and_then(|r| rebuild(r, false, true)), icc: src.icc.clone(), xmp: src.xmp.as_deref().and_then(without_previews) },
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

/// way_up is an EXIF block that says only how the picture is to be turned,
/// or None for one stored upright.
fn way_up(o: Orientation) -> Option<Vec<u8>> {
    if o == Orientation::NoTransforms {
        return None;
    }
    let f = exif::Field { tag: Tag::Orientation, ifd_num: In::PRIMARY, value: Value::Short(vec![o.to_exif() as u16]) };
    let mut w = exif::experimental::Writer::new();
    w.push_field(&f);
    let mut out = std::io::Cursor::new(Vec::new());
    w.write(&mut out, true).ok()?;
    Some(out.into_inner())
}

/// jpeg_end is where a JPEG's own picture ends. Phones put more after it: a
/// second picture with details of its own, a moving picture's video.
fn jpeg_end(d: &[u8]) -> usize {
    let mut i = 2;
    while i + 1 < d.len() {
        if d[i] != 0xFF {
            i += 1;
            continue;
        }
        match d[i + 1] {
            0xD9 => return i + 2,
            // A fill byte: the marker is still to come.
            0xFF => i += 1,
            // A plain 255 in the picture data, and markers of no length.
            0x00..=0x01 | 0xD0..=0xD8 => i += 2,
            _ => {
                let Some(len) = d.get(i + 2..i + 4) else { break };
                i += 2 + u16::from_be_bytes([len[0], len[1]]) as usize;
            }
        }
    }
    d.len()
}

/// strip_in_place removes the place, or every detail but the colour
/// profile and which way up it is, from a JPEG, PNG or WebP without
/// decoding its pixels: the picture looks exactly as it did. Returns the
/// file and its type.
pub fn strip_in_place(data: &[u8], strip: Strip) -> Result<(Vec<u8>, String)> {
    let data = if data.starts_with(&[0xFF, 0xD8]) { &data[..jpeg_end(data)] } else { data };
    let Some(mut img) = DynImage::from_bytes(Bytes::copy_from_slice(data)).context("reading the file")? else {
        bail!("details can be removed in place from JPEG, PNG and WebP files only");
    };
    let src = Source { exif: img.exif().map(|b| strip_exif_prefix(b.to_vec())), ..Default::default() };
    let mime = match &mut img {
        DynImage::Jpeg(j) => {
            // Of the blocks beside the picture only three stay: the basic
            // one (APP0), the colour profile and Adobe's colour marker. XMP,
            // IPTC, comments and the makers' own blocks go; what is kept of
            // the EXIF block is put back below.
            use img_parts::jpeg::markers::{APP0, APP2, APP14, APP15, COM};
            j.segments_mut().retain(|s| match s.marker() {
                APP0 | APP14 => true,
                APP2 => s.contents().starts_with(b"ICC_PROFILE\0"),
                m => m != COM && !(APP0..=APP15).contains(&m),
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
        Strip::Location => src.exif.as_deref().and_then(|r| rebuild(r, true, false)),
    };
    let kept = kept.or_else(|| way_up(src.orientation()));
    img.set_exif(kept.map(Bytes::from));
    let mut out = Vec::new();
    img.encoder().write_to(&mut out).context("writing the file")?;
    Ok((out, mime.into()))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_jpeg_ends_at_its_own_end_marker() {
        // A segment that holds an end marker in its content, a scan with a
        // plain 255 and a restart marker, then a second picture.
        let mut d = vec![0xFF, 0xD8, 0xFF, 0xE1, 0, 4, 0xFF, 0xD9, 0xFF, 0xDA, 0, 2, 1, 0xFF, 0, 2, 0xFF, 0xD0, 3, 0xFF, 0xD9];
        let end = d.len();
        assert_eq!(jpeg_end(&d), end);
        d.extend([0xFF, 0xD8, 0xFF, 0xD9]);
        assert_eq!(jpeg_end(&d), end);
        // Cut short: all of it.
        assert_eq!(jpeg_end(&d[..end - 2]), end - 2);
        assert_eq!(jpeg_end(&d[..3]), 3);
    }

    #[test]
    fn a_stripped_jpeg_keeps_only_what_its_colours_need() {
        let block = |m: u8, c: &[u8]| [&[0xFF, m, 0, c.len() as u8 + 2][..], c].concat();
        let keep = [block(0xE0, b"JFIF\0"), block(0xE2, b"ICC_PROFILE\0\x01\x01profile"), block(0xEE, b"Adobe")].concat();
        let gone: Vec<u8> = (0xE1..=0xEF).chain([0xFE]).filter(|&m| m != 0xEE).flat_map(|m| block(m, b"SECRET")).collect();
        let picture = [&block(0xDA, &[1])[..], &[5, 6, 0xFF, 0xD9]].concat();
        let file = [&[0xFF, 0xD8][..], &keep, &gone, &picture].concat();
        let want = [&[0xFF, 0xD8][..], &keep, &picture].concat();
        for strip in [Strip::All, Strip::Location] {
            assert_eq!(strip_in_place(&file, strip).unwrap().0, want);
        }
    }

    #[test]
    fn xmp_is_carried_without_its_previews() {
        let with = b"<rdf:Description><xmp:Thumbnails><rdf:Alt>AAAA</rdf:Alt></xmp:Thumbnails><dc:title>T</dc:title></rdf:Description>";
        assert_eq!(without_previews(with).unwrap(), b"<rdf:Description><dc:title>T</dc:title></rdf:Description>");
        assert_eq!(without_previews(b"<dc:title>T</dc:title>").unwrap(), b"<dc:title>T</dc:title>");
        assert!(without_previews(b"<xmp:Thumbnails>cut short").is_none());
    }

    #[test]
    fn the_way_up_is_written_as_it_is_read() {
        for n in 2..=8 {
            let o = Orientation::from_exif(n).unwrap();
            let src = Source { exif: way_up(o), ..Default::default() };
            assert_eq!(src.orientation(), o);
            assert!(src.summary().is_none());
        }
        assert!(way_up(Orientation::NoTransforms).is_none());
    }
}
