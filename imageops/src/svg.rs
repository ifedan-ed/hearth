//! SVG drawn to pixels with resvg: thumbnails and previews of SVG files,
//! SVG exported as PNG at a chosen size, and the layers the editor sends
//! (annotations, text watermarks), which are SVG too.
//!
//! What comes here has already been through Hearth's sanitiser
//! (internal/svgsafe) where it came from a person; this side does not rely
//! on that: resvg never runs scripts, nothing outside the file is loaded
//! (a reference to a file or an address resolves to nothing), an embedded
//! picture is checked against the pixel limit before it is decoded, and
//! the drawing's size is capped. The only fonts are the ones built in:
//! DejaVu Sans, regular and bold, used for every family but Anton, the
//! heavy narrow letters of the editor's Text tool. So a drawing looks the
//! same on every server and nothing is read from the disk.

use std::sync::{Arc, OnceLock};

use anyhow::{Context, Result, bail};
use resvg::{tiny_skia, usvg};

use crate::decode::Want;
use crate::job::Limits;
use crate::pixels::Rgba;

/// The longest side an SVG is drawn at when no size is asked for.
const NATURAL_MAX: u32 = 4096;

/// The built-in fonts.
fn fonts() -> Arc<usvg::fontdb::Database> {
    static DB: OnceLock<Arc<usvg::fontdb::Database>> = OnceLock::new();
    DB.get_or_init(|| {
        let mut db = usvg::fontdb::Database::new();
        db.load_font_data(include_bytes!("../fonts/DejaVuSans.ttf").to_vec());
        db.load_font_data(include_bytes!("../fonts/DejaVuSans-Bold.ttf").to_vec());
        db.load_font_data(include_bytes!("../fonts/Anton-Regular.ttf").to_vec());
        db.set_sans_serif_family("DejaVu Sans");
        db.set_serif_family("DejaVu Sans");
        db.set_monospace_family("DejaVu Sans");
        db.set_cursive_family("DejaVu Sans");
        db.set_fantasy_family("DejaVu Sans");
        Arc::new(db)
    })
    .clone()
}

/// looks_like_svg says whether text starts like an SVG document.
pub fn looks_like_svg(d: &[u8]) -> bool {
    let head = &d[..d.len().min(4096)];
    let Ok(s) = std::str::from_utf8(head).or_else(|e| std::str::from_utf8(&head[..e.valid_up_to()])) else {
        return false;
    };
    let s = s.trim_start_matches('\u{feff}').trim_start();
    s.starts_with('<') && s.contains("<svg")
}

/// parse reads an SVG with Hearth's options.
fn parse(data: &[u8], max_pixels: u64) -> Result<usvg::Tree> {
    let mut opt = usvg::Options::default();
    opt.fontdb = fonts();
    opt.font_family = "DejaVu Sans".into();
    // Files and addresses resolve to nothing; embedded pictures only when
    // their header says they fit the limit.
    opt.image_href_resolver = usvg::ImageHrefResolver {
        resolve_data: Box::new(move |mime, data, o| {
            if mime != "image/svg+xml" {
                let (w, h) = image::ImageReader::new(std::io::Cursor::new(data.as_slice()))
                    .with_guessed_format()
                    .ok()?
                    .into_dimensions()
                    .ok()?;
                if w == 0 || h == 0 || (w as u64) * (h as u64) > max_pixels {
                    return None;
                }
            }
            (usvg::ImageHrefResolver::default_data_resolver())(mime, data, o)
        }),
        resolve_string: Box::new(|_, _| None),
    };
    usvg::Tree::from_data(data, &opt).context("reading the SVG")
}

/// natural_size is the drawing's size in pixels as the file states it
/// (at least 1 x 1).
pub fn natural_size(data: &[u8], max_pixels: u64) -> Result<(u32, u32)> {
    let size = parse(data, max_pixels)?.size();
    Ok(((size.width().round() as u32).max(1), (size.height().round() as u32).max(1)))
}

