//! hearth-ocr: reads the words of page pictures for Hearth (the content
//! index's background recognition, the PDF workspace's "Recognise text").
//!
//! One process per job, started by internal/ocrengine through hearth-jail's
//! limits-only mode (memory, file size, time, the idle priority for the
//! background), in a folder of its own holding the pictures to read:
//!
//! ```text
//! hearth-ocr read --models DIR --model small|tiny [--threads N] [--max-side PX] PICTURE...
//! hearth-ocr dict INFERENCE.YML      (the image's build: a model's character list)
//! hearth-ocr version
//! ```
//!
//! `read` answers one JSON line per picture, in the order given (protocol
//! "hearth-ocr/1", internal/ocrengine/protocol.go reads it):
//!
//! ```text
//! {"image":"p1.png","model":"small","width":2480,"height":3508,"ms":1840,
//!  "peak_kb":1012345,"sandbox":"seccomp+landlock",
//!  "lines":[{"words":[{"text":"Dear","quad":[x0,y0,x1,y1,x2,y2,x3,y3],"conf":0.98}, ...]}, ...]}
//! {"image":"p2.png","model":"small","error":"the picture cannot be read: ..."}
//! ```
//!
//! Lines are in reading order, columns read one after the other
//! (oar-ocr's ReadingOrder::TextColumns); a word's quad is its corners,
//! top left first and clockwise, in the picture's pixels. A picture that
//! cannot be read is that line's error and the rest are still read; a
//! failure of the models themselves ends the program with a message on
//! stderr and exit status 1.
//!
//! The models' folder holds one folder per model (small, tiny), each with
//! det.onnx, rec.onnx and dict.txt (the Dockerfile's ocr stage makes it).
//! They are read into memory before the process confines itself
//! (sandbox.rs), so nothing outside the job's folder is open to it while
//! it reads a picture.

mod page;
mod sandbox;

use std::io::Write;
use std::path::{Path, PathBuf};
use std::time::Instant;

use anyhow::{Context, Result, bail};
use oar_ocr::core::config::{OrtExecutionProvider, OrtSessionConfig};
use oar_ocr::domain::tasks::TextDetectionConfig;
use oar_ocr::oarocr::{OAROCR, OAROCRBuilder, ReadingOrder};
use oar_ocr::processors::LimitType;
use serde::Serialize;

/// The protocol's name, answered by `version`.
const PROTOCOL: &str = "hearth-ocr/1";

/// The largest picture read, in pixels (64 megapixels: an A4 page at 600
/// dpi is 35). A larger one is refused before it is decoded, so a picture
/// that claims a huge size cannot take the job's memory.
const MAX_PIXELS: u64 = 64_000_000;

/// The most memory a picture's decoder may ask for.
const MAX_DECODE_BYTES: u64 = 512 << 20;

/// The detector's longest side by default. The evaluation (decisions.md,
/// "Text recognition on PP-OCR"): at 2,560 the recognition is as good as at
/// 4,000 and a page takes about 1 GB instead of 1.5; the recogniser still
/// reads each line from the full picture.
const MAX_SIDE: u32 = 2560;

/// A model the helper reads with.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Model {
    /// PP-OCRv6 small: the one Hearth reads with.
    Small,
    /// PP-OCRv6 tiny: half the memory and twice the speed, for when the
    /// server is busy (character errors 4.7 % against small's 4.1 %).
    Tiny,
}

impl Model {
    fn parse(s: &str) -> Result<Model> {
        match s {
            "small" => Ok(Model::Small),
            "tiny" => Ok(Model::Tiny),
            _ => bail!("unknown model {s:?}: small or tiny"),
        }
    }

    fn name(self) -> &'static str {
        match self {
            Model::Small => "small",
            Model::Tiny => "tiny",
        }
    }

    /// PaddleOCR's published detection settings for PP-OCRv6 (box
    /// threshold 0.45, tiny 0.4), at the picture's own resolution (its
    /// short side at least 64) up to max_side.
    fn detection(self, max_side: u32) -> TextDetectionConfig {
        TextDetectionConfig {
            score_threshold: 0.2,
            box_threshold: if self == Model::Tiny { 0.4 } else { 0.45 },
            unclip_ratio: 1.4,
            max_candidates: 3000,
            limit_side_len: Some(64),
            limit_type: Some(LimitType::Min),
            max_side_len: Some(max_side),
        }
    }
}

