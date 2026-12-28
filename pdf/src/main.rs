//! hearth-pdf: Hearth's PDF engine, one short-lived process per job.
//!
//! Hearth (internal/pdfengine) copies the files a job needs into a fresh
//! folder, runs `hearth-pdf run --root <folder>` with the job's steps as
//! JSON on stdin, and reads one JSON report from stdout. Every step is a
//! PdfCraft automation tool (`pdfcraft-cli tools` lists them: open, render,
//! text, pages, comments, forms, redaction, OCR, compare, export, optimise,
//! signatures) or one of the tools below that PdfCraft's table lacks:
//!
//! - `hearth_sign`: a PAdES signature, with an RFC 3161 timestamp from a
//!   time-stamping authority (B-T);
//! - `hearth_ltv`: the certificates and revocation evidence that keep the
//!   signatures verifiable embedded in the document security store (B-LT),
//!   and optionally a document timestamp over all of it (B-LTA);
//! - `hearth_dss`: what a file's document security store holds, for the
//!   verify screen's "long-term validation" line;
//! - `hearth_attachments` and `hearth_blank_pages`: a file's attachments
//!   handed out, and how much of each page is ink (extra.rs).
//!
//! The process is the unit of isolation: Hearth limits its time and memory
//! and never gives it more than the job folder (`--root` confines every
//! path a step reads or writes).
//!
//! Text beyond Western European in what the engine draws itself (a visible
//! signature's name, reason and location, form values, Add text,
//! watermarks, headers and footers, a redaction's overlay text, a new PDF
//! from text) uses the fonts in the folder
//! `HEARTH_PDF_FONTS` names (Hearth's PDF_FONTS_DIR, the same files Typst
//! uses), shaped and embedded as subsets: see [`FACES`].
//!
//! Edited text keeps the document's own font when the PDF embeds only a
//! subset of it: `HEARTH_PDF_SERVER_FONTS` names a folder of complete faces
//! this server may use (Hearth's PDF_SERVER_FONTS_DIR: the Office core
//! fonts, Georgia, Times New Roman, Arial and the rest), and a letter the
//! subset lacks is written in the complete face of exactly that font
//! (PdfCraft's `server_faces`, patch 0021), never in another family.

mod extra;
mod net;
mod sign;

use std::io::{Read, Write};
use std::process::ExitCode;

use serde_json::{Value, json};

/// mimalloc instead of musl's allocator (see Cargo.toml).
#[global_allocator]
static ALLOC: mimalloc::MiMalloc = mimalloc::MiMalloc;

/// The font files, in the order a character is looked for in them: Inter
/// for Latin (with Yoruba's dots and tones, Vietnamese), Greek and Cyrillic;
/// IBM Plex Sans Arabic, which draws each Arabic letter as one glyph, so
/// readers that copy glyph by glyph get each letter once (Noto Sans Arabic
/// draws the dots apart), with Noto Sans Arabic after it for the letters it
/// lacks; then Noto Sans for Hebrew, Devanagari and Chinese, Japanese and
/// Korean, then Noto Emoji (monochrome). A file is read only when a
/// character needs it; one that is missing is named in the refusal.
const FACES: [&str; 8] = [
    "Inter-Regular.ttf",
    "IBMPlexSansArabic-Regular.ttf",
    "NotoSansArabic-Regular.ttf",
    "NotoSansHebrew-Regular.ttf",
    "NotoSansDevanagari-Regular.ttf",
    "NotoSansCJKsc-Regular.otf",
    "NotoEmoji.ttf",
    "NotoSansSymbols2-Regular.ttf",
];

/// Make the fonts in `HEARTH_PDF_FONTS` the ones drawn appearances use.
/// Unset: only PdfCraft's bundled Inter (Latin, Greek, Cyrillic), and other
/// scripts are refused saying so. Then the folder of complete faces in
/// `HEARTH_PDF_SERVER_FONTS`, if set, for edits of subset fonts.
fn install_faces() {
    if let Some(dir) = std::env::var_os("HEARTH_PDF_FONTS").filter(|d| !d.is_empty()) {
        let dir = std::path::PathBuf::from(dir);
        pdfcraft_fonts::unicode_text::install(pdfcraft_fonts::unicode_text::FaceSet::from_paths(FACES.iter().map(|f| dir.join(f))));
    }
    // Read only when an edit asks for a family (server_faces indexes on
    // first use), so jobs that edit no text pay nothing for it.
    if let Some(dir) = std::env::var_os("HEARTH_PDF_SERVER_FONTS").filter(|d| !d.is_empty()) {
        pdfcraft_fonts::server_faces::install(dir);
    }
}

/// The largest script accepted on stdin: steps are small JSON objects.
const MAX_SCRIPT: u64 = 4 << 20;

