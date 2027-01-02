//! Turns the parser's notebook into model::Notebook: sections in order
//! (section groups flattened into the section's path), pages in order
//! with their level and dates, and each page's content as blocks in
//! reading order.
//!
//! OneNote pages are a canvas of floating containers (outlines, pictures,
//! files, drawings), each at an offset. A Hearth page flows, so the
//! containers are read top to bottom, then left to right; inside an
//! outline the paragraphs keep their indent depth and list markers, so
//! the Go side can rebuild nested lists, to-do lists and tables instead
//! of absolutely placed boxes.

use onenote_parser::Parser;
use onenote_parser::contents::{Content, EmbeddedFile, EmbeddedObject, Image, Ink as OneInk, OutlineElement, OutlineItem, RichText, Table};
use onenote_parser::page::{Page as OnePage, PageContent};
use onenote_parser::property::common::ColorRef;
use onenote_parser::section::{Section as OneSection, SectionEntry};
use std::io::Read;
use typed_path::TypedPath;

use crate::fail::{Fail, Result};
use crate::model::{Block, Ink, Notebook, Page, Para, Run, Section, Stroke, Tag};
use crate::package::Package;

/// A picture or file to send after the JSON, in blob order.
pub enum Blob {
    Image(Image),
    File(EmbeddedFile),
}

impl Blob {
    /// The bytes, or None when the file holds none after all.
    pub fn bytes(&self) -> Option<Vec<u8>> {
        let mut r = match self {
            Blob::Image(i) => i.read()?,
            Blob::File(f) => f.read(),
        };
        let mut out = Vec::new();
        r.read_to_end(&mut out).ok()?;
        Some(out)
    }
}

/// What a password-protected section is told as.
const ENCRYPTED: &str = "password-protected (remove the password in OneNote, then export again)";

/// Most pages one import reads (Notes' own cap is the same).
const MAX_PAGES: usize = 20_000;

/// Ink units are 1/100 mm (1/2540 inch); CSS pixels are 1/96 inch.
const INK_UNITS_PER_PX: f32 = 2540.0 / 96.0;
/// Outline offsets are in half inches: 48 CSS pixels.
const PX_PER_HALF_INCH: f32 = 48.0;

/// Reader collects the notebook and the blobs it refers to.
#[derive(Default)]
pub struct Reader {
    pub out: Notebook,
    pub blobs: Vec<Blob>,
    pages: usize,
}

impl Reader {
    /// package reads an unpacked notebook folder by folder, from its top.
    pub fn package(&mut self, pkg: &Package) -> Result<()> {
        self.folder(pkg, pkg.top(), &[])?;
        if self.out.sections.is_empty() {
            if pkg.sections().next().is_none() {
                return Err(Fail::empty("there is no OneNote section in it"));
            }
            let why = self.out.skipped.first().cloned().unwrap_or_else(|| "it holds no sections".into());
            let code = if self.out.skipped.iter().any(|s| s.contains(ENCRYPTED)) {
                "encrypted"
            } else {
                "empty"
            };
            return Err(Fail { code, message: why });
        }
        Ok(())
    }

    /// folder reads one folder of a notebook: first the sections its
    /// table of contents lists, in OneNote's order; then sections it left
    /// out, by name (OneDrive's downloads often list too few, and some
    /// hold a ".onetoc2" that lists nothing); then its subfolders as
    /// section groups, by name, which is also where OneNote shows them.
    fn folder(&mut self, pkg: &Package, dir: &str, groups: &[String]) -> Result<()> {
        let f = pkg.folder(dir);
        let parser = Parser::new_with_fs(pkg.fs(true));
        for toc in &f.tocs {
            let nb = match parser.parse_notebook(TypedPath::unix(toc)) {
                Ok(nb) => nb,
                Err(e) => {
                    self.out.warnings.push(format!("{toc}: {e}"));
                    continue;
                }
            };
            // First what could not be read: it is in no entry, and may be
            // all the folder holds.
            for w in nb.report().warnings() {
                self.notebook_warning(pkg, w.message());
            }
            if nb.entries().is_empty() {
                continue;
            }
            for e in nb.entries() {
                if let SectionEntry::Section(s) = e {
                    self.section(s, groups)?;
                }
            }
            break;
        }
        for path in &f.sections {
            if pkg.was_opened(path) {
                continue;
            }
            match parser.parse_section(TypedPath::unix(path)) {
                Ok(s) => self.section(&s, groups)?,
                // One bad section of several is skipped, as the parser
                // itself does inside a notebook.
                Err(e) => self.section_failed(path, pkg.file(path).unwrap_or_default(), e),
            }
        }
        for g in &f.groups {
            let mut path = groups.to_vec();
            path.push(g.rsplit('/').next().unwrap_or(g).to_string());
            self.folder(pkg, g, &path)?;
        }
        Ok(())
    }

