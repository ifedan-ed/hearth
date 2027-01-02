//! A job: what the caller asks for, and the report that answers it.
//!
//! Five commands share one shape (an input file in the job's folder, some
//! settings, an output file): `info` reads a picture's size, format and
//! details; `thumbnail` makes a small upright copy fast; `render` applies a
//! list of operations and writes the result in a chosen format; `metadata`
//! removes location or all details from a file without touching its
//! pixels; `lottie` draws a Lottie animation into an animated WebP. The
//! operations are plain data (Op), so Hearth's editor, its batch actions
//! and later the Copilot all ask for edits the same way.

use std::path::{Path, PathBuf};
use std::time::Instant;

use anyhow::{Context, Result, bail};
use serde::{Deserialize, Serialize};

use crate::{colour, decode, encode, info, lottie, meta, ops, resize, sandbox};

/// One job, as read from stdin.
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Job {
    pub cmd: Cmd,
    /// The picture to read: a plain file name inside the folder.
    pub input: String,
    #[serde(default)]
    pub limits: Limits,
    /// render: the operations, in order.
    #[serde(default)]
    pub ops: Vec<Op>,
    /// The picture editor saves still images. A thumbnail or another
    /// caller taking just one frame leaves this off.
    #[serde(default)]
    pub still_only: bool,
    /// render, thumbnail, metadata: where and how to write the result.
    pub output: Option<Output>,
    /// thumbnail: the box the result fits in (never enlarged).
    pub max_width: Option<u32>,
    pub max_height: Option<u32>,
    /// render of an SVG: the width to draw it at (its height follows the
    /// drawing's proportions). Raster pictures ignore it.
    pub svg_width: Option<u32>,
    /// metadata: what to remove.
    pub strip: Option<Strip>,
    /// lottie: the bounds of the animated sticker to make (lottie.rs).
    pub lottie: Option<lottie::Spec>,
}

#[derive(Deserialize, Clone, Copy, PartialEq, Eq, Debug)]
#[serde(rename_all = "snake_case")]
pub enum Cmd {
    Info,
    Thumbnail,
    Render,
    Metadata,
    /// The input is a Lottie animation's JSON; the output an animated
    /// WebP (lottie.rs).
    Lottie,
}

/// Limits the caller sets per job, on top of the process limits it sets
/// from outside (memory, time).
#[derive(Deserialize, Clone, Copy)]
#[serde(deny_unknown_fields)]
pub struct Limits {
    /// The most pixels (width x height) a picture may have, checked from
    /// its header before anything is decoded.
    pub max_pixels: u64,
    /// Threads for decoding, resizing and colour work.
    pub threads: usize,
}

impl Default for Limits {
    fn default() -> Self {
        Limits { max_pixels: 100_000_000, threads: 2 }
    }
}

/// Where a result goes and in what form.
#[derive(Deserialize, Clone)]
#[serde(deny_unknown_fields)]
pub struct Output {
    /// A plain file name inside the folder.
    pub name: String,
    /// render: jpeg, png, webp, avif, gif, bmp, tiff or ico. thumbnail:
    /// chosen by the engine.
    pub format: Option<encode::Format>,
    /// 1 to 100 for jpeg, webp and avif; ignored for png.
    #[serde(default = "default_quality")]
    pub quality: u8,
    /// What happens to the picture's details (camera, date, place).
    #[serde(default)]
    pub metadata: Keep,
    /// Convert the colours from the picture's profile to sRGB (and leave
    /// the profile out). AVIF is always converted: ravif writes no
    /// profile, so a wide-gamut photo would otherwise look dull.
    #[serde(default)]
    pub srgb: bool,
    /// The most bytes the file may have: the quality is lowered to fit,
    /// and if even a low quality is too large, the picture is made
    /// smaller (encode::to_size).
    #[serde(default)]
    pub max_bytes: Option<u64>,
}

fn default_quality() -> u8 {
    85
}

/// What of a picture's details is written into a rendered copy. The colour
/// profile is kept (it is how the colours are meant, not a detail about
/// the person) unless the colours are converted to sRGB (Output.srgb).
#[derive(Deserialize, Clone, Copy, PartialEq, Eq, Default, Debug)]
#[serde(rename_all = "snake_case")]
pub enum Keep {
    /// Camera, date and place stay (the embedded preview never does: it
    /// would show the picture as it was before the edit).
    #[default]
    All,
    /// Everything but the place.
    NoLocation,
    /// None of it.
    None,
}

/// metadata: what to remove from a file in place.
#[derive(Deserialize, Clone, Copy, PartialEq, Eq, Debug)]
#[serde(rename_all = "snake_case")]
pub enum Strip {
    Location,
    All,
}

