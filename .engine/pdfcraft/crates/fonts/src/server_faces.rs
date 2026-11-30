//! Full faces a deployment installs for the families its documents name.
//!
//! A PDF made by Word usually embeds subsets of the fonts it used (Georgia, Times New Roman,
//! Arial). Typing a letter the subset lacks used to draw that letter in a standard-14 stand-in or
//! the bundled Inter: a second face in the middle of a word. When the deployment has the complete
//! face of that same font (one its owner is licensed to use there), the edit embeds that face
//! instead and the text stays in the document's own font.
//!
//! Rules, so this never becomes a silent swap:
//!
//! - Faces come only from what the caller hands over: one folder ([`install`], a server) or font
//!   files given as bytes ([`add`], a browser build that fetched them from its server). Nothing
//!   is looked up in the system's font directories; without either, this module matches nothing.
//! - A face matches only the exact font a PDF names ([`rank`]): its PostScript name, its family
//!   and style ("Georgia Bold", "Georgia,Bold"), or its bare family when the face is Regular.
//!   Never another family, never a "similar" one.
//! - A face [`crate::embedding::validate`] refuses (embedding permissions that forbid editable
//!   embedding, a collection, a variable face, over 16 MiB) is left out.
//! - The folder is read once per process, on first use, and only its top level: at most
//!   [`MAX_FILES`] files and [`MAX_BYTES`] in all. A matched face is loaded on demand and kept for
//!   the rest of the process (an edit job is one short-lived process; a browser keeps the few it
//!   fetched for the open document).

use std::path::{Path, PathBuf};
use std::sync::{Mutex, OnceLock};

use crate::EmbeddedFace;
use crate::embedding::face_key;

/// The most font files the folder is read for.
pub const MAX_FILES: usize = 512;
/// The most bytes read while indexing the folder.
pub const MAX_BYTES: u64 = 256 << 20;
/// The largest single face (the limit [`crate::embedding::validate`] embeds).
const MAX_FACE: u64 = 16 << 20;

/// One face the deployment offers: its names, and its program once loaded.
struct Entry {
    /// The file to read the program from; `None` for a face added as bytes (already loaded).
    path: Option<PathBuf>,
    family: String,
    style: String,
    postscript: String,
    face: OnceLock<Option<&'static EmbeddedFace>>,
}

static DIR: OnceLock<PathBuf> = OnceLock::new();
/// The folder's faces (read once, on first use) followed by those added as bytes.
static REGISTRY: Mutex<Registry> = Mutex::new(Registry { read_dir: false, entries: Vec::new() });

struct Registry {
    read_dir: bool,
    entries: Vec<&'static Entry>,
}

/// Use the faces in `dir` for the fonts PDFs name, for the rest of the process. The first call
/// wins (false after that).
pub fn install(dir: impl Into<PathBuf>) -> bool {
    DIR.set(dir.into()).is_ok()
}

/// Offer one complete face given as bytes (a browser build has no folder). Returns its family and
/// style, or why it was refused; a face already offered (same family, style and PostScript name)
/// is not added twice.
pub fn add(bytes: Vec<u8>) -> Result<(String, String), String> {
    if bytes.len() as u64 > MAX_FACE {
        return Err("the font exceeds 16 MiB".into());
    }
    crate::embedding::validate(&bytes)?;
    let (family, style, postscript) = face_names(&bytes).ok_or("the font has no family name")?;
    let mut reg = registry();
    if reg.entries.iter().any(|e| e.family == family && e.style == style && e.postscript == postscript) {
        return Ok((family, style));
    }
    let face = leak_face(&family, &style, bytes);
    let entry = Entry { path: None, family: family.clone(), style: style.clone(), postscript, face: OnceLock::from(Some(face)) };
    reg.entries.push(Box::leak(Box::new(entry)));
    Ok((family, style))
}

/// How well a face with these names answers to `base_font` (a PDF's `/BaseFont`, any subset tag
/// ignored): `Some(0)` its PostScript name, `Some(1)` its family and style, `Some(2)` its bare
/// family (Regular faces only, as a PDF naming "Georgia" means the upright face); `None` when it
/// is another font. The one rule, shared by [`matching`] and by callers that choose which faces
/// to fetch before offering them with [`add`].
pub fn rank(base_font: &str, family: &str, style: &str, postscript: &str) -> Option<usize> {
    // A Type 0 font's /BaseFont may carry its CMap's name after the face's (Typst writes
    // "LibertinusSerif-Regular-Identity-H"): that is the encoding, not the face.
    let base_font = base_font.strip_suffix("-Identity-H").or_else(|| base_font.strip_suffix("-Identity-V")).unwrap_or(base_font);
    let key = face_key(base_font);
    if key.is_empty() {
        return None;
    }
    let regular = ["regular", "normal", "roman", "book"].iter().any(|s| style.eq_ignore_ascii_case(s));
    let keys = [Some(face_key(postscript)), Some(face_key(&format!("{family} {style}"))), regular.then(|| face_key(family))];
    keys.iter().position(|k| k.as_deref().is_some_and(|k| !k.is_empty() && k == key))
}

