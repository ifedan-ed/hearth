//! A notebook's files held in memory, as the parser's FileSystem.
//!
//! A notebook is a folder: a table of contents (.onetoc2), section files
//! (.one) and section groups as subfolders with their own .onetoc2.
//! Hearth never puts an uploaded notebook on disk; it arrives here in one
//! of two wrappers and is unpacked into memory:
//!
//! - a .onepkg, OneNote's "Export notebook" package: a Microsoft cabinet
//!   (MSZIP or LZX compressed), unpacked by the cab crate;
//! - a set of files the Go side took out of a .zip (OneDrive's download of
//!   a notebook folder), framed on standard input (see `from_frames`).
//!
//! The parser's own .onepkg reader is not used: it unpacks without any
//! size limit. Here every file and the whole are capped before a byte is
//! decompressed, names are reduced to plain relative paths (no "..", no
//! drive or root), and, as nothing touches a disk, a hostile name can at
//! worst shadow another entry of the same notebook.

use bytes::Bytes;
use onenote_parser::FileSystem;
use onenote_parser::fs::FileSource;
use onenote_parser::fs::file_source::BytesSource;
use std::collections::{BTreeMap, BTreeSet};
use std::io::{Error, ErrorKind, Read};
use std::sync::{Arc, Mutex};
use typed_path::{TypedPath, TypedPathBuf, Utf8UnixComponent, Utf8UnixPathBuf};

use crate::fail::{Fail, Result};

/// Most files one notebook may hold, and most bytes once unpacked (all
/// files together). The Go side caps the upload; these cap what it
/// expands into.
pub const MAX_FILES: usize = 4096;
pub const MAX_UNPACKED: u64 = 512 << 20;

/// The unpacked files, by normalised path ("Group/Section.one").
pub struct Package {
    files: BTreeMap<String, Bytes>,
    dirs: BTreeSet<String>,
    /// The files the parser has opened, so sections a table of contents
    /// left out can be found and read too (extract.rs).
    opened: Mutex<BTreeSet<String>>,
}

/// What one folder of a notebook holds directly.
pub struct Folder<'a> {
    /// Tables of contents, the bare ".onetoc2" OneDrive adds last.
    pub tocs: Vec<&'a str>,
    /// Section files, by name.
    pub sections: Vec<&'a str>,
    /// Subfolders (section groups), by name; the recycle bin left out.
    pub groups: Vec<&'a str>,
}

impl Package {
    fn new() -> Self {
        Package {
            files: BTreeMap::new(),
            dirs: BTreeSet::from([String::new()]),
            opened: Mutex::new(BTreeSet::new()),
        }
    }

    /// add stores one entry, refusing what goes over the caps.
    fn add(&mut self, name: &str, data: Vec<u8>, total: &mut u64) -> Result<()> {
        // A folder's own entry (zip writes them) adds nothing.
        if name.ends_with('/') || name.ends_with('\\') {
            return Ok(());
        }
        let Some(path) = normalise(name) else { return Ok(()) };
        if self.files.len() >= MAX_FILES {
            return Err(Fail::too_large("the notebook holds too many files"));
        }
        *total += data.len() as u64;
        if *total > MAX_UNPACKED {
            return Err(Fail::too_large("the notebook is too large once unpacked"));
        }
        let mut dir = path.as_str();
        while let Some(i) = dir.rfind('/') {
            dir = &dir[..i];
            self.dirs.insert(dir.to_string());
        }
        self.files.insert(path, Bytes::from(data));
        Ok(())
    }

    /// single holds one section file on its own.
    pub fn single(name: &str, data: Vec<u8>) -> Self {
        let mut p = Package::new();
        let mut total = 0;
        // One file within the input cap is always under the caps.
        let _ = p.add(&format!("{}.one", sanitise_stem(name)), data, &mut total);
        p
    }

