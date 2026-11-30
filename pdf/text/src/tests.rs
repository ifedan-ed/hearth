//! The block model and the layout on generated layouts (testdata/: made
//! by LibreOffice and Typst from the sources beside them; see
//! testdata/README).
//!
//! What is checked: blocks are grouped as a reader groups them (columns,
//! list items, table cells and turned text apart; a justified paragraph and
//! a paragraph of mixed fonts whole); every line's carets are complete and
//! advance along its baseline; ink boxes are at least the typographic box;
//! and, as properties over random edits, the draft the editor shows is the
//! text and the rows that saving writes.

use proptest::prelude::*;

use crate::{Editor, StyleRange};

fn open(name: &str) -> Editor {
    let path = format!("{}/testdata/{name}", env!("CARGO_MANIFEST_DIR"));
    Editor::open(std::fs::read(&path).unwrap_or_else(|e| panic!("{path}: {e}"))).unwrap()
}

/// The first block whose text holds `part`.
fn find<'a>(blocks: &'a [crate::Block], part: &str) -> &'a crate::Block {
    blocks.iter().find(|b| b.text.contains(part)).unwrap_or_else(|| panic!("no block holds {part:?}: {:#?}", blocks.iter().map(|b| &b.text).collect::<Vec<_>>()))
}

fn words(s: &str) -> String {
    s.split_whitespace().collect::<Vec<_>>().join(" ")
}

#[test]
fn columns_lists_tables_and_turned_text_are_blocks_of_their_own() {
    let e = open("layouts.pdf");
    let blocks = e.blocks(0).unwrap();
    let justified = find(&blocks, "A justified paragraph");
    assert!(justified.text.ends_with("always ends."), "{:?}", justified.text);
    assert!(!justified.text.contains('\n'), "the wraps of a justified paragraph reflow: {:?}", justified.text);
    let left = find(&blocks, "The left column");
    let right = find(&blocks, "The right column");
    assert!(!left.text.contains("right column"), "columns stay apart: {:?}", left.text);
    assert!(left.ink[2] < right.ink[0], "the left column ends before the right begins: {:?} {:?}", left.ink, right.ink);
    let first = find(&blocks, "First item");
    assert!(!first.text.contains("Second item"), "list items are blocks of their own: {:?}", first.text);
    find(&blocks, "An indented item");
    // Table cells: each its own block, never a row of the table run together.
    for cell in ["Instrument", "Mass spectrometer", "412", "22%"] {
        let b = find(&blocks, cell);
        assert!(b.text.len() < 25, "a table cell is its own block: {:?}", b.text);
    }
    let mixed = find(&blocks, "Mixed fonts in one paragraph");
    assert!(mixed.text.contains("a sans serif phrase"), "mixed fonts stay one paragraph: {:?}", mixed.text);
    assert!(mixed.lines.iter().any(|l| l.bold) && mixed.lines.iter().any(|l| l.italic));
    let turned = find(&blocks, "Turned text");
    assert!((turned.rotation.abs() - 90.0).abs() < 1.0, "turned a quarter: {}", turned.rotation);
    assert!(turned.refused.is_none(), "turned text is editable: {:?}", turned.refused);
}

#[test]
fn carets_cover_every_character_and_advance_along_the_baseline() {
    for name in ["layouts.pdf", "abstract-libreoffice.pdf", "abstract-typst.pdf"] {
        let e = open(name);
        for b in e.blocks(0).unwrap().iter().filter(|b| b.refused.is_none()) {
            for l in &b.lines {
                assert_eq!(l.stops.len(), l.text.encode_utf16().count() + 1, "{name}: {:?}", l.text);
                // Along the baseline: each stop at or past the one before.
                // The baseline's direction: up turned a quarter back.
                let d = [-l.up[1], l.up[0]];
                let along: Vec<f64> = l.stops.iter().map(|p| p[0] * d[0] + p[1] * d[1]).collect();
                assert!(along.windows(2).all(|w| w[1] >= w[0] - 0.01), "{name}: {:?} {along:?}", l.text);
                // The block's text holds the line at its offset.
                let text: Vec<u16> = b.text.encode_utf16().collect();
                let at: Vec<u16> = l.text.encode_utf16().collect();
                let got = &text[l.start..l.start + at.len()];
                assert!(got == at.as_slice() || String::from_utf16_lossy(got).split_whitespace().eq(l.text.split_whitespace()), "{name}: {:?}", l.text);
            }
        }
    }
}