/// The offered faces that are exactly the font `base_font` names, best first. Empty when nothing
/// was installed or added.
pub fn matching(base_font: &str) -> Vec<&'static EmbeddedFace> {
    let entries: Vec<&'static Entry> = registry().entries.clone();
    let mut ranked: Vec<(&Entry, usize)> =
        entries.into_iter().filter_map(|e| rank(base_font, &e.family, &e.style, &e.postscript).map(|r| (e, r))).collect();
    ranked.sort_by_key(|(_, r)| *r);
    ranked.into_iter().filter_map(|(e, _)| e.load()).collect()
}

/// Family and style of every face offered, for listings and checks.
pub fn listed() -> Vec<(String, String)> {
    registry().entries.iter().map(|e| (e.family.clone(), e.style.clone())).collect()
}

/// The registry, with the folder read into it on first use.
fn registry() -> std::sync::MutexGuard<'static, Registry> {
    let mut reg = REGISTRY.lock().unwrap_or_else(std::sync::PoisonError::into_inner);
    // Read once, as soon as a folder is installed (a call before that reads nothing, and the
    // folder is still read later).
    if !reg.read_dir
        && let Some(dir) = DIR.get()
    {
        reg.read_dir = true;
        let found = read_dir(dir);
        reg.entries.splice(0..0, found);
    }
    reg
}

impl Entry {
    /// The face, read and checked on first use; `None` when the file changed into something that
    /// no longer passes.
    fn load(&self) -> Option<&'static EmbeddedFace> {
        *self.face.get_or_init(|| {
            let bytes = read_bounded(self.path.as_deref()?)?;
            crate::embedding::validate(&bytes).ok()?;
            Some(leak_face(&self.family, &self.style, bytes))
        })
    }
}

/// A face kept for the rest of the process: the edit machinery takes faces as 'static, as it
/// does the build's own craft-fonts.
fn leak_face(family: &str, style: &str, bytes: Vec<u8>) -> &'static EmbeddedFace {
    Box::leak(Box::new(EmbeddedFace {
        family: Box::leak(family.to_owned().into_boxed_str()),
        style: Box::leak(style.to_owned().into_boxed_str()),
        scripts: &[],
        index: 0,
        bytes: Box::leak(bytes.into_boxed_slice()),
        role: None,
    }))
}

fn read_bounded(path: &Path) -> Option<Vec<u8>> {
    let meta = std::fs::metadata(path).ok()?;
    if !meta.is_file() || meta.len() > MAX_FACE {
        return None;
    }
    std::fs::read(path).ok()
}

/// Every usable face at the top of `dir`, in file-name order (so a run is reproducible). Only
/// the names are kept; each program is read again when an edit needs it.
fn read_dir(dir: &Path) -> Vec<&'static Entry> {
    let Ok(rd) = std::fs::read_dir(dir) else { return Vec::new() };
    let mut paths: Vec<PathBuf> = rd
        .filter_map(Result::ok)
        .map(|e| e.path())
        .filter(|p| p.extension().and_then(|x| x.to_str()).is_some_and(|x| x.eq_ignore_ascii_case("ttf") || x.eq_ignore_ascii_case("otf")))
        .collect();
    paths.sort();
    paths.truncate(MAX_FILES);
    let mut read = 0u64;
    let mut out = Vec::new();
    for path in paths {
        let Some(bytes) = read_bounded(&path) else { continue };
        read += bytes.len() as u64;
        if read > MAX_BYTES {
            break;
        }
        if crate::embedding::validate(&bytes).is_err() {
            continue;
        }
        if let Some((family, style, postscript)) = face_names(&bytes) {
            out.push(&*Box::leak(Box::new(Entry { path: Some(path), family, style, postscript, face: OnceLock::new() })));
        }
    }
    out
}

