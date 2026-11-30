//! hearth-pdf-text: a PDF page's text as blocks one edits in place, and the
//! layout of an edited block exactly as saving will write it.
//!
//! The browser's editor (web/src/screens/pdf/textedit) runs this crate as
//! WebAssembly in a worker. It asks for a page's blocks (paragraphs, as
//! PdfCraft groups the page's runs into rows and rows into paragraphs: the
//! same numbering the server's `text_edit` takes), with every measurement it
//! draws by: where each character boundary sits on its baseline, how far the
//! glyphs reach up and down, the block's box around its ink. While the
//! person types, it lays the draft out with PdfCraft's own paragraph rewrite
//! on a copy of the document (the rewrite the server runs on save) and reads
//! the result back, so the rows, line breaks, positions and fonts on screen
//! are the ones the file will hold. The web never measures text itself.
//!
//! Everything is in view space: points from the page's top-left corner as
//! displayed (crop box, page rotation applied), the space pdf.js and the
//! workspace's overlay use.

mod blocks;
mod drawn;
mod geometry;
mod layout;
#[cfg(target_arch = "wasm32")]
mod wasm;

pub use blocks::{Block, BlockLine, page_blocks};
pub use geometry::View;
pub use drawn::Shape;
pub use layout::{Draft, Frame, Session, StyleRange};

use std::sync::Arc;

/// An open document for the editor: parsed once, read page by page.
pub struct Editor {
    doc: pdfcraft_cos::Document,
}

impl Editor {
    /// Opens a PDF from its bytes (no password: the workspace edits only
    /// files it can open as they are).
    pub fn open(bytes: Vec<u8>) -> Result<Self, String> {
        let doc = pdfcraft_cos::Document::open(Arc::new(bytes)).map_err(|e| e.to_string())?;
        Ok(Self { doc })
    }

    /// The document, for the modules that read it.
    pub fn doc(&self) -> &pdfcraft_cos::Document {
        &self.doc
    }

    /// The blocks of page `page` (0-based).
    pub fn blocks(&self, page: usize) -> Result<Vec<Block>, String> {
        page_blocks(&self.doc, page)
    }

    /// Starts editing block `block` of page `page` (both 0-based).
    pub fn session(&self, page: usize, block: usize) -> Result<Session, String> {
        Session::open(&self.doc, page, block)
    }
}

#[cfg(test)]
mod tests;