#[test]
fn ink_boxes_hold_the_glyphs_descenders() {
    // Libertinus and Liberation draw "g", "p" and "y" below their
    // descriptors' /Descent: the box a line edit used to outline ran
    // through them. The ink box goes down to the font's glyph box.
    for name in ["abstract-libreoffice.pdf", "abstract-typst.pdf"] {
        let e = open(name);
        let blocks = e.blocks(0).unwrap();
        for b in &blocks {
            for l in &b.lines {
                let baseline = l.stops[0][1];
                assert!(l.ink[3] >= baseline + 0.23 * l.size, "{name}: {:?}: the box ends {} below the baseline", l.text, l.ink[3] - baseline);
                assert!(l.ink[1] <= baseline - 0.69 * l.size, "{name}: {:?}", l.text);
            }
        }
    }
}

#[test]
fn an_unchanged_draft_keeps_the_rows() {
    let e = open("abstract-libreoffice.pdf");
    let blocks = e.blocks(0).unwrap();
    let methods = find(&blocks, "Methods:");
    let s = e.session(0, methods.index).unwrap();
    let d = s.draft(&methods.text, &[], None).unwrap();
    assert!(d.complete);
    assert_eq!(words(&d.lines.iter().map(|l| l.text.as_str()).collect::<Vec<_>>().join(" ")), words(&methods.text));
}

#[test]
fn a_longer_draft_wraps_inside_the_column_and_grows_down() {
    let e = open("abstract-libreoffice.pdf");
    let blocks = e.blocks(0).unwrap();
    let col = find(&blocks, "department. Scheduling shared");
    let text = col.text.replacen("leaves ", "leaves, as every department head who has tried to book one will know, ", 1);
    let d = e.session(0, col.index).unwrap().draft(&text, &[], None).unwrap();
    assert!(d.complete && d.substituted.is_none());
    // Never past the column's right edge (the fault a line edit wrote).
    assert!(d.ink[2] <= col.ink[2] + 0.5, "{:?} past {:?}", d.ink, col.ink);
    assert!(d.ink[3] > col.ink[3], "the block grows downward");
    assert!((d.ink[1] - col.ink[1]).abs() < 0.5, "its top stays");
}

#[test]
fn a_letter_the_subset_lacks_is_reported_with_the_face_that_would_stand_in() {
    let e = open("abstract-libreoffice.pdf");
    let blocks = e.blocks(0).unwrap();
    let b = find(&blocks, "Conclusions:");
    let d = e.session(0, b.index).unwrap().draft(&b.text.replacen("plain", "plaiŽn", 1), &[], None).unwrap();
    assert!(d.substituted.is_some(), "Ž is not in the subset");
    assert_eq!(d.missing, "Ž");
}

#[test]
fn bold_is_offered_where_the_page_embeds_the_face() {
    let e = open("abstract-libreoffice.pdf");
    let blocks = e.blocks(0).unwrap();
    let b = find(&blocks, "Results:");
    let s = e.session(0, b.index).unwrap();
    assert_eq!(s.variants()["bold"], true);
    // "Idle" made bold: drawn in the page's own bold face.
    let at = b.text.find("Idle").unwrap();
    // "Results" in bold: the page's bold subset has those letters.
    let d = s.draft(&b.text, &[StyleRange { start: 0, end: 7, bold: true, italic: false }], None).unwrap_or_else(|e| panic!("{e}"));
    assert!(d.missing.is_empty() && d.substituted.is_none(), "{d:?}");
    // "Idle" in bold: the subset lacks "I" (and more), so the run is set in
    // the similar standard bold and the letters are asked about.
    let d = s.draft(&b.text, &[StyleRange { start: at, end: at + 4, bold: true, italic: false }], None).unwrap_or_else(|e| panic!("{e}"));
    assert!(d.missing.contains('I'), "{:?}", d.missing);
    assert!(d.substituted.is_some());
    assert!(d.lines.iter().any(|l| l.text.contains("Idle") && l.bold), "{:?}", d.lines.iter().map(|l| (&l.text, l.bold)).collect::<Vec<_>>());
}

/// Commits `text` to block `block` the way the server does and returns the
/// page's blocks afterwards.
fn commit(e: &Editor, page: usize, block: usize, text: &str, substitute: bool) -> Vec<crate::Block> {
    let mut doc = e.doc().clone();
    // As the server sends it: a letter the fonts lack is refused, never set
    // in another face, unless the person agreed (substitute).
    let style = pdfcraft_edit::BlockStyle { refuse_substitute: !substitute, ..Default::default() };
    pdfcraft_edit::text::rewrite_block(&mut doc, page, block, Some(text), &style).unwrap();
    crate::page_blocks(&doc, page).unwrap()
}