    /// notebook_warning sorts the parser's notebook warnings: a section
    /// it could not read is something the person must hear of; the rest
    /// are details for the server's log.
    fn notebook_warning(&mut self, pkg: &Package, msg: &str) {
        const FAILED: &str = "failed to import section ";
        if let Some(rest) = msg.strip_prefix(FAILED) {
            let path = rest.split(": ").next().unwrap_or(rest);
            let name = path.rsplit(['/', '\\']).next().unwrap_or(path).trim_end_matches(".one");
            if pkg.file(path).is_some_and(crate::fail::is_encrypted) {
                self.out.skipped.push(format!("{name}: {ENCRYPTED}"));
            } else {
                self.out.skipped.push(format!("{name}: could not be read"));
                self.out.warnings.push(msg.to_string());
            }
        } else {
            self.out.warnings.push(msg.to_string());
        }
    }

    fn section_failed(&mut self, path: &str, data: &[u8], e: onenote_parser::errors::Error) {
        let name = path.rsplit('/').next().unwrap_or(path).trim_end_matches(".one");
        if crate::fail::is_encrypted(data) {
            self.out.skipped.push(format!("{name}: {ENCRYPTED}"));
        } else {
            self.out.skipped.push(format!("{name}: could not be read"));
            self.out.warnings.push(format!("{path}: {e}"));
        }
    }

    /// single reads one .one file.
    pub fn single(&mut self, name: &str, data: Vec<u8>) -> Result<()> {
        let pkg = Package::single(name, data);
        let (path, data) = pkg
            .sections()
            .next()
            .ok_or_else(|| Fail::empty("there is no OneNote section in it"))?;
        let parser = Parser::new_with_fs(pkg.fs(true));
        match parser.parse_section(TypedPath::unix(path)) {
            Ok(s) => self.section(&s, &[]),
            Err(_) if crate::fail::is_encrypted(data) => Err(Fail {
                code: "encrypted",
                message: ENCRYPTED.into(),
            }),
            Err(e) => Err(Fail::from_parser(e)),
        }
    }

    fn section(&mut self, s: &OneSection, groups: &[String]) -> Result<()> {
        for w in s.report().warnings() {
            self.out.warnings.push(format!("{}: {}", s.display_name(), w.message()));
        }
        let mut path = groups.to_vec();
        path.push(s.display_name().to_string());
        let color = s
            .color()
            .filter(|c| c.alpha() != 0)
            .map(|c| format!("#{:02x}{:02x}{:02x}", c.r(), c.g(), c.b()));
        let mut pages = Vec::new();
        for series in s.page_series() {
            for p in series.pages() {
                self.pages += 1;
                if self.pages > MAX_PAGES {
                    return Err(Fail::too_large("the notebook has too many pages"));
                }
                pages.push(self.page(p));
            }
        }
        self.out.sections.push(Section { path, color, pages });
        Ok(())
    }

    fn page(&mut self, p: &OnePage) -> Page {
        let title = p
            .title_text()
            .map(|t| t.split_whitespace().collect::<Vec<_>>().join(" "))
            .unwrap_or_default();
        let mut pg = PageReader {
            r: self,
            title: &title,
            blocks: Vec::new(),
        };
        // Reading order: top to bottom, then left to right.
        let mut items: Vec<(f32, f32, usize, &PageContent)> = p
            .contents()
            .iter()
            .enumerate()
            .map(|(i, c)| {
                let (v, h) = offsets(c);
                (v.unwrap_or(0.0), h.unwrap_or(0.0), i, c)
            })
            .collect();
        items.sort_by(|a, b| a.0.total_cmp(&b.0).then(a.1.total_cmp(&b.1)).then(a.2.cmp(&b.2)));
        for (_, _, _, c) in items {
            match c {
                PageContent::Outline(o) => pg.items(o.items(), 0),
                PageContent::Image(i) => pg.image(i),
                PageContent::EmbeddedFile(f) => pg.file(f),
                PageContent::Ink(ink) => pg.ink(ink, false),
                PageContent::Unknown => pg.skip("an element OneNote alone shows"),
            }
        }
        let blocks = pg.blocks;
        Page {
            id: p.link_target_id().to_string(),
            title,
            level: p.level(),
            created: rfc3339(p.created_time()),
            modified: Some(rfc3339(p.updated_time())),
            author: p.author().map(str::to_string),
            blocks,
        }
    }
}

