//! hearth-image: Hearth's picture engine.
//!
//! Every picture Hearth reads, changes or makes a thumbnail of passes
//! through this program: decoding files from other people is an attack
//! surface (codec bugs, decompression bombs), so it never happens inside
//! the Go server. internal/imageops runs one short-lived process per job,
//! in a folder of its own, with a memory and time limit set from outside;
//! the program itself then shuts the door before it reads anything: it may
//! touch only that folder, may not open a network socket and may not start
//! another program (sandbox.rs).
//!
//! The protocol: `hearth-image run --root <folder>` reads one job as JSON
//! on stdin (job.rs says what a job may ask for), works on files inside
//! the folder and writes one report as JSON on stdout. `hearth-image
//! version` prints what was built in. Nothing is ever read from or written
//! to anywhere else.
//!
//! Why Rust and one native program, not Go or WebAssembly: measured in
//! docs/decisions.md ("Pictures in Files"): libjpeg-turbo's scaled
//! decoding and SIMD resizing make a 50-megapixel preview several times
//! faster than Go's decoders, HEIC and AVIF need libheif's C and C++
//! decoders, and a native process can use several cores, which a
//! WebAssembly module in wazero cannot.

use std::io::Read;
use std::path::PathBuf;
use std::time::Instant;

use mimalloc::MiMalloc;

mod adjust;
mod colour;
mod decode;
mod encode;
mod frame;
mod info;
mod job;
mod lottie;
mod meta;
mod ops;
mod pixels;
mod resize;
mod sandbox;
mod svg;

// musl's allocator serialises threads on one lock; mimalloc keeps the
// resizer and the colour work on several cores from waiting on it.
#[global_allocator]
static GLOBAL: MiMalloc = MiMalloc;

/// The largest job description accepted on stdin: jobs are small (a list
/// of operations; an annotation layer travels as a file in the folder).
const MAX_JOB: u64 = 4 << 20;

fn main() {
    let args: Vec<String> = std::env::args().collect();
    match args.get(1).map(String::as_str) {
        Some("run") if args.len() == 4 && args[2] == "--root" => {
            let code = run(PathBuf::from(&args[3]));
            std::process::exit(code);
        }
        Some("version") => {
            println!(
                "{}",
                serde_json::json!({
                    "engine": env!("CARGO_PKG_VERSION"),
                    "libheif": libheif_version(),
                    "thorvg": lottie::renderer_version(),
                    "formats": decode::FORMATS,
                })
            );
        }
        _ => {
            eprintln!("usage: hearth-image run --root <folder> < job.json\n       hearth-image version");
            std::process::exit(2);
        }
    }
}

/// libheif's version, as built in.
fn libheif_version() -> String {
    let v = libheif_rs::LibHeif::new().version();
    format!("{}.{}.{}", v[0], v[1], v[2])
}

/// run confines the process to root, then reads and does one job. The
/// report always goes to stdout (an error is a report too), so the caller
/// tells a refused picture (exit 0, ok false) from a crash (no report).
fn run(root: PathBuf) -> i32 {
    let started = Instant::now();
    let sandbox = match sandbox::enter(&root) {
        Ok(s) => s,
        Err(e) => {
            // Refuse to work unconfined: the caller sees why.
            print_report(&job::Report::failed(format!("sandbox: {e:#}")));
            return 1;
        }
    };
    let mut text = String::new();
    if let Err(e) = std::io::stdin().take(MAX_JOB).read_to_string(&mut text) {
        print_report(&job::Report::failed(format!("reading the job: {e}")));
        return 1;
    }
    let report = match serde_json::from_str::<job::Job>(&text) {
        Ok(j) => job::execute(&root, j, sandbox, started),
        Err(e) => job::Report::failed(format!("the job is not valid: {e}")),
    };
    print_report(&report);
    0
}

fn print_report(r: &job::Report) {
    println!("{}", serde_json::to_string(r).unwrap_or_else(|_| "{\"ok\":false}".into()));
}