fn main() -> ExitCode {
    // As pdfcraft-cli does: an OPENSSL_ia32cap naming a CPU feature this
    // processor lacks would stop aws-lc, so run again without it; then let
    // aws-lc detect the CPU before anything signs.
    if let Some(code) = pdfcraft_platform::crypto_env::run_without_cpu_override() {
        std::process::exit(code);
    }
    pdfcraft_engine::sign::init_crypto();
    install_faces();

    let args: Vec<String> = std::env::args().skip(1).collect();
    match args.first().map(String::as_str) {
        Some("run") => run(&args[1..]),
        Some("tools") => {
            let names: Vec<&str> = pdfcraft_automation::tools().iter().map(|t| t.name).chain(["hearth_sign", "hearth_ltv", "hearth_dss", "hearth_attachments", "hearth_blank_pages"]).collect();
            println!("{}", json!(names));
            ExitCode::SUCCESS
        }
        _ => {
            eprintln!("usage: hearth-pdf run --root DIR < steps.json\n       hearth-pdf tools");
            ExitCode::from(2)
        }
    }
}

/// `run --root DIR`: the steps from stdin, one after another; the first
/// failure stops the rest (they are reported as skipped). Prints
/// `{"ok": bool, "steps": [{step, tool, status, result | error}]}`.
fn run(args: &[String]) -> ExitCode {
    let root = match args {
        [flag, dir] if flag == "--root" => dir.clone(),
        _ => {
            eprintln!("hearth-pdf run: --root DIR is required");
            return ExitCode::from(2);
        }
    };
    let mut text = String::new();
    if let Err(e) = std::io::stdin().take(MAX_SCRIPT).read_to_string(&mut text) {
        eprintln!("hearth-pdf run: reading the steps: {e}");
        return ExitCode::from(2);
    }
    let steps: Vec<Value> = match serde_json::from_str(&text) {
        Ok(s) => s,
        Err(e) => {
            eprintln!("hearth-pdf run: the steps are not a JSON array: {e}");
            return ExitCode::from(2);
        }
    };
    let mut auto = match pdfcraft_automation::Automation::new().with_root(&root) {
        Ok(a) => a,
        Err(e) => {
            eprintln!("hearth-pdf run: --root {root}: {e}");
            return ExitCode::from(2);
        }
    };
    let root = std::path::PathBuf::from(root);

    let mut report = Vec::with_capacity(steps.len());
    let mut ok = true;
    for (i, step) in steps.iter().enumerate() {
        let n = i + 1;
        let tool = step["tool"].as_str().unwrap_or("");
        if !ok {
            report.push(json!({ "step": n, "tool": tool, "status": "skipped" }));
            continue;
        }
        let outcome = match tool {
            "" => Err("missing \"tool\"".to_string()),
            "hearth_sign" => sign::sign(&root, &step["args"]).map(|v| vec![v]),
            "hearth_ltv" => sign::ltv(&root, &step["args"]).map(|v| vec![v]),
            "hearth_dss" => sign::dss(&root, &step["args"]).map(|v| vec![v]),
            "hearth_attachments" => extra::attachments(&root, &step["args"]).map(|v| vec![v]),
            "hearth_blank_pages" => extra::blank_pages(&mut auto, &step["args"]).map(|v| vec![v]),
            t => auto.call(t, &step["args"]).map_err(|e| e.to_string()).and_then(|content| values(&auto, content, step["out"].as_str())),
        };
        match outcome {
            Ok(result) => report.push(json!({ "step": n, "tool": tool, "status": "ok", "result": result })),
            Err(message) => {
                ok = false;
                report.push(json!({ "step": n, "tool": tool, "status": "error", "error": message }));
            }
        }
    }
    let out = json!({ "ok": ok, "steps": report });
    let mut stdout = std::io::stdout().lock();
    if writeln!(stdout, "{out}").is_err() {
        return ExitCode::FAILURE;
    }
    if ok { ExitCode::SUCCESS } else { ExitCode::from(1) }
}

/// A tool's answer as JSON. A rendered page arrives as PNG bytes: written
/// to the step's `out` path (inside the root) when it has one, otherwise
/// only its size is reported.
fn values(auto: &pdfcraft_automation::Automation, content: Vec<pdfcraft_automation::Content>, out: Option<&str>) -> Result<Vec<Value>, String> {
    content
        .into_iter()
        .map(|c| match c {
            pdfcraft_automation::Content::Json(v) => Ok(v),
            pdfcraft_automation::Content::Png { data, width, height } => match out {
                Some(path) => {
                    let written = auto.write_output(path, &data).map_err(|e| e.to_string())?;
                    Ok(json!({ "image": written.to_string_lossy(), "width": width, "height": height }))
                }
                None => Ok(json!({ "png_bytes": data.len(), "width": width, "height": height })),
            },
        })
        .collect()
}