/// `read`'s arguments.
struct ReadArgs {
    models: PathBuf,
    model: Model,
    threads: usize,
    max_side: u32,
    pictures: Vec<String>,
}

fn main() {
    if let Err(e) = run() {
        eprintln!("hearth-ocr: {e:#}");
        std::process::exit(1);
    }
}

fn run() -> Result<()> {
    let args: Vec<String> = std::env::args().skip(1).collect();
    match args.first().map(String::as_str) {
        Some("read") => read(parse_read(&args[1..])?),
        Some("dict") => {
            let [yml] = &args[1..] else { bail!("usage: hearth-ocr dict INFERENCE.YML") };
            let chars = dict(Path::new(yml))?;
            let mut out = std::io::stdout().lock();
            for c in chars {
                writeln!(out, "{c}")?;
            }
            Ok(())
        }
        Some("version") => {
            println!("hearth-ocr {} {PROTOCOL}", env!("CARGO_PKG_VERSION"));
            Ok(())
        }
        _ => bail!("usage: hearth-ocr read --models DIR --model small|tiny [--threads N] [--max-side PX] PICTURE... | dict YML | version"),
    }
}

fn parse_read(args: &[String]) -> Result<ReadArgs> {
    let mut a = ReadArgs { models: PathBuf::new(), model: Model::Small, threads: 2, max_side: MAX_SIDE, pictures: Vec::new() };
    let mut it = args.iter();
    let mut models = false;
    while let Some(x) = it.next() {
        let mut value = || it.next().with_context(|| format!("{x} needs a value"));
        match x.as_str() {
            "--models" => {
                a.models = PathBuf::from(value()?);
                models = true;
            }
            "--model" => a.model = Model::parse(value()?)?,
            "--threads" => a.threads = value()?.parse().context("--threads")?,
            "--max-side" => a.max_side = value()?.parse().context("--max-side")?,
            p if p.starts_with("--") => bail!("unknown option {p}"),
            p => a.pictures.push(p.to_string()),
        }
    }
    if !models || a.pictures.is_empty() {
        bail!("read needs --models and at least one picture");
    }
    if !(1..=64).contains(&a.threads) || !(640..=8000).contains(&a.max_side) {
        bail!("--threads is 1 to 64 and --max-side 640 to 8000");
    }
    // Pictures are plain names in the job's folder, which is all the
    // confined process can open anyway; refusing others says so early.
    if let Some(p) = a.pictures.iter().find(|p| p.contains('/') || p.as_str() == ".." || p.is_empty()) {
        bail!("{p:?} is not a plain file name in the job's folder");
    }
    Ok(a)
}

/// One picture's answer.
#[derive(Serialize)]
struct Answer<'a> {
    image: &'a str,
    model: &'static str,
    #[serde(skip_serializing_if = "Option::is_none")]
    width: Option<u32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    height: Option<u32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    ms: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    peak_kb: Option<u64>,
    sandbox: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    lines: Option<Vec<page::Line>>,
    #[serde(skip_serializing_if = "Option::is_none")]
    error: Option<String>,
}

/// The ONNX Runtime sessions' settings: the threads, and ONNX Runtime's
/// CPU arena off (the CPU provider named, which ort registers without
/// it). The arena grows by doubling and never gives back, so the memory
/// the helper's limit counts (its data, RLIMIT_DATA) went from 1.7 GB on
/// a letter page to 2.5 GB on a square page of 4,000 pixels, past the
/// server's 2 GB, though no more than 1.4 GB was ever in use: those
/// readings stopped with "memory allocation of 25559040 bytes failed"
/// (docs/decisions.md, 2026-12-04, "Text recognition's memory").
fn session_config(threads: usize) -> OrtSessionConfig {
    OrtSessionConfig::new()
        .with_intra_threads(threads)
        .with_inter_threads(1)
        .with_log_severity_level(3)
        .with_execution_providers(vec![OrtExecutionProvider::CPU])
}