/// Family (typographic, else legacy), style (likewise) and PostScript name, in English.
fn face_names(bytes: &[u8]) -> Option<(String, String, String)> {
    use skrifa::{FontRef, MetadataProvider, string::StringId};
    let f = FontRef::new(bytes).ok()?;
    let name = |ids: &[StringId]| {
        ids.iter().find_map(|&id| {
            f.localized_strings(id)
                .find(|s| s.language().is_some_and(|l| l.starts_with("en")))
                .or_else(|| f.localized_strings(id).next())
                .map(|s| s.to_string())
                .filter(|s| !s.is_empty() && s.len() <= 128)
        })
    };
    let family = name(&[StringId::TYPOGRAPHIC_FAMILY_NAME, StringId::FAMILY_NAME])?;
    let style = name(&[StringId::TYPOGRAPHIC_SUBFAMILY_NAME, StringId::SUBFAMILY_NAME]).unwrap_or_else(|| "Regular".into());
    let postscript = name(&[StringId::POSTSCRIPT_NAME]).unwrap_or_else(|| format!("{family}-{style}").replace(' ', ""));
    Some((family, style, postscript))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_face_answers_to_its_postscript_name_its_style_and_for_regular_its_family() {
        assert_eq!(rank("ABCDEF+Georgia", "Georgia", "Regular", "Georgia"), Some(0));
        assert_eq!(rank("Georgia,Bold", "Georgia", "Bold", "Georgia-Bold"), Some(0));
        assert_eq!(rank("Georgia Bold", "Georgia", "Bold", "Georgia-Bold"), Some(0));
        assert_eq!(rank("Georgia", "Georgia", "Bold", "Georgia-Bold"), None, "a bold face must not stand in for the upright one");
        assert_eq!(rank("XYZABC+TimesNewRomanPS-BoldItalicMT", "Times New Roman", "Bold Italic", "TimesNewRomanPS-BoldItalicMT"), Some(0));
        assert_eq!(rank("TimesNewRoman,BoldItalic", "Times New Roman", "Bold Italic", "TimesNewRomanPS-BoldItalicMT"), Some(1));
        assert_eq!(rank("TimesNewRoman", "Times New Roman", "Regular", "TimesNewRomanPSMT"), Some(2));
        assert_eq!(rank("LXMAKR+LibertinusSerif-Regular-Identity-H", "Libertinus Serif", "Regular", "LibertinusSerif-Regular"), Some(0));
    }

    #[test]
    fn another_family_never_matches() {
        assert_eq!(rank("Times New Roman", "Georgia", "Regular", "Georgia"), None);
        assert_eq!(rank("GeorgiaPro", "Georgia", "Regular", "Georgia"), None);
        assert_eq!(rank("", "Georgia", "Regular", "Georgia"), None);
    }

    #[test]
    fn a_broken_font_is_refused_when_added() {
        assert!(add(b"not a font".to_vec()).is_err());
    }

    /// With PDFCRAFT_TEST_SERVER_FONTS naming a folder holding Microsoft's core fonts (Hearth's
    /// deploy/data/office/corefonts), the faces are found by the names Word's PDFs use, the
    /// matched face's program loads, and the same face added as bytes is not listed twice.
    #[test]
    fn the_folder_is_read_and_matches_by_name() {
        let Some(dir) = std::env::var_os("PDFCRAFT_TEST_SERVER_FONTS") else {
            eprintln!("skipping: set PDFCRAFT_TEST_SERVER_FONTS to a folder with Microsoft's core fonts");
            return;
        };
        install(PathBuf::from(&dir));
        let found = |name: &str| matching(name).iter().map(|f| (f.family, f.style)).collect::<Vec<_>>();
        assert_eq!(found("BCDEEE+Georgia"), vec![("Georgia", "Regular")]);
        assert_eq!(found("Georgia,Bold"), vec![("Georgia", "Bold")]);
        assert_eq!(found("TimesNewRomanPSMT"), vec![("Times New Roman", "Regular")]);
        assert_eq!(found("ArialMT"), vec![("Arial", "Regular")]);
        assert!(found("Franklin Gothic Book").is_empty());
        assert!(crate::embedding::matching_faces("Georgia-Italic").iter().any(|f| f.family == "Georgia" && f.style == "Italic"));
        let before = listed().len();
        let georgia = std::fs::read(Path::new(&dir).join("georgia.ttf")).expect("georgia.ttf in the folder");
        assert_eq!(add(georgia), Ok(("Georgia".into(), "Regular".into())));
        assert_eq!(listed().len(), before);
    }
}
