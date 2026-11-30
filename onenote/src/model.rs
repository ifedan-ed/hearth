//! What hearth-onenote hands back: a plain description of the notebook,
//! written as JSON. It names no Hearth types; the Go importer
//! (internal/notes/importer/onenote_native.go) turns it into Notes' pages.
//!
//! The shape follows what a page means rather than how OneNote lays it
//! out: blocks in reading order, each paragraph with its indent depth and
//! list or to-do marker, so the Go side can rebuild real nested lists,
//! task lists and tables. Pictures and attached files are not inlined in
//! the JSON; they follow it as numbered blobs (main.rs).

use serde::Serialize;

/// The whole result.
#[derive(Serialize, Default)]
pub struct Notebook {
    /// Sections in OneNote's order. A section inside section groups
    /// carries the groups' names first in its path.
    pub sections: Vec<Section>,
    /// Things the parser or this program could not read, in words, for
    /// the person (a section that failed, a picture with no data).
    pub skipped: Vec<String>,
    /// The parser's own notes on oddities it worked around, for the
    /// server's log only.
    pub warnings: Vec<String>,
    /// How many blobs follow the JSON.
    pub blobs: usize,
}

/// One section.
#[derive(Serialize)]
pub struct Section {
    /// Section group names, then the section's own name.
    pub path: Vec<String>,
    /// The section tab's colour as #rrggbb, when OneNote set one.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub color: Option<String>,
    pub pages: Vec<Page>,
}

/// One page.
#[derive(Serialize)]
pub struct Page {
    /// OneNote's page id ({GUID}), which onenote: links name.
    pub id: String,
    pub title: String,
    /// 1 for a page, 2 and 3 for its subpages.
    pub level: i32,
    /// RFC 3339, UTC.
    pub created: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub modified: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub author: Option<String>,
    pub blocks: Vec<Block>,
}

/// A block of a page, in reading order (top to bottom, then left to
/// right, as OneNote's floating containers sit on the page).
#[derive(Serialize)]
#[serde(tag = "t", rename_all = "lowercase")]
pub enum Block {
    /// A paragraph, list item or to-do item.
    Para(Para),
    /// A table; each cell holds blocks.
    Table { rows: Vec<Vec<Vec<Block>>> },
    /// A picture (blob index).
    Image {
        blob: usize,
        name: String,
        #[serde(skip_serializing_if = "String::is_empty")]
        alt: String,
        #[serde(skip_serializing_if = "Option::is_none")]
        href: Option<String>,
    },
    /// An attached file (blob index).
    File { blob: usize, name: String },
    /// Pen strokes, in CSS pixels from the drawing's top left corner.
    Ink(Ink),
}

/// A paragraph with its place in the outline.
#[derive(Serialize, Default)]
pub struct Para {
    pub runs: Vec<Run>,
    /// Indent level inside its outline (0 at the left).
    pub depth: u32,
    /// "bullet" or "ordered" when the paragraph is a list item.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub list: Option<&'static str>,
    /// Some(done) when a to-do tag sits on the paragraph.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub todo: Option<bool>,
    /// Other tags' names (Important, Question...), with their shape.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub tags: Vec<Tag>,
    /// 1 to 6 for OneNote's Heading styles.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub heading: Option<u8>,
    /// OneNote's Code and Quote styles.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub code: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub quote: bool,
}

/// A note tag that is not a to-do box.
#[derive(Serialize)]
pub struct Tag {
    pub label: String,
    /// The parser's shape name (YellowStar, QuestionMark...).
    pub shape: String,
}

/// A stretch of text with one formatting.
#[derive(Serialize, Default, Clone, PartialEq)]
pub struct Run {
    pub text: String,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub b: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub i: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub u: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub s: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub sup: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub sub: bool,
    /// Highlighted (any highlight colour).
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub hl: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub href: Option<String>,
}

/// A drawing.
#[derive(Serialize, Default)]
pub struct Ink {
    pub w: f32,
    pub h: f32,
    pub strokes: Vec<Stroke>,
}

/// One pen stroke.
#[derive(Serialize)]
pub struct Stroke {
    /// #rrggbb
    pub c: String,
    /// Pen width in pixels.
    pub s: f32,
    /// A highlighter (see-through) stroke.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub hl: bool,
    /// Points, [x, y] in pixels.
    pub p: Vec<[f32; 2]>,
}
