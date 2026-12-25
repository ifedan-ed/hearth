//! Tools PdfCraft's automation table lacks that the PDF workspace's
//! whole-file tools need (internal/pdfops, docprops.go and pageutil.go):
//!
//! - `hearth_attachments`: a file's attachments listed, and their bytes
//!   written into the job folder for Hearth to save as files. PdfCraft
//!   adds and deletes attachments, and its renderer reads them, but no
//!   automation tool hands them out.
//! - `hearth_blank_pages`: how much of each page is ink, from a small
//!   drawing of it, so the workspace can pick the pages that are blank
//!   (a scanned blank page carries specks, so "no content at all" would
//!   miss it). The person sees the picked pages before anything is
//!   deleted.

use std::path::Path;
use std::sync::Arc;

use serde_json::{Value, json};

use crate::sign::inside;

/// The most attachments one job writes out: each is a file Hearth saves.
const MAX_ATTACHMENTS: usize = 500;

/// The most bytes one job writes out in all. Each attachment may unpack to
/// a gigabyte, and hundreds may share one packed stream of a megabyte: a
/// file made so would fill the server's disk before its time is up.
const MAX_WRITTEN: usize = 2 << 30;

/// `hearth_attachments {path, password?, out_dir?, which?}`: the
/// attachments of the PDF at `path` (document-level ones and those of
/// file attachment comments), each with its name, description and size.
/// With `out_dir`, each one (or only the 1-based indexes in `which`) is
/// written there as `<index>.bin`, and its entry names that file; when they
/// come to more than MAX_WRITTEN, the answer is `too_much` and no list.
pub fn attachments(root: &Path, a: &Value) -> Result<Value, String> {
    let rel = a["path"].as_str().ok_or("path is required")?;
    let bytes = Arc::new(std::fs::read(inside(root, rel)?).map_err(|e| format!("{rel}: {e}"))?);
    let password = a["password"].as_str();
    let info = pdfcraft_render::inspect(bytes.clone(), password).map_err(|e| e.to_string())?;
    let which: Option<Vec<usize>> = a["which"].as_array().map(|w| w.iter().filter_map(Value::as_u64).map(|n| n as usize).collect());
    // "." is the job folder itself, where Hearth reads the files back.
    let out = a["out_dir"].as_str().map(|d| if d == "." { Ok(root.to_path_buf()) } else { inside(root, d) }).transpose()?;
    if let Some(dir) = &out {
        std::fs::create_dir_all(dir).map_err(|e| format!("{}: {e}", dir.display()))?;
    }
    let mut written = 0;
    let mut list = Vec::new();
    for (i, att) in info.attachments.iter().take(MAX_ATTACHMENTS).enumerate() {
        let n = i + 1;
        let mut entry = json!({
            "index": n,
            "name": att.name,
            "description": att.description,
            "size": att.size,
            "comment": matches!(att.source, pdfcraft_render::AttachmentSource::Annotation { .. }),
        });
        if let (Some(dir), true) = (&out, which.as_ref().is_none_or(|w| w.contains(&n))) {
            match pdfcraft_render::attachment_data(&bytes, password, att) {
                Ok(data) => {
                    written += data.len();
                    if written > MAX_WRITTEN {
                        return Ok(json!({ "attachments": [], "too_much": true }));
                    }
                    let file = format!("{n}.bin");
                    std::fs::write(dir.join(&file), &data).map_err(|e| format!("{file}: {e}"))?;
                    entry["file"] = json!(file);
                    entry["size"] = json!(data.len());
                }
                // One unreadable attachment (an external reference, a
                // damaged stream) is reported, never the end of the rest.
                Err(e) => entry["error"] = json!(e),
            }
        }
        list.push(entry);
    }
    Ok(json!({ "attachments": list, "more": info.attachments.len() > MAX_ATTACHMENTS }))
}

/// How dark a pixel must be to count as ink: a little under paper white,
/// so a scan's grey paper is not ink but a pencil mark is.
const INK: u32 = 200;

/// `hearth_blank_pages {doc, pages}`: for each of `pages` (1-based) of the
/// open document, the share of its area that is ink, from a drawing at
/// 24 dpi (small enough to be quick on a long book, large enough that a
/// line of 9 pt text still shows). Pages that cannot be drawn are listed
/// with their error and never counted blank.
pub fn blank_pages(auto: &mut pdfcraft_automation::Automation, a: &Value) -> Result<Value, String> {
    let doc = a["doc"].as_u64().ok_or("doc is required")?;
    let pages = a["pages"].as_array().ok_or("pages is required")?;
    let mut out = Vec::with_capacity(pages.len());
    for p in pages {
        let page = p.as_u64().filter(|&p| p >= 1).ok_or("pages are 1-based numbers")? as usize;
        match auto.render_pixels(doc, page, 24.0 / 72.0) {
            Ok((w, h, pixels)) => {
                let total = (w as usize * h as usize).max(1);
                let ink = pixels.chunks_exact(4).filter(|px| dark(px)).count();
                out.push(json!({ "page": page, "ink": ink as f64 / total as f64 }));
            }
            Err(e) => out.push(json!({ "page": page, "error": e.to_string() })),
        }
    }
    Ok(json!({ "pages": out }))
}

/// Whether a pixel (its bytes R, G, B, A) is ink: its darkest channel
/// under INK, so coloured marks count as well as black.
fn dark(px: &[u8]) -> bool {
    let &[r, g, b, alpha] = px else { return false };
    alpha > 0 && u32::from(r.min(g).min(b)) < INK
}

#[cfg(test)]
mod tests {
    use super::dark;

    #[test]
    fn paper_is_not_ink_and_marks_are() {
        assert!(!dark(&[255, 255, 255, 255]));
        assert!(!dark(&[235, 232, 225, 255]), "a scan's grey paper");
        assert!(dark(&[20, 20, 20, 255]));
        assert!(dark(&[255, 40, 40, 255]), "red ink");
        assert!(!dark(&[0, 0, 0, 0]), "transparent");
    }
}