proptest! {
    #![proptest_config(ProptestConfig { cases: 48, .. ProptestConfig::default() })]

    /// Edit then extract gives the edited text, and the rows the editor
    /// showed are the rows saving wrote.
    #[test]
    fn what_the_draft_shows_is_what_is_saved(at in 0usize..400, insert in "[a-z]{1,9}( [a-z]{1,9}){0,6}", delete in 0usize..30, file in 0usize..2) {
        let name = ["abstract-libreoffice.pdf", "abstract-typst.pdf"][file];
        let e = open(name);
        let blocks = e.blocks(0).unwrap();
        let b = find(&blocks, "requests were collected for a day and then placed").clone();
        let mut text = b.text.clone();
        let mut at = at.min(text.len());
        while !text.is_char_boundary(at) { at -= 1; }
        let mut end = (at + delete).min(text.len());
        while !text.is_char_boundary(end) { end -= 1; }
        text.replace_range(at..end, &insert);
        let draft = e.session(0, b.index).unwrap().draft(&text, &[], None).unwrap();
        prop_assert!(draft.complete, "{name}: the draft's rows do not spell {text:?}");
        // A stand-in face is used only for letters the draft names.
        prop_assert!(draft.substituted.is_none() || !draft.missing.is_empty(), "{name}: a stand-in face for no named letter in {text:?}");
        let after = commit(&e, 0, b.index, &text, !draft.missing.is_empty());
        // The saved page's text where the block and the draft are: the
        // edited text, in order (a rewrite may leave its rows in more than
        // one block afterwards, as the page's grouping reads them).
        let region = [draft.ink[0].min(b.ink[0]), draft.ink[1].min(b.ink[1]), draft.ink[2].max(b.ink[2]), draft.ink[3].max(b.ink[3])];
        let inside = |p: [f64; 2]| p[0] >= region[0] && p[0] <= region[2] && p[1] >= region[1] && p[1] <= region[3];
        // In reading order: rows from the top, each from its start (rows the
        // edit left alone keep their place in the content stream, so the
        // page's blocks may list them apart from the rewritten ones).
        let mut saved: Vec<&crate::BlockLine> = after.iter().flat_map(|x| x.lines.iter()).filter(|l| inside(l.stops[0])).collect();
        saved.sort_by(|a, b| ((a.stops[0][1] * 10.0).round()).total_cmp(&((b.stops[0][1] * 10.0).round())).then(a.stops[0][0].total_cmp(&b.stops[0][0])));
        let saved_text = saved.iter().map(|l| l.text.as_str()).collect::<Vec<_>>().join(" ");
        // (Spacing aside: runs of one row are listed apart, with or without a space between.)
        let letters = |s: &str| s.split_whitespace().collect::<String>();
        prop_assert_eq!(letters(&saved_text), letters(&text), "{}: saved text", name);
        // The rows the editor showed are the rows saving wrote, where they wrote them.
        let shown: Vec<&str> = draft.lines.iter().map(|l| l.text.trim()).filter(|t| !t.is_empty()).collect();
        let written: Vec<&str> = saved.iter().map(|l| l.text.trim()).filter(|t| !t.is_empty()).collect();
        prop_assert_eq!(&shown, &written);
        let shown_at: Vec<[f64; 2]> = draft.lines.iter().filter(|l| !l.text.trim().is_empty()).map(|l| l.stops[0]).collect();
        let written_at: Vec<[f64; 2]> = saved.iter().filter(|l| !l.text.trim().is_empty()).map(|l| l.stops[0]).collect();
        for (p, q) in shown_at.iter().zip(&written_at) {
            prop_assert!((p[0] - q[0]).abs() < 0.01 && (p[1] - q[1]).abs() < 0.01, "{:?} {:?}", p, q);
        }
    }
}

#[test]
fn opening_bytes_that_are_not_a_pdf_fails_plainly() {
    assert!(Editor::open(b"not a pdf".to_vec()).is_err());
}

#[test]
fn right_to_left_text_is_left_alone() {
    let e = open("libreoffice-tagged.pdf");
    let blocks = e.blocks(0).unwrap();
    // The Hebrew lines are not offered for editing in place.
    let hebrew: Vec<_> = blocks.iter().filter(|b| b.text.chars().any(|c| ('\u{0590}'..='\u{05FF}').contains(&c))).collect();
    assert!(!hebrew.is_empty() && hebrew.iter().all(|b| b.refused.is_some()));
}