/// One operation. Positions and sizes of crops, boxes and layers are
/// fractions (0 to 1) of the picture as it is at that step, so an edit
/// made on a small preview applies unchanged to the full picture.
#[derive(Deserialize, Serialize, Clone, Debug)]
#[serde(tag = "op", rename_all = "snake_case", deny_unknown_fields)]
pub enum Op {
    /// Quarter turns clockwise (1 to 3).
    Rotate { turns: u8 },
    /// Mirror: "h" left to right, "v" top to bottom.
    Flip { axis: Axis },
    /// Turn by a small angle (-45 to 45 degrees, clockwise positive) and
    /// cut to the largest rectangle of the same proportions inside, so no
    /// empty corners show.
    Straighten { degrees: f64 },
    /// Turn by any angle (-180 to 180 degrees, clockwise positive) and keep
    /// the whole picture: the canvas grows and the corners take `fill`
    /// (ops::angle).
    Angle { degrees: f64, fill: String },
    /// Keep a rectangle.
    Crop { x: f64, y: f64, w: f64, h: f64 },
    /// Light and colour; each -100 to 100 (sharpness 0 to 100), 0 leaves
    /// it as it is. The formulas are in adjust.rs and mirrored by the
    /// editor's live preview.
    Adjust(crate::adjust::Adjust),
    /// Fill boxes with a colour, replacing the pixels under them.
    Redact { rects: Vec<Rect>, color: String },
    /// Draw an SVG layer (the editor's arrows, boxes, text and pen lines)
    /// over the whole picture: its viewBox spans the picture.
    Overlay { file: String },
    /// A text or a picture placed in a corner, the middle or tiled.
    Watermark(ops::Watermark),
    /// Scale by a percentage, to a longest side, or to a box (fit inside,
    /// fit and pad, fill and cut, or exact): resize.rs.
    Resize(resize::Spec),
    /// Widen or heighten the canvas to a ratio, the picture unscaled at
    /// position (frame.rs).
    Pad { ratio_w: f64, ratio_h: f64, fill: String, #[serde(default)] position: Option<String> },
    /// A frame of even width, a fraction of the shorter side (frame.rs).
    Border { size: f64, fill: String },
}

#[derive(Deserialize, Serialize, Clone, Copy, Debug, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum Axis {
    H,
    V,
}

/// A rectangle in fractions of the picture.
#[derive(Deserialize, Serialize, Clone, Copy, Debug)]
#[serde(deny_unknown_fields)]
pub struct Rect {
    pub x: f64,
    pub y: f64,
    pub w: f64,
    pub h: f64,
}

/// The answer to a job.
#[derive(Serialize, Default)]
pub struct Report {
    pub ok: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    /// info: what the picture is.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub info: Option<info::Info>,
    /// thumbnail, render, metadata: what was written.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub output: Option<Written>,
    /// Which confinement held (sandbox.rs).
    pub sandbox: String,
    /// Milliseconds per stage, and the process's peak memory, for the
    /// figures in docs/performance.md.
    pub timing: Timing,
}

#[derive(Serialize, Default)]
pub struct Timing {
    pub decode_ms: u64,
    pub ops_ms: u64,
    pub encode_ms: u64,
    pub total_ms: u64,
    pub peak_rss_mb: u64,
}

/// A written file.
#[derive(Serialize)]
pub struct Written {
    pub name: String,
    pub mime: String,
    pub width: u32,
    pub height: u32,
    pub bytes: u64,
    /// The quality a size limit chose (Output.max_bytes).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub quality: Option<u8>,
    /// lottie: the frames of the animated WebP.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub frames: Option<u32>,
}

impl Report {
    pub fn failed(msg: String) -> Report {
        Report { ok: false, error: Some(msg), ..Default::default() }
    }
}

/// The path of a plain file name inside the job's folder; anything with
/// a folder in it is refused (the sandbox would refuse it anyway).
pub fn in_root(root: &Path, name: &str) -> Result<PathBuf> {
    if name.is_empty() || name.contains('/') || name.contains('\\') || name == "." || name == ".." {
        bail!("{name:?} is not a plain file name");
    }
    Ok(root.join(name))
}

/// execute does a job and reports, catching every error into the report.
pub fn execute(root: &Path, job: Job, sb: sandbox::State, started: Instant) -> Report {
    let mut timing = Timing::default();
    let result = rayon::ThreadPoolBuilder::new()
        .num_threads(job.limits.threads.clamp(1, 16))
        .build()
        .context("starting threads")
        .and_then(|pool| pool.install(|| dispatch(root, &job, &mut timing)));
    timing.total_ms = started.elapsed().as_millis() as u64;
    timing.peak_rss_mb = peak_rss_mb();
    let mut report = match result {
        Ok(r) => r,
        Err(e) => Report::failed(format!("{e:#}")),
    };
    report.sandbox = sb.to_string();
    report.timing = timing;
    report
}