/// Large blocks from the C library's heap, kept between uses: without
/// the arena (session_config) every layer's tensors are a new allocation,
/// and above the default threshold (128 KB to 32 MB) each was a fresh
/// mapping, faulted in page by page and unmapped again, which made a
/// reading half as slow again. Blocks up to 256 MB come from the heap and
/// up to 512 MB of free heap is kept: a reading's time is what it was
/// with the arena, its memory a third less (decisions.md, as above). The
/// process reads one job and ends, so nothing is kept for long.
fn keep_heap_blocks() -> Result<()> {
    // SAFETY: mallopt only changes the allocator's thresholds; it is
    // called before any thread is started.
    let ok = unsafe { libc::mallopt(libc::M_MMAP_THRESHOLD, 256 << 20) == 1 && libc::mallopt(libc::M_TRIM_THRESHOLD, 512 << 20) == 1 };
    if !ok {
        bail!("the allocator's thresholds could not be set");
    }
    Ok(())
}

fn read(a: ReadArgs) -> Result<()> {
    keep_heap_blocks()?;
    let dir = a.models.join(a.model.name());
    let load = |name: &str| std::fs::read(dir.join(name)).with_context(|| format!("the {} model's {name}", a.model.name()));
    let (det, rec) = (load("det.onnx")?, load("rec.onnx")?);
    let dict = String::from_utf8(load("dict.txt")?).context("dict.txt is not UTF-8")?;
    let cwd = std::env::current_dir().context("the job's folder")?;
    let state = sandbox::enter(&cwd).context("confining")?;
    // The threads are started now, inside the walls: rayon's for the
    // pipeline's own work, ONNX Runtime's in the sessions.
    rayon::ThreadPoolBuilder::new().num_threads(a.threads).build_global().context("threads")?;
    let ocr = OAROCRBuilder::new(det, rec, "dict.txt")
        .character_dict_content(dict)
        .text_detection_config(a.model.detection(a.max_side))
        .ort_session(session_config(a.threads))
        .reading_order(ReadingOrder::TextColumns)
        .build()
        .context("starting the models")?;
    let mut out = std::io::stdout().lock();
    for name in &a.pictures {
        let answer = read_one(&ocr, name, a.model, state);
        serde_json::to_writer(&mut out, &answer)?;
        out.write_all(b"\n")?;
        out.flush()?;
    }
    Ok(())
}

/// Reads one picture; its failure is its own answer.
fn read_one<'a>(ocr: &OAROCR, name: &'a str, model: Model, state: sandbox::State) -> Answer<'a> {
    let start = Instant::now();
    let mut answer = Answer {
        image: name,
        model: model.name(),
        width: None,
        height: None,
        ms: None,
        peak_kb: None,
        sandbox: state.to_string(),
        lines: None,
        error: None,
    };
    match decode(Path::new(name)).and_then(|img| {
        let (w, h) = img.dimensions();
        let mut r = ocr.predict_with_rows(vec![img]).context("reading")?;
        let r = r.pop().context("no answer for the picture")?;
        Ok((w, h, r))
    }) {
        Ok((w, h, r)) => {
            let regions: Vec<page::Region> = r
                .page
                .text_regions
                .iter()
                .zip(&r.row_ids)
                .filter_map(|(t, &row)| {
                    let text = t.text.as_deref()?;
                    let corners = t.bounding_box.points.iter().map(|p| [p.x, p.y]).collect();
                    Some(page::Region { text, corners, conf: t.confidence.unwrap_or(0.0), row })
                })
                .collect();
            answer.width = Some(w);
            answer.height = Some(h);
            answer.lines = Some(page::lines(&regions));
        }
        Err(e) => answer.error = Some(format!("{e:#}")),
    }
    answer.ms = Some(start.elapsed().as_millis() as u64);
    answer.peak_kb = peak_kb();
    answer
}