    /// top is the folder the notebook starts in: the one folder every
    /// file sits in when they share one (a notebook folder zipped whole),
    /// else the top itself ("").
    pub fn top(&self) -> &str {
        let mut tops = self.files.keys().map(|p| p.split_once('/').map(|(t, _)| t));
        match tops.next() {
            Some(Some(t)) if tops.all(|x| x == Some(t)) => t,
            _ => "",
        }
    }

    /// folder lists what dir holds directly.
    pub fn folder(&self, dir: &str) -> Folder<'_> {
        let prefix = if dir.is_empty() { String::new() } else { format!("{dir}/") };
        let direct = |p: &&String| p.starts_with(&prefix) && !p[prefix.len()..].contains('/') && p.len() > prefix.len();
        let mut tocs: Vec<&str> = self
            .files
            .keys()
            .filter(direct)
            .filter(|p| lower_ends(p, ".onetoc2"))
            .map(String::as_str)
            .collect();
        tocs.sort_by_key(|p| (p.ends_with("/.onetoc2") || *p == ".onetoc2", *p));
        let sections = self
            .files
            .keys()
            .filter(direct)
            .filter(|p| lower_ends(p, ".one"))
            .map(String::as_str)
            .collect();
        let groups = self
            .dirs
            .iter()
            .filter(direct)
            .filter(|p| !p.ends_with("OneNote_RecycleBin"))
            .map(String::as_str)
            .collect();
        Folder { tocs, sections, groups }
    }

    /// file is one file's bytes, by the parser's path for it.
    pub fn file(&self, path: &str) -> Option<&[u8]> {
        let k = normalise(path)?;
        self.files.get(&k).map(|b| b.as_ref())
    }

    /// was_opened says whether the parser has read a file.
    pub fn was_opened(&self, path: &str) -> bool {
        self.opened.lock().map(|o| o.contains(path)).unwrap_or(false)
    }

    /// Section files anywhere (the recycle bin's left out), in name order.
    pub fn sections(&self) -> impl Iterator<Item = (&str, &Bytes)> {
        self.files
            .iter()
            .filter(|(p, _)| lower_ends(p, ".one") && !p.contains("OneNote_RecycleBin"))
            .map(|(p, b)| (p.as_str(), b))
    }

    /// fs is the package as the parser's file system. With flat set,
    /// folders are hidden from it, so parsing a table of contents reads
    /// only that folder's sections; extract.rs walks the section groups
    /// itself, because OneDrive's tables of contents often leave them out.
    pub fn fs(&self, flat: bool) -> PackageFs<'_> {
        PackageFs { pkg: self, flat }
    }
}

fn lower_ends(p: &str, ext: &str) -> bool {
    p.to_ascii_lowercase().ends_with(ext)
}

/// from_cab unpacks a .onepkg.
pub fn from_cab(data: &[u8]) -> Result<Package> {
    let mut cab = cab::Cabinet::new(std::io::Cursor::new(data)).map_err(|e| Fail::package(format!("not a OneNote package: {e}")))?;
    let entries: Vec<(String, u32)> = cab
        .folder_entries()
        .flat_map(|f| f.file_entries())
        .map(|e| (e.name().to_string(), e.uncompressed_size()))
        .collect();
    // Check the sizes the cabinet declares before unpacking any of it.
    if entries.len() > MAX_FILES {
        return Err(Fail::too_large("the notebook holds too many files"));
    }
    let declared: u64 = entries.iter().map(|(_, n)| u64::from(*n)).sum();
    if declared > MAX_UNPACKED {
        return Err(Fail::too_large("the notebook is too large once unpacked"));
    }
    let mut pkg = Package::new();
    let mut total = 0;
    for (name, size) in entries {
        let r = cab
            .read_file(&name)
            .map_err(|e| Fail::package(format!("a file in the package could not be read: {e}")))?;
        // Read at most what the entry declared (plus one byte, to notice
        // an entry that lies about its size).
        let mut buf = Vec::with_capacity(size as usize);
        r.take(u64::from(size) + 1)
            .read_to_end(&mut buf)
            .map_err(|e| Fail::package(format!("a file in the package could not be unpacked: {e}")))?;
        if buf.len() as u64 != u64::from(size) {
            return Err(Fail::package("a file in the package is damaged".into()));
        }
        pkg.add(&name, buf, &mut total)?;
    }
    Ok(pkg)
}