/// offsets are a page container's vertical and horizontal place.
fn offsets(c: &PageContent) -> (Option<f32>, Option<f32>) {
    match c {
        PageContent::Outline(o) => (o.offset_vertical(), o.offset_horizontal()),
        PageContent::Image(i) => (i.offset_vertical(), i.offset_horizontal()),
        PageContent::EmbeddedFile(f) => (f.offset_vertical(), f.offset_horizontal()),
        PageContent::Ink(i) => (i.offset_vertical(), i.offset_horizontal()),
        PageContent::Unknown => (None, None),
    }
}

fn rfc3339(t: time::UtcDateTime) -> String {
    format!(
        "{:04}-{:02}-{:02}T{:02}:{:02}:{:02}Z",
        t.year(),
        u8::from(t.month()),
        t.day(),
        t.hour(),
        t.minute(),
        t.second()
    )
}

/// PageReader turns one page's containers into blocks.
struct PageReader<'r, 't> {
    r: &'r mut Reader,
    title: &'t str,
    blocks: Vec<Block>,
}

impl PageReader<'_, '_> {
    fn skip(&mut self, what: &str) {
        let page = if self.title.is_empty() {
            "a page without a title"
        } else {
            self.title
        };
        self.r.out.skipped.push(format!("{page}: {what}"));
    }

    /// items walks an outline: groups keep their level, an element's
    /// children are one level deeper.
    fn items(&mut self, items: &[OutlineItem], depth: u32) {
        for it in items {
            match it {
                OutlineItem::Group(g) => self.items(g.outlines(), depth),
                OutlineItem::Element(e) => {
                    let mut out = Vec::new();
                    self.element(e, depth, &mut out);
                    self.blocks.append(&mut out);
                    self.items(e.children(), depth + 1);
                }
            }
        }
    }

    /// element reads one outline element into out (a page's blocks, or a
    /// table cell's).
    fn element(&mut self, e: &OutlineElement, depth: u32, out: &mut Vec<Block>) {
        // OneNote marks numbered lists with U+FFFD as the list format's
        // first character; any other marker is a bullet.
        let list = e.list_contents().first().map(|l| {
            if l.list_format().first() == Some(&'\u{fffd}') {
                "ordered"
            } else {
                "bullet"
            }
        });
        let mut first = true;
        for c in e.contents() {
            match c {
                Content::RichText(rt) => {
                    let (mut para, ink) = self.rich_text(rt);
                    para.depth = depth;
                    if first {
                        para.list = list;
                    }
                    first = false;
                    out.push(Block::Para(para));
                    if let Some(ink) = ink {
                        out.push(Block::Ink(ink));
                    }
                }
                Content::Table(t) => {
                    let table = self.table(t);
                    out.push(table);
                }
                Content::Image(i) => {
                    let saved = std::mem::take(&mut self.blocks);
                    self.image(i);
                    out.append(&mut std::mem::replace(&mut self.blocks, saved));
                }
                Content::EmbeddedFile(f) => {
                    let saved = std::mem::take(&mut self.blocks);
                    self.file(f);
                    out.append(&mut std::mem::replace(&mut self.blocks, saved));
                }
                Content::Ink(ink) => {
                    if let Some(ink) = ink_block(&[ink], false) {
                        out.push(Block::Ink(ink));
                    }
                }
                Content::Unknown => self.skip("an element OneNote alone shows"),
            }
        }
    }