/// The picture, decoded within the limits, as RGB.
fn decode(path: &Path) -> Result<image::RgbImage> {
    let mut reader = image::ImageReader::open(path)
        .context("the picture cannot be opened")?
        .with_guessed_format()
        .context("the picture cannot be read")?;
    let mut limits = image::Limits::default();
    limits.max_alloc = Some(MAX_DECODE_BYTES);
    reader.limits(limits);
    let (w, h) = reader.into_dimensions().context("the picture cannot be read")?;
    if u64::from(w) * u64::from(h) > MAX_PIXELS {
        bail!("the picture is {w} x {h}, over {MAX_PIXELS} pixels");
    }
    let mut reader = image::ImageReader::open(path)?.with_guessed_format()?;
    let mut limits = image::Limits::default();
    limits.max_alloc = Some(MAX_DECODE_BYTES);
    reader.limits(limits);
    Ok(on_ground(reader.decode().context("the picture cannot be read")?))
}

/// The picture without its transparency, laid over white, or over black
/// when what is drawn is light: clear pixels are mostly stored as black, and
/// dark words on them would be black on black.
fn on_ground(img: image::DynamicImage) -> image::RgbImage {
    if !img.color().has_alpha() {
        return img.into_rgb8();
    }
    let rgba = img.into_rgba8();
    // The brightness of what is drawn, each pixel counted as far as it shows.
    let (light, shown) = rgba.pixels().fold((0u64, 0u64), |(light, shown), p| {
        let [r, g, b, a] = p.0.map(u64::from);
        (light + (r + g + b) * a, shown + a)
    });
    let ground: u32 = if light > shown * 3 * 128 { 0 } else { 255 };
    image::RgbImage::from_fn(rgba.width(), rgba.height(), |x, y| {
        let [r, g, b, a] = rgba.get_pixel(x, y).0.map(u32::from);
        image::Rgb([r, g, b].map(|c| ((c * a + ground * (255 - a)) / 255) as u8))
    })
}

/// The process's peak memory so far (its maximum resident set, from
/// getrusage: no file to open inside the walls), for the speed budget.
fn peak_kb() -> Option<u64> {
    // SAFETY: getrusage writes only into the struct it is given.
    let mut usage: libc::rusage = unsafe { std::mem::zeroed() };
    (unsafe { libc::getrusage(libc::RUSAGE_SELF, &mut usage) } == 0).then(|| usage.ru_maxrss as u64)
}

/// A model's character list, from the PostProcess section of its
/// inference.yml (PaddleOCR's export), one entry a line.
fn dict(yml: &Path) -> Result<Vec<String>> {
    let text = std::fs::read_to_string(yml).with_context(|| format!("{}", yml.display()))?;
    let docs = yaml_rust2::YamlLoader::load_from_str(&text).context("not YAML")?;
    let list = docs
        .first()
        .and_then(|d| d["PostProcess"]["character_dict"].as_vec())
        .context("no PostProcess.character_dict")?;
    list.iter()
        .map(|v| match v {
            yaml_rust2::Yaml::String(s) => Ok(s.clone()),
            yaml_rust2::Yaml::Integer(i) => Ok(i.to_string()),
            yaml_rust2::Yaml::Real(r) => Ok(r.clone()),
            yaml_rust2::Yaml::Boolean(b) => Ok(b.to_string()),
            other => bail!("a character that is not text: {other:?}"),
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Words on a clear ground stay apart from it, dark ones and light ones,
    /// and a picture without transparency is left as it is.
    #[test]
    fn transparency_becomes_a_ground_the_words_stand_out_from() {
        let drawn = |ink: u8| {
            let mut img = image::RgbaImage::new(4, 1); // clear, stored as black
            img.put_pixel(1, 0, image::Rgba([ink, ink, ink, 255]));
            on_ground(img.into()).pixels().map(|p| p.0[0]).collect::<Vec<_>>()
        };
        assert_eq!(drawn(0), [255, 0, 255, 255]);
        assert_eq!(drawn(255), [0, 255, 0, 0]);
        let plain = image::RgbImage::from_pixel(2, 1, image::Rgb([9, 8, 7]));
        assert_eq!(on_ground(plain.clone().into()), plain);
    }
}