/// The draft's glyph table as the drawing module keeps it.
fn glyphs_of(d: &crate::Draft) -> crate::drawn::Glyphs {
    let mut g = crate::drawn::Glyphs::default();
    let n = d.glyphs.keys().max().map_or(0, |k| k + 1);
    g.paths = (0..n).map(|i| d.glyphs.get(&i).cloned().unwrap_or_default()).collect();
    g
}

/// The shapes' box (view space), for checking where a draft is drawn.
fn shapes_box(d: &crate::Draft) -> [f64; 4] {
    d.shapes.iter().filter_map(|s| crate::drawn::shape_box(s, &glyphs_of(d))).reduce(crate::blocks::union).expect("the draft has shapes")
}

#[test]
fn a_draft_in_a_separation_colour_is_drawn_in_that_ink_with_the_page_s_own_glyphs() {
    // Maintainer's book (2026-11-25): bare CFF subsets, text in a "Black"
    // separation set with `1 scn`. The draft was read as white and its
    // glyphs had no outlines, so typing blanked the text.
    let e = open("separation-book.pdf");
    let blocks = e.blocks(0).unwrap();
    for (part, edit, ink) in [
        ("To our children:", ("our", "ouyyy"), [0.0, 0.0, 0.0]),
        ("A paragraph set in a Black", ("Black", "Blacker"), [0.0, 0.0, 0.0]),
        ("A line in a spot colour", ("red", "reds"), [0.82, 0.1, 0.2]),
        // A letter typed after the row's last character (the editor's End).
        ("To our children:", ("children:", "children:o"), [0.0, 0.0, 0.0]),
    ] {
        let b = find(&blocks, part);
        let text = b.text.replacen(edit.0, edit.1, 1);
        let d = e.session(0, b.index).unwrap().draft(&text, &[], None).unwrap();
        assert!(d.complete, "{part}: the draft's rows spell the text");
        // Every letter drawn, as the renderer draws the draft's copy.
        let letters = text.chars().filter(|c| !c.is_whitespace()).count();
        assert_eq!(d.shapes.len(), letters, "{part}: a shape per letter");
        for s in &d.shapes {
            assert!(s.rgba.iter().zip(ink).all(|(a, b)| (a - b).abs() < 0.02) && s.rgba[3] > 0.99, "{part}: drawn in {:?}, the ink is {ink:?}", s.rgba);
        }
        // Where the draft's rows are.
        let [x0, y0, x1, y1] = shapes_box(&d);
        assert!(x0 >= d.ink[0] - 1.0 && y0 >= d.ink[1] - 1.0 && x1 <= d.ink[2] + 1.0 && y1 <= d.ink[3] + 1.0, "{part}: shapes {:?} outside the ink {:?}", [x0, y0, x1, y1], d.ink);
        // The lines' colour (what the block reports) is the ink too.
        assert!(d.lines.iter().all(|l| l.color.iter().zip(ink).all(|(a, b)| (a - b).abs() < 0.02)), "{part}: {:?}", d.lines[0].color);
    }
}

#[test]
fn an_edit_in_the_first_row_leaves_the_rows_below_where_they_were() {
    // The dedication: a hard break after the first row, the next two rows
    // one paragraph centred. Editing the first row moved the rows below
    // down by half the size (a paragraph gap the page never had) and, in
    // the draft, drew the last row over the one above it.
    for (name, part) in [("separation-book.pdf", "To our children:"), ("abstract-libreoffice.pdf", "requests were collected for a day")] {
        let e = open(name);
        let blocks = e.blocks(0).unwrap();
        let b = find(&blocks, part);
        // Two letters of the first row's last word change places (no new
        // glyph, the row's width all but the same).
        let first = b.lines[0].text.trim().to_owned();
        let word = first.split_whitespace().last().unwrap().to_owned();
        let mut w: Vec<char> = word.chars().collect();
        w.swap(0, 1);
        let changed = first.replacen(&word, &w.iter().collect::<String>(), 1);
        let text = b.text.replacen(&first, &changed, 1);
        let d = e.session(0, b.index).unwrap().draft(&text, &[], None).unwrap();
        let before: Vec<f64> = b.lines.iter().map(|l| l.stops[0][1]).collect();
        let shown: Vec<f64> = d.lines.iter().map(|l| l.stops[0][1]).collect();
        assert_eq!(before.len(), shown.len(), "{name}: rows {:?} {:?}", b.lines.iter().map(|l| &l.text).collect::<Vec<_>>(), d.lines.iter().map(|l| &l.text).collect::<Vec<_>>());
        for (a, s) in before.iter().zip(&shown) {
            assert!((a - s).abs() < 0.01, "{name}: a row moved from {a} to {s} ({before:?} -> {shown:?})");
        }
        // And saving writes them there too.
        let after = commit(&e, 0, b.index, &text, false);
        let mut saved: Vec<f64> = after.iter().flat_map(|x| x.lines.iter()).filter(|l| l.stops[0][1] >= b.ink[1] - 1.0 && l.stops[0][1] <= b.ink[3] + 1.0).map(|l| l.stops[0][1]).collect();
        saved.sort_by(f64::total_cmp);
        saved.dedup_by(|a, b| (*a - *b).abs() < 0.01);
        let mut want = before.clone();
        want.dedup_by(|a, b| (*a - *b).abs() < 0.01);
        assert_eq!(saved.len(), want.len(), "{name}: saved rows {saved:?}, before {want:?}");
        for (a, s) in want.iter().zip(&saved) {
            assert!((a - s).abs() < 0.01, "{name}: saved row at {s}, was {a}");
        }
    }
}

