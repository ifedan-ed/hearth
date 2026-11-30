//! hearth-onenote reads OneNote's own files for Hearth's Notes importer.
//!
//! It runs inside Hearth's Go server as WebAssembly (wasm32-wasip1, in
//! wazero; internal/notes/importer/onenotewasm), with no file system and
//! no network, so everything goes through the three standard streams:
//!
//!   hearth-onenote one SIZE NAME   standard input is a .one section file
//!                                  (NAME is its file name, for the section)
//!   hearth-onenote onepkg SIZE     standard input is a .onepkg package
//!   hearth-onenote folder SIZE     standard input is a notebook folder's
//!                                  files, framed (package::from_frames)
//!
//! SIZE is the input's exact length, so it is read into one allocation of
//! that size (reading to the end would grow a buffer by doubling, and a
//! file near the cap would then need twice its size in memory).
//!
//! On success it writes the JSON of model::Notebook, length first (u32,
//! little endian), then each blob the JSON numbers (pictures and attached
//! files), each length first, and exits 0. On a file it cannot read it
//! writes one line to standard error, "<code> <message>" (fail.rs), and
//! exits 2. A panic writes its message to standard error and traps; the
//! Go side treats that as a damaged file. Memory, time and output size
//! are capped by the Go side, which owns the sandbox.

mod extract;
mod fail;
mod model;
mod package;

use std::io::{Read, Write};

use fail::{Fail, Result};

/// Most bytes read from standard input (the Go side's onenote.MaxInput).
const MAX_INPUT: u64 = 256 << 20;

fn main() {
    std::panic::set_hook(Box::new(|info| {
        eprintln!("damaged {info}");
    }));
    let args: Vec<String> = std::env::args().collect();
    match run(&args) {
        Ok(()) => {}
        Err(f) => {
            eprintln!("{f}");
            std::process::exit(2);
        }
    }
}

fn run(args: &[String]) -> Result<()> {
    let size: u64 = args.get(2).and_then(|s| s.parse().ok()).ok_or_else(|| Fail {
        code: "usage",
        message: "usage: hearth-onenote one SIZE NAME | onepkg SIZE | folder SIZE".into(),
    })?;
    if size > MAX_INPUT {
        return Err(Fail::too_large("the file is too large"));
    }
    let mut input = Vec::with_capacity(size as usize);
    std::io::stdin().take(size + 1).read_to_end(&mut input).map_err(|e| Fail {
        code: "damaged",
        message: format!("the file could not be read: {e}"),
    })?;
    if input.len() as u64 != size {
        return Err(Fail {
            code: "damaged",
            message: "the file arrived cut short or too long".into(),
        });
    }
    let mut r = extract::Reader::default();
    match args.get(1).map(String::as_str) {
        Some("one") => r.single(args.get(3).map(String::as_str).unwrap_or("Section"), input)?,
        Some("onepkg") => {
            let pkg = package::from_cab(&input)?;
            drop(input);
            r.package(&pkg)?;
            return write(r);
        }
        Some("folder") => {
            let pkg = package::from_frames(&input)?;
            drop(input);
            r.package(&pkg)?;
            return write(r);
        }
        _ => {
            return Err(Fail {
                code: "usage",
                message: "unknown mode".into(),
            });
        }
    }
    write(r)
}

/// write sends the result: the JSON, then the blobs.
fn write(mut r: extract::Reader) -> Result<()> {
    r.out.blobs = r.blobs.len();
    let json = serde_json::to_vec(&r.out).map_err(|e| Fail {
        code: "damaged",
        message: e.to_string(),
    })?;
    let out = std::io::stdout();
    let mut w = std::io::BufWriter::with_capacity(1 << 16, out.lock());
    let io = |e: std::io::Error| Fail {
        code: "output",
        message: e.to_string(),
    };
    frame(&mut w, &json).map_err(io)?;
    for b in &r.blobs {
        // A blob whose data cannot be read goes as empty; the Go side
        // leaves that picture or file out and says so.
        let data = b.bytes().unwrap_or_default();
        frame(&mut w, &data).map_err(io)?;
    }
    w.flush().map_err(io)
}

fn frame(w: &mut impl Write, data: &[u8]) -> std::io::Result<()> {
    w.write_all(&(data.len() as u32).to_le_bytes())?;
    w.write_all(data)
}