fn dispatch(root: &Path, job: &Job, t: &mut Timing) -> Result<Report> {
    let input = in_root(root, &job.input)?;
    let data = std::fs::read(&input).context("reading the picture")?;
    match job.cmd {
        Cmd::Info => {
            let at = Instant::now();
            let i = info::read(&data, &job.limits)?;
            t.decode_ms = at.elapsed().as_millis() as u64;
            Ok(Report { ok: true, info: Some(i), ..Default::default() })
        }
        Cmd::Thumbnail => {
            let out = job.output.as_ref().context("thumbnail needs an output")?;
            let (mw, mh) = (job.max_width.unwrap_or(256), job.max_height.unwrap_or(256));
            if mw == 0 || mh == 0 || mw > 8192 || mh > 8192 {
                bail!("thumbnail size {mw}x{mh} is out of range");
            }
            let at = Instant::now();
            let pic = decode::decode(&data, &job.limits, decode::Want::Fit(mw, mh))?;
            t.decode_ms = at.elapsed().as_millis() as u64;
            let at = Instant::now();
            let mut small = ops::fit_inside(&pic.pixels, mw, mh)?;
            // It is written without a profile, so in sRGB. A profile that
            // cannot be read leaves the colours as they came.
            let _ = colour::to_srgb(&mut small, pic.meta.icc.as_deref());
            t.ops_ms = at.elapsed().as_millis() as u64;
            let at = Instant::now();
            let fmt = if small.is_opaque() { encode::Format::Jpeg } else { encode::Format::Png };
            let bytes = encode::encode(&small, fmt, 82, None)?;
            t.encode_ms = at.elapsed().as_millis() as u64;
            write_out(root, out, fmt, &small, &bytes)
        }
        Cmd::Render => {
            let out = job.output.as_ref().context("render needs an output")?;
            let fmt = out.format.context("render needs an output format")?;
            if !(1..=100).contains(&out.quality) {
                bail!("quality must be 1 to 100");
            }
            let at = Instant::now();
            if job.still_only && info::animated(decode::sniff(&data)?, &data, &job.limits)? {
                bail!("Animated pictures cannot be edited");
            }
            let (want, ops) = match job.svg_width {
                Some(w) => (decode::Want::SvgWidth(w), job.ops.clone()),
                None => load_plan(&data, &job.ops, &job.limits)?,
            };
            let pic = decode::decode(&data, &job.limits, want)?;
            t.decode_ms = at.elapsed().as_millis() as u64;
            let at = Instant::now();
            let mut px = pic.pixels;
            for op in &ops {
                px = ops::apply(root, px, op, &job.limits)?;
            }
            // Redaction means the details go too: a camera's embedded
            // preview or a place could give away what was covered.
            let redacted = job.ops.iter().any(|o| matches!(o, Op::Redact { .. }));
            let keep = if redacted { Keep::None } else { out.metadata };
            let mut carried = meta::carry(&pic.meta, keep);
            // Formats written without a profile always get sRGB colours.
            if out.srgb || !fmt.carries_profile() {
                match colour::to_srgb(&mut px, pic.meta.icc.as_deref()) {
                    Ok(colour::Outcome::AlreadySrgb) => {}
                    Ok(_) => carried.icc = None,
                    // A profile that cannot be read is left as it came:
                    // the picture is still written, as it would have been.
                    Err(_) if fmt.carries_profile() => {}
                    Err(_) => carried.icc = None,
                }
            } else if carried.icc.as_deref().is_some_and(colour::not_rgb) {
                carried.icc = None;
            }
            t.ops_ms = at.elapsed().as_millis() as u64;
            let at = Instant::now();
            let (px, bytes, quality) = match out.max_bytes {
                Some(max) => {
                    let s = encode::to_size(px, fmt, out.quality, max, &carried)?;
                    (s.pixels, s.bytes, Some(s.quality))
                }
                None => {
                    let b = encode::encode(&px, fmt, out.quality, Some(&carried))?;
                    (px, b, None)
                }
            };
            t.encode_ms = at.elapsed().as_millis() as u64;
            let mut rep = write_out(root, out, fmt, &px, &bytes)?;
            if let Some(w) = rep.output.as_mut() {
                w.quality = quality;
                // An icon's size is its largest square, not the picture's.
                if fmt == encode::Format::Ico {
                    let s = encode::icon_side(px.w, px.h);
                    (w.width, w.height) = (s, s);
                }
            }
            Ok(rep)
        }
        Cmd::Lottie => {
            let out = job.output.as_ref().context("lottie needs an output")?;
            let spec = job.lottie.as_ref().context("lottie needs its bounds")?;
            let at = Instant::now();
            let made = lottie::convert(&data, spec)?;
            t.encode_ms = at.elapsed().as_millis() as u64;
            let path = in_root(root, &out.name)?;
            std::fs::write(&path, &made.bytes).context("writing the result")?;
            Ok(Report {
                ok: true,
                output: Some(Written {
                    name: out.name.clone(),
                    mime: encode::Format::Webp.mime().into(),
                    width: made.w,
                    height: made.h,
                    bytes: made.bytes.len() as u64,
                    quality: Some(made.quality),
                    frames: Some(made.frames),
                }),
                ..Default::default()
            })
        }
        Cmd::Metadata => {
            let out = job.output.as_ref().context("metadata needs an output")?;
            let strip = job.strip.context("metadata needs strip")?;
            let at = Instant::now();
            let (bytes, mime) = meta::strip_in_place(&data, strip)?;
            t.encode_ms = at.elapsed().as_millis() as u64;
            let i = info::read(&bytes, &job.limits)?;
            let path = in_root(root, &out.name)?;
            std::fs::write(&path, &bytes).context("writing the result")?;
            Ok(Report {
                ok: true,
                output: Some(Written { name: out.name.clone(), mime, width: i.width, height: i.height, bytes: bytes.len() as u64, quality: None, frames: None }),
                ..Default::default()
            })
        }
    }
}