#[test]
fn every_row_of_a_draft_has_its_shapes() {
    let e = open("abstract-libreoffice.pdf");
    let blocks = e.blocks(0).unwrap();
    let b = find(&blocks, "requests were collected for a day");
    let text = b.text.replacen("collected", "gathered", 1);
    let d = e.session(0, b.index).unwrap().draft(&text, &[], None).unwrap();
    for (i, l) in d.lines.iter().enumerate() {
        if l.text.trim().is_empty() {
            continue;
        }
        let letters = l.text.chars().filter(|c| !c.is_whitespace()).count();
        let shapes = d.shapes.iter().filter(|s| s.row == Some(i)).count();
        // Every letter; a space a font draws (an empty or a visible glyph) may add one.
        assert!(shapes >= letters && shapes <= letters + 2, "row {i} {:?}: {shapes} shapes, {letters} letters", l.text);
    }
}

#[test]
fn a_shorter_word_over_a_scan_is_drawn_with_the_cover_saving_paints() {
    // Recognised text is invisible over the scanned picture of the words;
    // saving covers the changed words in the paper's colour and draws the
    // new ones. A cover wider than the new text was left out of the draft,
    // so the new word stood over the old scanned one.
    let e = open("ocr-line.pdf");
    let blocks = e.blocks(0).unwrap();
    let b = find(&blocks, "Internationally");
    assert!(b.invisible);
    let text = b.text.replacen("Internationally", "In", 1);
    let d = e.session(0, b.index).unwrap().draft(&text, &[], None).unwrap();
    let covers: Vec<[f64; 4]> = d.shapes.iter().filter(|s| s.row.is_none()).filter_map(|s| crate::drawn::shape_box(s, &glyphs_of(&d))).collect();
    assert!(!covers.is_empty(), "the cover is drawn");
    // It reaches over the old word, which ran wider than the new one.
    let old_word_end = b.lines[0].stops[15][0];
    assert!(covers.iter().any(|c| c[2] >= old_word_end - 0.5), "cover {covers:?} does not reach {old_word_end}");
    assert!(d.shapes.iter().any(|s| s.row == Some(0)), "the new row is drawn");
}

#[test]
fn a_letter_typed_into_a_bold_label_that_only_the_regular_text_has_is_named() {
    // "Methods:" is bold; its subset lacks "p", which the regular text has.
    let e = open("abstract-libreoffice.pdf");
    let blocks = e.blocks(0).unwrap();
    let b = find(&blocks, "Methods:");
    let text = b.text.replacen("Methods:", "Methods:p", 1);
    let d = e.session(0, b.index).unwrap().draft(&text, &[], None).unwrap();
    assert!(d.missing.contains('p'), "missing {:?}", d.missing);
    assert!(d.plain.contains('p'), "the regular face shows it: {:?}", d.plain);
    // The stand-in face is not in the opened file: the draft is drawn from
    // its own copy, every row of it.
    for (i, l) in d.lines.iter().enumerate().filter(|(_, l)| !l.text.trim().is_empty()) {
        assert!(d.shapes.iter().any(|s| s.row == Some(i)), "row {i} {:?} drawn", l.text);
    }
}