    fn table(&mut self, t: &Table) -> Block {
        let mut rows = Vec::new();
        for row in t.contents() {
            let mut cells = Vec::new();
            for cell in row.contents() {
                let mut blocks = Vec::new();
                for e in cell.contents() {
                    self.element(e, 0, &mut blocks);
                    // A cell's nested items stay in the cell, flattened.
                    let saved = std::mem::take(&mut self.blocks);
                    self.items(e.children(), 1);
                    blocks.append(&mut std::mem::replace(&mut self.blocks, saved));
                }
                cells.push(blocks);
            }
            rows.push(cells);
        }
        Block::Table { rows }
    }

    fn image(&mut self, i: &Image) {
        for embed in i.embeds() {
            // An embedded video or web page: its address, as a link.
            let url = embed.source_url().to_string();
            if url.starts_with("http://") || url.starts_with("https://") {
                self.blocks.push(Block::Para(Para {
                    runs: vec![Run {
                        text: url.clone(),
                        href: Some(url),
                        ..Default::default()
                    }],
                    ..Default::default()
                }));
            }
        }
        if i.read().is_none() {
            if i.embeds().is_empty() {
                self.skip("a picture without its data");
            }
            return;
        }
        let ext = i
            .extension()
            .map(|e| e.trim_start_matches('.').to_ascii_lowercase())
            .unwrap_or_else(|| "png".into());
        let name = i
            .image_filename()
            .map(str::to_string)
            .filter(|n| !n.trim().is_empty())
            .unwrap_or_else(|| format!("picture.{ext}"));
        let blob = self.r.blobs.len();
        self.r.blobs.push(Blob::Image(i.clone()));
        self.blocks.push(Block::Image {
            blob,
            name,
            alt: i.alt_text().unwrap_or_default().to_string(),
            href: i.hyperlink_url().map(str::to_string),
        });
    }

    fn file(&mut self, f: &EmbeddedFile) {
        if f.size() == 0 && !matches!(f.data_status(), onenote_parser::contents::FileDataStatus::Available) {
            self.skip(&format!("the attached file {} (its data is not in the file)", f.filename()));
            return;
        }
        let blob = self.r.blobs.len();
        self.r.blobs.push(Blob::File(f.clone()));
        let name = if f.filename().trim().is_empty() {
            "attachment".to_string()
        } else {
            f.filename().to_string()
        };
        self.blocks.push(Block::File { blob, name });
    }

    fn ink(&mut self, ink: &OneInk, embedded: bool) {
        if let Some(b) = ink_block(&[ink], embedded) {
            self.blocks.push(Block::Ink(b));
        }
    }

    /// rich_text reads a paragraph: its runs with their formatting and
    /// links, its style (heading, code, quote) and tags, and any
    /// handwriting written inline (as a drawing after it).
    fn rich_text(&mut self, rt: &RichText) -> (Para, Option<Ink>) {
        let mut para = Para::default();
        match rt.paragraph_style().style_id() {
            Some(s) if s.len() == 2 && s.starts_with('h') => para.heading = s[1..].parse().ok().filter(|n| (1..=6).contains(n)),
            Some("code") => para.code = true,
            Some("blockquote") | Some("quote") => para.quote = true,
            _ => {}
        }
        for tag in rt.note_tags() {
            let Some(def) = tag.definition() else { continue };
            let shape = format!("{:?}", def.shape());
            if shape.contains("CheckBox") {
                para.todo = Some(tag.item_status().completed());
            } else {
                para.tags.push(Tag {
                    label: def.label().to_string(),
                    shape,
                });
            }
        }
        para.runs = runs(rt);
        let inks: Vec<&OneInk> = rt
            .embedded_objects()
            .iter()
            .filter_map(|o| match o {
                EmbeddedObject::Ink(c) => Some(c.ink()),
                _ => None,
            })
            .collect();
        (para, ink_block(&inks, true))
    }
}