/// rasterise draws an SVG file: at its natural size (capped), fitted to a
/// box, or at a width.
pub fn rasterise(data: &[u8], lim: &Limits, want: Want) -> Result<Rgba> {
    let tree = parse(data, lim.max_pixels)?;
    let size = tree.size();
    let (sw, sh) = (size.width() as f64, size.height() as f64);
    if !(sw > 0.0 && sh > 0.0) {
        bail!("the SVG has no size");
    }
    let scale = match want {
        Want::Full => (NATURAL_MAX as f64 / sw.max(sh)).min(1.0),
        Want::Fit(bw, bh) => (bw as f64 / sw).min(bh as f64 / sh),
        Want::SvgWidth(w) => w as f64 / sw,
    };
    let w = ((sw * scale).round() as u32).max(1);
    let h = ((sh * scale).round() as u32).max(1);
    crate::decode::check(w as u64, h as u64, lim)?;
    draw(&tree, w, h, sw, sh)
}

/// draw renders a tree into a w x h pixmap, stretched from sw x sh.
fn draw(tree: &usvg::Tree, w: u32, h: u32, sw: f64, sh: f64) -> Result<Rgba> {
    let mut pm = tiny_skia::Pixmap::new(w, h).context("the drawing is too large")?;
    let t = tiny_skia::Transform::from_scale((w as f64 / sw) as f32, (h as f64 / sh) as f32);
    resvg::render(tree, t, &mut pm.as_mut());
    Ok(unpremultiply(pm))
}

/// layer draws an SVG over the whole of a w x h picture (its viewBox is
/// stretched to the picture), for the editor's layers.
pub fn layer(data: &[u8], w: u32, h: u32, max_pixels: u64) -> Result<Rgba> {
    let tree = parse(data, max_pixels)?;
    let size = tree.size();
    draw(&tree, w, h, size.width() as f64, size.height() as f64)
}

/// tiny-skia keeps premultiplied colour; the rest of the engine does not.
fn unpremultiply(pm: tiny_skia::Pixmap) -> Rgba {
    let (w, h) = (pm.width(), pm.height());
    let mut px = pm.take();
    for p in px.chunks_exact_mut(4) {
        let a = p[3] as u32;
        if a != 0 && a != 255 {
            p[0] = ((p[0] as u32 * 255 + a / 2) / a).min(255) as u8;
            p[1] = ((p[1] as u32 * 255 + a / 2) / a).min(255) as u8;
            p[2] = ((p[2] as u32 * 255 + a / 2) / a).min(255) as u8;
        }
    }
    Rgba { w, h, px }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// ink is the box around what the text draws: its width and height.
    fn ink(family: &str, text: &str) -> (u32, u32) {
        let svg = format!(
            r##"<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 600 200"><text x="300" y="150" text-anchor="middle" font-family="{family}" font-size="100" fill="#fff">{text}</text></svg>"##
        );
        let p = layer(svg.as_bytes(), 600, 200, 1 << 24).unwrap();
        let on = |x: u32, y: u32| p.px[((y * p.w + x) * 4 + 3) as usize] > 128;
        let xs: Vec<u32> = (0..p.w).filter(|&x| (0..p.h).any(|y| on(x, y))).collect();
        let ys: Vec<u32> = (0..p.h).filter(|&y| (0..p.w).any(|x| on(x, y))).collect();
        (xs.last().map_or(0, |l| l - xs[0] + 1), ys.last().map_or(0, |l| l - ys[0] + 1))
    }

    #[test]
    fn anton_is_its_own_letters_and_other_names_are_dejavu() {
        // Anton's capitals are 0.86 of the size, DejaVu Sans's 0.73.
        let (narrow, tall) = ink("Anton, DejaVu Sans, sans-serif", "HHHH");
        let (wide, low) = ink("DejaVu Sans, sans-serif", "HHHH");
        assert!((84..=88).contains(&tall) && (71..=75).contains(&low), "{tall} {low}");
        assert!(narrow < wide, "{narrow} {wide}");
        assert_eq!(ink("Impact", "HHHH"), (wide, low));
        // A letter Anton has not is drawn from DejaVu Sans, not left out.
        assert!(ink("Anton, DejaVu Sans, sans-serif", "\u{645}").0 > 10);
    }
}