#[test]
fn a_block_set_smaller_keeps_its_paragraphs_apart() {
    // Shrink to fit sets the whole block in a smaller size: the space
    // between its paragraphs (Background, Methods, Results...) stays, in
    // proportion, rather than closing up.
    let e = open("abstract-libreoffice.pdf");
    let blocks = e.blocks(0).unwrap();
    let b = find(&blocks, "requests were collected for a day");
    let size = b.lines[1].size * 0.8;
    let d = e.session(0, b.index).unwrap().draft(&b.text, &[], Some(size)).unwrap();
    // Baselines of the rows, top down (runs of one row share one).
    let mut ys: Vec<f64> = d.lines.iter().filter(|l| !l.text.trim().is_empty()).map(|l| l.stops[0][1]).collect();
    ys.dedup_by(|a, b| (*a - *b).abs() < 0.5);
    let steps: Vec<f64> = ys.windows(2).map(|w| w[1] - w[0]).collect();
    let least = steps.iter().copied().fold(f64::INFINITY, f64::min);
    assert!(steps.iter().any(|s| *s > least + 1.0), "paragraph gaps kept: {steps:?}");
}

/// A local file's drafts, for looking into a file that cannot be
/// committed (a real book, used where its owner allowed it):
/// HEARTH_TEXT_PROBE=file.pdf HEARTH_TEXT_PROBE_EDITS='page|part|old|new;...'
/// (page 1-based; the block whose text holds part; old replaced by new)
/// prints each draft's rows, whether it is complete and which rows have
/// shapes, and fails when a draft could not be shown.
#[test]
fn local_file_drafts_are_drawable() {
    let (Ok(path), Ok(edits)) = (std::env::var("HEARTH_TEXT_PROBE"), std::env::var("HEARTH_TEXT_PROBE_EDITS")) else { return };
    let e = Editor::open(std::fs::read(&path).unwrap()).unwrap();
    let mut failed = Vec::new();
    for spec in edits.split(';') {
        let f: Vec<&str> = spec.split('|').collect();
        let page = f[0].parse::<usize>().unwrap() - 1;
        let blocks = e.blocks(page).unwrap();
        let b = find(&blocks, f[1]);
        let s = e.session(page, b.index).unwrap();
        let text = b.text.replacen(f[2], f[3], 1);
        let d = s.draft(&text, &[], None).unwrap();
        let drawn: std::collections::BTreeSet<usize> = d.shapes.iter().filter_map(|s| s.row).collect();
        eprintln!("{spec}: block {} complete {} rows {} shaped {:?}", b.index, d.complete, d.lines.len(), drawn);
        for (i, l) in d.lines.iter().enumerate() {
            eprintln!("  {i} {:?} {:?}", l.ink.map(|v| (v * 10.0).round() / 10.0), l.text);
        }
        if !d.complete || d.lines.iter().enumerate().any(|(i, l)| !l.text.trim().is_empty() && !drawn.contains(&i)) {
            failed.push(spec.to_owned());
        }
    }
    assert!(failed.is_empty(), "drafts that cannot be shown: {failed:?}");
}

/// The kind of font resource `name` on page `page`: its subtype and, when
/// embedded, its font file's key (FontFile: Type 1, FontFile2: TrueType,
/// FontFile3: CFF or OpenType), for the survey below.
fn font_kind(e: &Editor, page: usize, name: &str) -> String {
    let doc = e.doc();
    let res = crate::blocks::page_resources(doc, page);
    let Some(font) = res.get(b"Font").and_then(|f| doc.dict(f)).and_then(|f| f.get(name.as_bytes()).and_then(|o| doc.dict(o))) else { return "?".into() };
    let sub = font.get(b"Subtype").map(|o| format!("{:?}", doc.resolve(o))).unwrap_or_default();
    let desc_font = font.get(b"DescendantFonts").and_then(|o| doc.resolve(o).as_array().and_then(|a| a.first().cloned())).and_then(|o| doc.dict(&o));
    let holder = desc_font.as_ref().unwrap_or(&font);
    let file = holder
        .get(b"FontDescriptor")
        .and_then(|d| doc.dict(d))
        .and_then(|d| ["FontFile", "FontFile2", "FontFile3"].into_iter().find(|k| d.get(k.as_bytes()).is_some()).map(str::to_owned))
        .unwrap_or_else(|| "not embedded".into());
    // The subtype as its name ("Name([84, 121, ...])" is the debug form of its bytes).
    let sub = sub.split(|c: char| !c.is_ascii_digit()).filter_map(|n| n.parse::<u8>().ok()).map(char::from).collect::<String>();
    format!("{sub}/{file}")
}