/// runs splits a paragraph's text at its text-run ends (UTF-16 offsets)
/// and gives each piece its run's formatting and link. Hidden runs
/// (OneNote's hyperlink markers) are dropped; neighbours with the same
/// formatting are joined.
fn runs(rt: &RichText) -> Vec<Run> {
    let units: Vec<u16> = rt.text().encode_utf16().collect();
    let len = units.len() as u32;
    let mut ends: Vec<u32> = rt.text_run_indices().iter().map(|&i| i.min(len)).collect();
    if ends.last() != Some(&len) {
        ends.push(len);
    }
    let styles = rt.text_run_formatting();
    let links = rt.hyperlinks();
    let mut out: Vec<Run> = Vec::new();
    let mut start = 0u32;
    for (k, &end) in ends.iter().enumerate() {
        if end < start {
            continue;
        }
        let text = String::from_utf16_lossy(&units[start as usize..end as usize]).replace(['\u{000b}', '\r'], "\n");
        let style = styles.get(k).unwrap_or(rt.paragraph_style());
        let s = start;
        start = end;
        if style.hidden() || text.is_empty() {
            continue;
        }
        let href = links.iter().find(|l| l.start() <= s && s < l.end()).map(|l| l.target().to_string());
        let run = Run {
            text,
            b: style.bold(),
            i: style.italic(),
            u: style.underline() && href.is_none(),
            s: style.strikethrough(),
            sup: style.superscript(),
            sub: style.subscript(),
            hl: matches!(style.highlight(), Some(ColorRef::Manual { .. })),
            href,
        };
        match out.last_mut() {
            Some(prev)
                if Run {
                    text: String::new(),
                    ..prev.clone()
                } == Run {
                    text: String::new(),
                    ..run.clone()
                } =>
            {
                prev.text.push_str(&run.text)
            }
            _ => out.push(run),
        }
    }
    out
}

/// ink_block joins drawings into one, in pixels, moved to start at a
/// small margin. Strokes keep their colour, width and see-through
/// (highlighter) look; pressure is not in OneNote's files.
fn ink_block(inks: &[&OneInk], embedded: bool) -> Option<Ink> {
    let mut strokes = Vec::new();
    for ink in inks {
        collect(ink, embedded, &mut strokes);
    }
    if strokes.is_empty() {
        return None;
    }
    let (mut minx, mut miny, mut maxx, mut maxy) = (f32::MAX, f32::MAX, f32::MIN, f32::MIN);
    for s in &strokes {
        for p in &s.p {
            minx = minx.min(p[0] - s.s);
            miny = miny.min(p[1] - s.s);
            maxx = maxx.max(p[0] + s.s);
            maxy = maxy.max(p[1] + s.s);
        }
    }
    const MARGIN: f32 = 4.0;
    for s in &mut strokes {
        for p in &mut s.p {
            p[0] = round1(p[0] - minx + MARGIN);
            p[1] = round1(p[1] - miny + MARGIN);
        }
    }
    Some(Ink {
        w: (maxx - minx + 2.0 * MARGIN).ceil(),
        h: (maxy - miny + 2.0 * MARGIN).ceil(),
        strokes,
    })
}

fn round1(v: f32) -> f32 {
    (v * 10.0).round() / 10.0
}

/// collect adds a drawing's strokes (and its groups') in pixels. A
/// drawing on the page sits at its own offset; one written inside text
/// has none.
fn collect(ink: &OneInk, embedded: bool, out: &mut Vec<Stroke>) {
    for child in ink.child_groups() {
        collect(child, embedded, out);
    }
    let (dx, dy) = if embedded {
        (0.0, 0.0)
    } else {
        (
            ink.offset_horizontal().unwrap_or(0.0) * PX_PER_HALF_INCH,
            ink.offset_vertical().unwrap_or(0.0) * PX_PER_HALF_INCH,
        )
    };
    for st in ink.ink_strokes() {
        let p: Vec<[f32; 2]> = st
            .absolute_path()
            .iter()
            .filter(|q| q.x().is_finite() && q.y().is_finite())
            .map(|q| [q.x() / INK_UNITS_PER_PX + dx, q.y() / INK_UNITS_PER_PX + dy])
            .collect();
        if p.is_empty() {
            continue;
        }
        let c = st.color().unwrap_or(0);
        out.push(Stroke {
            // COLORREF: red in the lowest byte.
            c: format!("#{:02x}{:02x}{:02x}", c & 0xff, (c >> 8) & 0xff, (c >> 16) & 0xff),
            s: (st.width() / INK_UNITS_PER_PX).clamp(1.0, 64.0),
            hl: st.transparency().unwrap_or(0) > 0,
            p,
        });
    }
}