/// from_frames reads files the Go side framed: for each, the name's
/// length (u32, little endian), the name (UTF-8), the data's length (u32)
/// and the data.
pub fn from_frames(mut data: &[u8]) -> Result<Package> {
    let mut pkg = Package::new();
    let mut total = 0;
    while !data.is_empty() {
        let name = take(&mut data)?;
        let name = std::str::from_utf8(name)
            .map_err(|_| Fail::package("a file name is not UTF-8".into()))?
            .to_string();
        let body = take(&mut data)?;
        pkg.add(&name, body.to_vec(), &mut total)?;
    }
    Ok(pkg)
}

/// take reads one length-prefixed frame.
fn take<'a>(data: &mut &'a [u8]) -> Result<&'a [u8]> {
    let bad = || Fail::package("the notebook's files arrived damaged".into());
    if data.len() < 4 {
        return Err(bad());
    }
    let n = u32::from_le_bytes(data[..4].try_into().unwrap()) as usize;
    if data.len() - 4 < n {
        return Err(bad());
    }
    let (head, rest) = data[4..].split_at(n);
    *data = rest;
    Ok(head)
}

/// sanitise_stem is a file name without folders or extension, for a
/// single section's name.
fn sanitise_stem(name: &str) -> String {
    let base = name.rsplit(['/', '\\']).next().unwrap_or("");
    let stem = base.strip_suffix(".one").unwrap_or(base).replace(':', " ");
    if stem.trim().is_empty() || stem == "." || stem == ".." {
        "Section".into()
    } else {
        stem
    }
}

/// normalise turns an archive's entry name into a plain relative path
/// with "/" between parts, or None for a name with nothing left (a folder
/// entry). Backslashes count as separators (cabinets are Windows'); "."
/// parts are dropped; a ".." part or a drive letter ends the entry's
/// claim to any place, so it is refused (None) rather than resolved.
fn normalise(name: &str) -> Option<String> {
    let unix = name.replace('\\', "/");
    if unix.contains(':') {
        return None;
    }
    let p = Utf8UnixPathBuf::from(unix);
    let mut parts = Vec::new();
    for c in p.components() {
        match c {
            Utf8UnixComponent::Normal(s) => parts.push(s.to_string()),
            Utf8UnixComponent::CurDir | Utf8UnixComponent::RootDir => {}
            Utf8UnixComponent::ParentDir => return None,
        }
    }
    if parts.is_empty() { None } else { Some(parts.join("/")) }
}

/// key is a parser path as a Package key ("" for the notebook's top).
/// The parser builds paths from the table of contents' entries (already
/// stripped of separators and "..") joined to the folder of the .onetoc2
/// it was given. None for a path that would leave the notebook.
fn key(path: TypedPath) -> Option<String> {
    let s = path.to_string_lossy();
    if s.trim_matches(['/', '\\', '.']).is_empty() && !s.contains("..") {
        return Some(String::new());
    }
    normalise(&s)
}

/// PackageFs serves a Package to the parser. Read only: the parser never
/// writes while parsing, and writes are refused.
#[derive(Clone, Copy)]
pub struct PackageFs<'a> {
    pkg: &'a Package,
    flat: bool,
}

fn not_found() -> Error {
    Error::new(ErrorKind::NotFound, "not in the notebook")
}

fn read_only() -> Error {
    Error::new(ErrorKind::PermissionDenied, "read only")
}