/// A survey over local files (HEARTH_TEXT_SURVEY=dir of PDFs): on each
/// file's first pages (HEARTH_TEXT_SURVEY_PAGES, default 4), every block
/// with a word of four letters or more gets that word's first letter
/// doubled, and the draft is checked as the editor checks it before
/// drawing (complete, every row with shapes). Prints a line per file and
/// font kind, and the drafts that could not be shown.
#[test]
fn survey_drafts_are_drawable() {
    let Ok(dir) = std::env::var("HEARTH_TEXT_SURVEY") else { return };
    let pages: usize = std::env::var("HEARTH_TEXT_SURVEY_PAGES").ok().and_then(|v| v.parse().ok()).unwrap_or(4);
    let mut names: Vec<_> = std::fs::read_dir(&dir).unwrap().filter_map(|e| e.ok()).map(|e| e.path()).filter(|p| p.extension().is_some_and(|x| x == "pdf")).collect();
    names.sort();
    let mut totals: std::collections::BTreeMap<String, (usize, usize)> = Default::default();
    for path in names {
        let Ok(e) = Editor::open(std::fs::read(&path).unwrap()) else { continue };
        let name = path.file_name().unwrap().to_string_lossy().to_string();
        for page in 0..pages {
            let Ok(blocks) = e.blocks(page) else { break };
            for b in blocks.iter().filter(|b| b.refused.is_none() && !b.invisible) {
                let Some(word) = b.text.split_whitespace().find(|w| w.chars().count() >= 4 && w.chars().all(char::is_alphabetic)) else { continue };
                let first = word.chars().next().unwrap();
                let text = b.text.replacen(word, &format!("{first}{word}"), 1);
                let kind = b.lines.first().map(|l| font_kind(&e, page, &l.font)).unwrap_or_default();
                let shown = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| -> Result<(bool, String), String> {
                    let s = e.session(page, b.index)?;
                    let d = s.draft(&text, &[], None)?;
                    let drawn: std::collections::BTreeSet<usize> = d.shapes.iter().filter_map(|s| s.row).collect();
                    let bare: Vec<String> = d.lines.iter().enumerate().filter(|(i, l)| !l.text.trim().is_empty() && !drawn.contains(i)).map(|(_, l)| format!("{:?}", l.text)).collect();
                    Ok((d.complete && bare.is_empty(), format!("complete {} rows without shapes {}", d.complete, bare.join(" "))))
                }));
                let t = totals.entry(kind.clone()).or_default();
                t.0 += 1;
                match shown {
                    Ok(Ok((true, _))) => {}
                    Ok(Ok((false, why))) => {
                        t.1 += 1;
                        eprintln!("NOT SHOWN {name} p{} b{} [{kind}] {:?}: {why}", page + 1, b.index, b.text.chars().take(60).collect::<String>());
                    }
                    Ok(Err(why)) => eprintln!("REFUSED {name} p{} b{} [{kind}]: {why}", page + 1, b.index),
                    Err(_) => eprintln!("PANIC {name} p{} b{} [{kind}]", page + 1, b.index),
                }
            }
        }
    }
    for (kind, (n, bad)) in totals {
        eprintln!("SURVEY {kind}: {n} drafts, {bad} not shown");
    }
}

/// Rows of a draft or a block by baseline: (first x, last x, baseline y),
/// a row's lines (runs) joined.
fn rows_of(lines: &[crate::BlockLine]) -> Vec<(f64, f64, f64)> {
    let mut rows: Vec<(f64, f64, f64)> = Vec::new();
    for l in lines.iter().filter(|l| !l.text.trim().is_empty()) {
        let (x0, x1, y) = (l.stops[0][0], l.stops[l.stops.len() - 1][0], l.stops[0][1]);
        match rows.iter_mut().find(|r| (r.2 - y).abs() < 0.5) {
            Some(r) => *r = (r.0.min(x0), r.1.max(x1), r.2),
            None => rows.push((x0, x1, y)),
        }
    }
    rows.sort_by(|a, b| a.2.total_cmp(&b.2));
    rows
}

#[test]
fn a_paragraph_told_apart_by_its_indent_is_one_block() {
    // A copyright page (a textbook's, 2026-11-26): paragraphs with no space
    // between them, only an indented first row. A two-row paragraph whose
    // second row ends early was split into two blocks, so its second row
    // was not edited with it.
    let e = open("indented-book.pdf");
    let blocks = e.blocks(0).unwrap();
    let two = find(&blocks, "This book and the contributions");
    assert!(two.text.contains("other than as noted"), "the short second row is the paragraph's: {:?}", two.text);
    let long = find(&blocks, "No part of this publication");
    assert!(long.text.contains("permission from the publisher") && !long.text.contains("The right of") && !long.text.contains("This book"), "{:?}", long.text);
    let right = find(&blocks, "The right of the authors");
    assert!(!right.text.contains("No part"), "an indented row starts the next paragraph: {:?}", right.text);
}

