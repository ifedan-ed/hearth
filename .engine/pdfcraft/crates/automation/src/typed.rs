//! The text a browser's PDF editor stored without drawing it, drawn (`doc_draw_typed`).

use pdfcraft_engine::{Edit, EditNotice};
use serde_json::{Value, json};

use crate::{Args, Automation, Result};

impl Automation {
    /// Draw such text boxes and field values with embedded fonts. Nothing to draw is not an
    /// error: `drawn` is 0 and no edit is made. `missing` holds the letters no font at hand has,
    /// each once, which are drawn as `?`.
    pub(crate) fn draw_typed(&mut self, a: &Args) -> Result<Value> {
        let flag_new = a.opt_bool("flag_new")?.unwrap_or(false);
        let id = self.doc(a)?.id;
        let drawn = self.session.count_undrawn_typed(id);
        if drawn == 0 {
            return Ok(json!({ "drawn": 0, "missing": "" }));
        }
        self.apply(a, Edit::DrawTyped { flag_new })?;
        let mut missing = String::new();
        for notice in &self.doc(a)?.edit_notices {
            if let EditNotice::Undrawn(text) = notice {
                missing.extend(text.letters.chars().filter(|c| !missing.contains(*c)).collect::<Vec<_>>());
            }
        }
        Ok(json!({ "drawn": drawn, "missing": missing }))
    }
}