fn write_out(root: &Path, out: &Output, fmt: encode::Format, px: &crate::pixels::Rgba, bytes: &[u8]) -> Result<Report> {
    let path = in_root(root, &out.name)?;
    std::fs::write(&path, bytes).context("writing the result")?;
    Ok(Report {
        ok: true,
        output: Some(Written {
            name: out.name.clone(),
            mime: fmt.mime().into(),
            width: px.w,
            height: px.h,
            bytes: bytes.len() as u64,
            quality: None,
            frames: None,
        }),
        ..Default::default()
    })
}

/// load_plan decides how large a picture must be decoded. When the first
/// resize shrinks it to under half its size and nothing before it but
/// turns and flips (which keep the scale), a JPEG is decoded already
/// shrunk by libjpeg-turbo and a HEIC from its own preview when that is
/// large enough: a 50-megapixel photo made 1920 wide then decodes a
/// quarter of its pixels. The resize is worked out first on the picture's
/// real size (percentages, the longest side and "never larger" all mean
/// the original), and replaced by its exact result, so the output is the
/// same size either way.
fn load_plan(data: &[u8], job_ops: &[Op], lim: &Limits) -> Result<(decode::Want, Vec<Op>)> {
    let full = || (decode::Want::Full, job_ops.to_vec());
    let Some(at) = job_ops.iter().position(|o| !matches!(o, Op::Rotate { .. } | Op::Flip { .. })) else { return Ok(full()) };
    let Op::Resize(spec) = &job_ops[at] else { return Ok(full()) };
    if !matches!(decode::sniff(data)?, decode::Kind::Jpeg | decode::Kind::Heif | decode::Kind::Avif) {
        return Ok(full());
    }
    let i = info::read(data, lim)?;
    let turned = job_ops[..at].iter().filter(|o| matches!(o, Op::Rotate { turns } if turns % 2 == 1)).count() % 2 == 1;
    let (w, h) = if turned { (i.height, i.width) } else { (i.width, i.height) };
    let plan = resize::plan(w, h, spec)?;
    if plan.canvas.is_some() {
        // A fit-and-pad keeps its own canvas: worked out again after the
        // decode, at whatever size it comes.
        return Ok(full());
    }
    let Some((bw, bh)) = resize::load_box(w, h, &plan) else { return Ok(full()) };
    let (bw, bh) = if turned { (bh, bw) } else { (bw, bh) };
    let mut ops = job_ops.to_vec();
    let mut exact = vec![];
    if let Some((x, y, cw, ch)) = plan.crop {
        exact.push(Op::Crop { x, y, w: cw, h: ch });
    }
    exact.push(Op::Resize(resize::Spec { width: Some(plan.w), height: Some(plan.h), fit: resize::Fit::Exact, sharpen: spec.sharpen, ..Default::default() }));
    ops.splice(at..=at, exact);
    Ok((decode::Want::Fit(bw, bh), ops))
}

/// The process's peak resident memory in MB (getrusage).
fn peak_rss_mb() -> u64 {
    let mut ru: libc::rusage = unsafe { std::mem::zeroed() };
    // SAFETY: getrusage writes into the zeroed struct we own.
    if unsafe { libc::getrusage(libc::RUSAGE_SELF, &mut ru) } == 0 { ru.ru_maxrss as u64 / 1024 } else { 0 }
}