#[test]
fn an_indented_paragraph_keeps_its_indent_and_its_column() {
    // The textbook's copyright page: an edited paragraph with an indented
    // first row was taken for centred text and every row re-centred; in its
    // preface, a justified column's rows were all set from the indent and
    // ran past the column. Now: the first row starts where it did, the rows
    // below at the column's edge, none past the column, and the draft is
    // drawn (never "cannot be shown").
    let e = open("indented-book.pdf");
    let blocks = e.blocks(0).unwrap();
    for (part, from, to, justified) in [("No part of this publication", "including", "incl", false), ("We would like to thank", "ideas", "thoughts", true)] {
        let b = find(&blocks, part);
        let before = rows_of(&b.lines);
        let text = b.text.replacen(from, to, 1);
        let d = e.session(0, b.index).unwrap().draft(&text, &[], None).unwrap();
        let after = rows_of(&d.lines);
        assert!(d.complete, "{part}: the draft matches its text");
        let drawn: std::collections::BTreeSet<usize> = d.shapes.iter().filter_map(|s| s.row).collect();
        assert!(d.lines.iter().enumerate().all(|(i, l)| l.text.trim().is_empty() || drawn.contains(&i)), "{part}: every row is drawn");
        let edge = before.iter().map(|r| r.1).fold(f64::MIN, f64::max);
        assert!((after[0].0 - before[0].0).abs() < 0.05, "{part}: the first row starts where it did: {before:?} -> {after:?}");
        for r in &after[1..] {
            assert!((r.0 - before[1].0).abs() < 0.05, "{part}: a row below starts at the column's edge: {before:?} -> {after:?}");
        }
        for r in &after {
            assert!(r.1 <= edge + 0.5, "{part}: no row past the column ({edge}): {after:?}");
        }
        // Justification is not asserted: on this ghostscript column (font size 1 scaled by the
        // text matrix) the rewrite leaves the rows ragged, while on the textbook's preface it
        // keeps them justified (HEARTH_TEXT_PROBE; todo.md). Maintainer, 2026-11-26: changed
        // justification is acceptable.
        let _ = justified;
        // And saving writes the same rows.
        let saved = commit(&e, 0, b.index, &text, false);
        let s = find(&saved, &part[..12]);
        assert_eq!(rows_of(&s.lines).len(), after.len(), "{part}: saved as drafted");
    }
}


/// A certificate (Maintainer, 2026-11-27): a centred name grown longer wraps
/// in its own box but stays one row, centred where it was, in a box
/// widened both ways (the editor's Frame, as the save sends).
#[test]
fn a_centred_name_stays_one_row_in_a_wider_box() {
    let e = open("certificate.pdf");
    let blocks = e.blocks(0).unwrap();
    let name = find(&blocks, "Chi Ogunleye");
    let s = e.session(0, name.index).unwrap();
    let longer = "Chimamanda Ikenna Ogunleye";
    let rows = |d: &crate::Draft| {
        let mut ys: Vec<i64> = d.lines.iter().map(|l| (l.stops[0][1] * 10.0).round() as i64).collect();
        ys.dedup();
        ys.len()
    };
    let wrapped = s.draft(longer, &[], None).unwrap();
    assert!(rows(&wrapped) > 1, "in its own box the longer name wraps");
    let (x0, x1) = (name.rect[0], name.rect[2]);
    let width = 400.0;
    let frame = crate::Frame { width, dx: (x0 + x1) / 2.0 - width / 2.0 - x0, align: Some(pdfcraft_edit::added::Align::Center) };
    let one = s.draft_in(longer, &[], None, Some(&frame)).unwrap();
    assert_eq!(rows(&one), 1, "in the widened box it is one row");
    // Centred by the letters' advances (their ink is off the middle by
    // each string's own side bearings): the middle of the caret stops.
    let span = |stops: &[[f64; 2]]| (stops.first().unwrap()[0] + stops.last().unwrap()[0]) / 2.0;
    let (was, now) = (span(&name.lines[0].stops), span(&one.lines[0].stops));
    assert!((now - was).abs() < 0.5, "still centred where it was: {now} (was {was})");
}
