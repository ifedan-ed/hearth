//! The browser's door: one open document and at most one block being
//! edited, called from the editing worker (web/src/screens/pdf/textedit/
//! worker.ts) with JSON in and out. A worker holds one instance; a new
//! version of the file is opened again.

use std::cell::RefCell;

use serde_json::{Value, json};
use wasm_bindgen::prelude::*;

use crate::{Editor, Frame, Session, StyleRange};
use pdfcraft_edit::added::Align;

thread_local! {
    static EDITOR: RefCell<Option<Editor>> = const { RefCell::new(None) };
    static SESSION: RefCell<Option<Session>> = const { RefCell::new(None) };
}

fn err(e: impl std::fmt::Display) -> JsValue {
    JsValue::from_str(&e.to_string())
}

/// Opens the document (its whole bytes); any block being edited ends.
#[wasm_bindgen]
pub fn open(bytes: Vec<u8>) -> Result<(), JsValue> {
    let editor = Editor::open(bytes).map_err(err)?;
    SESSION.with(|s| s.borrow_mut().take());
    EDITOR.with(|e| *e.borrow_mut() = Some(editor));
    Ok(())
}

/// The blocks of page `page` (0-based) as JSON: `[{index, text, rect, ink, lines, ...}]`.
#[wasm_bindgen]
pub fn blocks(page: usize) -> Result<String, JsValue> {
    EDITOR.with(|e| {
        let e = e.borrow();
        let editor = e.as_ref().ok_or_else(|| err("no document"))?;
        let blocks = editor.blocks(page).map_err(err)?;
        Ok(Value::Array(blocks.iter().map(|b| b.json()).collect()).to_string())
    })
}

/// Starts editing block `block` of page `page`; returns the block and the
/// styles its family has: `{block, variants}`.
#[wasm_bindgen]
pub fn begin(page: usize, block: usize) -> Result<String, JsValue> {
    let session = EDITOR.with(|e| {
        let e = e.borrow();
        let editor = e.as_ref().ok_or_else(|| err("no document"))?;
        editor.session(page, block).map_err(err)
    })?;
    let out = json!({ "block": session.block.json(), "variants": session.variants() }).to_string();
    SESSION.with(|s| *s.borrow_mut() = Some(session));
    Ok(out)
}

/// Lays out the draft `text` with the person's style runs (JSON
/// `[{start, end, bold, italic}]`, UTF-16 offsets) and, when `size` is a
/// number above zero, the whole block in that size; when `width` is a
/// number above zero, in a box that wide whose left edge moved by `dx`,
/// aligned by `align` ("left", "center", "right", or "" for the
/// block's own).
#[wasm_bindgen]
pub fn layout(text: &str, ranges: &str, size: f64, width: f64, dx: f64, align: &str) -> Result<String, JsValue> {
    let ranges: Vec<Value> = serde_json::from_str(ranges).map_err(err)?;
    let ranges: Vec<StyleRange> = ranges
        .iter()
        .map(|r| StyleRange {
            start: r["start"].as_u64().unwrap_or(0) as usize,
            end: r["end"].as_u64().unwrap_or(0) as usize,
            bold: r["bold"].as_bool().unwrap_or(false),
            italic: r["italic"].as_bool().unwrap_or(false),
        })
        .collect();
    SESSION.with(|s| {
        let s = s.borrow();
        let session = s.as_ref().ok_or_else(|| err("no block is being edited"))?;
        let align = match align {
            "left" => Some(Align::Left),
            "center" => Some(Align::Center),
            "right" => Some(Align::Right),
            _ => None,
        };
        let frame = (width > 0.0 && width.is_finite() && dx.is_finite()).then_some(Frame { width, dx, align });
        Ok(session.draft_in(text, &ranges, (size > 0.0).then_some(size), frame.as_ref()).map_err(err)?.json().to_string())
    })
}

/// Which of the server's complete faces (`list`: Hearth's /pdf-fonts
/// answer, `[{family, style, postscript, sha256}]`) block `block` of page
/// `page` names, by PdfCraft's own rule (server_faces::rank), as the
/// hashes to fetch: JSON `["<sha256>", ...]`. Faces already offered are
/// left out, so a second block in the same font fetches nothing.
#[wasm_bindgen]
pub fn server_faces_wanted(page: usize, block: usize, list: &str) -> Result<String, JsValue> {
    let list: Vec<Value> = serde_json::from_str(list).map_err(err)?;
    let fonts: Vec<String> = EDITOR.with(|e| {
        let e = e.borrow();
        let editor = e.as_ref().ok_or_else(|| err("no document"))?;
        let blocks = editor.blocks(page).map_err(err)?;
        let b = blocks.into_iter().nth(block).ok_or_else(|| err("no such block"))?;
        Ok::<_, JsValue>(b.lines.iter().map(|l| l.base_font.clone()).collect())
    })?;
    let offered = pdfcraft_fonts::server_faces::listed();
    let wanted: Vec<&str> = list
        .iter()
        .filter(|f| {
            let (family, style, ps) = (f["family"].as_str().unwrap_or(""), f["style"].as_str().unwrap_or(""), f["postscript"].as_str().unwrap_or(""));
            !offered.iter().any(|(fa, st)| fa == family && st == style)
                && fonts.iter().any(|base| pdfcraft_fonts::server_faces::rank(base, family, style, ps).is_some())
        })
        .filter_map(|f| f["sha256"].as_str())
        .collect();
    Ok(json!(wanted).to_string())
}

/// Offers one complete face fetched from the server (its file's bytes) for
/// the rest of the worker's life; a draft then writes letters the PDF's
/// subset of that font lacks in it, as the save does. Returns
/// `{family, style}`.
#[wasm_bindgen]
pub fn add_server_face(bytes: Vec<u8>) -> Result<String, JsValue> {
    let (family, style) = pdfcraft_fonts::server_faces::add(bytes).map_err(err)?;
    Ok(json!({ "family": family, "style": style }).to_string())
}

/// Ends the editing of the block.
#[wasm_bindgen]
pub fn end() {
    SESSION.with(|s| s.borrow_mut().take());
}