impl FileSystem for PackageFs<'_> {
    fn is_directory(&self, path: TypedPath) -> std::result::Result<bool, Error> {
        Ok(key(path).is_some_and(|k| self.pkg.dirs.contains(&k) && !(self.flat && !k.is_empty())))
    }

    fn read_dir(&self, path: TypedPath) -> std::result::Result<Vec<TypedPathBuf>, Error> {
        let dir = key(path).unwrap_or_default();
        let prefix = if dir.is_empty() { String::new() } else { format!("{dir}/") };
        let child = |p: &String| p.starts_with(&prefix) && p.len() > prefix.len() && !p[prefix.len()..].contains('/');
        Ok(self
            .pkg
            .files
            .keys()
            .chain(self.pkg.dirs.iter())
            .filter(|p| child(p))
            .map(|p| TypedPathBuf::from_unix(p.as_str()))
            .collect())
    }

    fn read_file(&self, path: TypedPath) -> std::result::Result<Vec<u8>, Error> {
        let k = key(path).ok_or_else(not_found)?;
        self.pkg.files.get(&k).map(|b| b.to_vec()).ok_or_else(not_found)
    }

    // Opening a file shares the unpacked bytes instead of copying them.
    fn open_file(&self, path: TypedPath) -> std::result::Result<Arc<dyn FileSource>, Error> {
        let k = key(path).ok_or_else(not_found)?;
        let b = self.pkg.files.get(&k).ok_or_else(not_found)?;
        if let Ok(mut o) = self.pkg.opened.lock() {
            o.insert(k);
        }
        Ok(Arc::new(BytesSource::new(b.clone())))
    }

    fn write_file(&self, _: TypedPath, _: &[u8]) -> std::result::Result<(), Error> {
        Err(read_only())
    }

    fn stream_to_file(&self, _: TypedPath, _: &mut dyn Read) -> std::result::Result<(), Error> {
        Err(read_only())
    }

    fn make_dir(&self, _: TypedPath) -> std::result::Result<(), Error> {
        Err(read_only())
    }

    fn canonicalize(&self, path: TypedPath) -> std::result::Result<TypedPathBuf, Error> {
        let k = key(path).ok_or_else(not_found)?;
        Ok(TypedPathBuf::from_unix(k.as_str()))
    }

    fn exists(&self, path: TypedPath) -> std::result::Result<bool, Error> {
        Ok(key(path).is_some_and(|k| self.pkg.files.contains_key(&k) || (self.pkg.dirs.contains(&k) && !(self.flat && !k.is_empty()))))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn names_are_plain_relative_paths() {
        assert_eq!(normalise("Notebook\\Section.one").as_deref(), Some("Notebook/Section.one"));
        assert_eq!(normalise("./a//b.one").as_deref(), Some("a/b.one"));
        assert_eq!(normalise("/abs/b.one").as_deref(), Some("abs/b.one"));
        assert_eq!(normalise("../escape.one"), None);
        assert_eq!(normalise("a/../../b.one"), None);
        assert_eq!(normalise("C:\\Windows\\x.one"), None);
        assert_eq!(normalise("dir/"), Some("dir".into()));
        assert_eq!(normalise(""), None);
    }

    #[test]
    fn frames_are_checked() {
        let mut f = Vec::new();
        for (n, d) in [("nb/a.one", &b"xy"[..]), ("nb/x.onetoc2", b"z")] {
            f.extend((n.len() as u32).to_le_bytes());
            f.extend(n.as_bytes());
            f.extend((d.len() as u32).to_le_bytes());
            f.extend(d);
        }
        let p = from_frames(&f).unwrap();
        assert_eq!(p.top(), "nb");
        let nb = p.folder("nb");
        assert_eq!(nb.tocs, vec!["nb/x.onetoc2"]);
        assert_eq!(nb.sections, vec!["nb/a.one"]);
        assert!(nb.groups.is_empty());
        assert!(from_frames(&f[..f.len() - 1]).is_err());
        assert!(from_frames(&[9, 0, 0, 0, b'a']).is_err());
    }

    #[test]
    fn caps_hold() {
        let mut p = Package::new();
        let mut total = MAX_UNPACKED;
        assert!(p.add("a.one", vec![0], &mut total).is_err());
    }
}
