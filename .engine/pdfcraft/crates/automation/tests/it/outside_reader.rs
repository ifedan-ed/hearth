//! A reader outside the engine (Hearth's text recognition helper): `ocr_render` hands it the
//! page's picture, `ocr_add_words` lays what it found as the invisible text layer. No OCR
//! models are needed here; the "reader" is the test, which knows where it drew the words.

use std::path::{Path, PathBuf};

use pdfcraft_automation::{Automation, Content};
use serde_json::{Value, json};

fn ok(a: &mut Automation, tool: &str, args: Value) -> Value {
    match a.call(tool, &args) {
        Ok(c) => c.into_iter().find_map(|c| if let Content::Json(v) = c { Some(v) } else { None }).expect("a JSON part"),
        Err(e) => panic!("{tool} {args}: {e}"),
    }
}

fn text_of(a: &mut Automation, doc: u64) -> String {
    ok(a, "text_extract", json!({ "doc": doc }))["pages"][0]["text"].as_str().unwrap().to_string()
}

/// A folder with a scan: a page of text drawn as a picture (so it has no text of its own), and
/// the text page it was drawn from. Returns (folder, automation, scan, text page).
fn setup(test: &str) -> (PathBuf, Automation, u64, u64) {
    let dir = std::env::temp_dir().join(format!("pdfcraft-outside-reader-{test}-{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&dir);
    std::fs::create_dir_all(&dir).unwrap();
    let mut a = Automation::new().with_root(&dir).unwrap();
    let page = ok(&mut a, "doc_create", json!({ "from": "text", "text": "Words drawn on a page" }))["doc"].as_u64().unwrap();
    ok(&mut a, "doc_export_images", json!({ "doc": page, "folder": "scan", "dpi": 100, "pages": [1] }));
    let png = first_file(&dir.join("scan"));
    let scan = ok(&mut a, "doc_create", json!({ "from": "images", "paths": [png.to_string_lossy()] }))["doc"].as_u64().unwrap();
    (dir, a, scan, page)
}

fn first_file(dir: &Path) -> PathBuf {
    std::fs::read_dir(dir).unwrap().next().unwrap().unwrap().path()
}

/// The picture: (width, height) and the PNG's own size agree.
fn render(a: &mut Automation, doc: u64, force: bool) -> Result<(u32, u32), String> {
    let out = a.call("ocr_render", &json!({ "doc": doc, "page": 1, "force_ocr": force })).unwrap();
    let meta = out.iter().find_map(|c| if let Content::Json(v) = c { Some(v.clone()) } else { None }).unwrap();
    if let Some(why) = meta["skipped"].as_str() {
        return Err(why.to_string());
    }
    let Some(Content::Png { width, height, data }) = out.first() else { panic!("no picture: {out:?}") };
    assert!(data.starts_with(b"\x89PNG"));
    assert_eq!((meta["width"].as_u64().unwrap(), meta["height"].as_u64().unwrap()), (u64::from(*width), u64::from(*height)));
    assert!(meta["pixels_per_point"].as_f64().unwrap() > 0.0);
    Ok((*width, *height))
}

fn word(text: &str, x: f32, y: f32, w: f32, h: f32) -> Value {
    json!({ "text": text, "quad": [x, y, x + w, y, x + w, y + h, x, y + h], "conf": 0.9 })
}

#[test]
fn words_read_outside_become_the_pages_text_and_undo_as_one_step() {
    let (dir, mut a, scan, _) = setup("lay");
    let (w, h) = render(&mut a, scan, false).unwrap();
    assert_eq!(text_of(&mut a, scan).trim(), "");
    let words = [word("Hello", 20.0, 20.0, 60.0, 14.0), word("there", 90.0, 20.0, 55.0, 14.0)];
    let r = ok(
        &mut a,
        "ocr_add_words",
        json!({ "doc": scan, "source": "test", "pages": [{ "page": 1, "width": w, "height": h, "lines": [{ "words": words }] }] }),
    );
    assert_eq!(r["words"], 2, "{r}");
    assert_eq!(r["pages"][0]["words"], 2);
    let t = text_of(&mut a, scan);
    assert!(t.contains("Hello") && t.contains("there"), "{t:?}");
    assert!(t.find("Hello") < t.find("there"), "reading order kept: {t:?}");
    ok(&mut a, "edit_undo", json!({ "doc": scan }));
    assert_eq!(text_of(&mut a, scan).trim(), "");
    let _ = std::fs::remove_dir_all(dir);
}

#[test]
fn a_tilted_word_is_laid_along_its_line() {
    let (dir, mut a, scan, _) = setup("tilt");
    let (w, h) = render(&mut a, scan, false).unwrap();
    // A word rising 20 degrees to the right.
    let (c, s) = (20f32.to_radians().cos(), 20f32.to_radians().sin());
    let (x, y, len, hh) = (40.0, 120.0, 80.0, 14.0);
    let quad = [x + hh * s, y - hh * c, x + len * c + hh * s, y - len * s - hh * c, x + len * c, y - len * s, x, y];
    let r = ok(
        &mut a,
        "ocr_add_words",
        json!({ "doc": scan, "pages": [{ "page": 1, "width": w, "height": h, "lines": [{ "words": [{ "text": "Tilted", "quad": quad }] }] }] }),
    );
    assert_eq!(r["words"], 1, "{r}");
    assert!(text_of(&mut a, scan).contains("Tilted"));
    let _ = std::fs::remove_dir_all(dir);
}

#[test]
fn a_page_with_its_own_text_is_skipped_unless_forced_and_its_words_are_not_added_twice() {
    let (dir, mut a, _, page) = setup("own");
    let why = render(&mut a, page, false).unwrap_err();
    assert!(why.contains("text"), "{why}");
    let (w, h) = render(&mut a, page, true).unwrap();
    // Read again over the whole page: every word sits on the page's own text.
    let found = ok(&mut a, "text_find", json!({ "doc": page, "query": "Words" }));
    let r: Vec<f32> = found["matches"][0]["rects"][0].as_array().expect("a match's box").iter().map(|v| v.as_f64().unwrap() as f32).collect();
    let info = ok(&mut a, "doc_info", json!({ "doc": page }));
    let k = w as f32 / info["pages"][0]["width"].as_f64().unwrap() as f32;
    let over = word("Words", r[0] * k, r[1] * k, (r[2] - r[0]) * k, (r[3] - r[1]) * k);
    let res = ok(&mut a, "ocr_add_words", json!({ "doc": page, "pages": [{ "page": 1, "width": w, "height": h, "lines": [{ "words": [over] }] }] }));
    assert_eq!(res["words"], 0, "{res}");
    assert_eq!(res["pages"][0]["already_on_page"], 1, "{res}");
    let _ = std::fs::remove_dir_all(dir);
}

#[test]
fn bad_input_is_refused_and_changes_nothing() {
    let (dir, mut a, scan, _) = setup("bad");
    let (w, h) = render(&mut a, scan, false).unwrap();
    let good = word("x", 1.0, 1.0, 10.0, 10.0);
    for (what, pages) in [
        ("a picture of another shape", json!([{ "page": 1, "width": w * 2, "height": h, "lines": [{ "words": [good.clone()] }] }])),
        ("a page twice", json!([{ "page": 1, "width": w, "height": h, "lines": [] }, { "page": 1, "width": w, "height": h, "lines": [] }])),
        ("a page past the end", json!([{ "page": 2, "width": w, "height": h, "lines": [] }])),
        (
            "a quad of seven numbers",
            json!([{ "page": 1, "width": w, "height": h, "lines": [{ "words": [{ "text": "x", "quad": [0, 0, 1, 0, 1, 1, 0] }] }] }]),
        ),
        (
            "an unknown key",
            json!([{ "page": 1, "width": w, "height": h, "lines": [{ "words": [{ "text": "x", "quad": [0, 0, 1, 0, 1, 1, 0, 1], "font": "Arial" }] }] }]),
        ),
        ("words without lines", json!([{ "page": 1, "width": w, "height": h, "words": [good.clone()] }])),
        ("a line that is a list", json!([{ "page": 1, "width": w, "height": h, "lines": [[good.clone()]] }])),
        ("a line with another key", json!([{ "page": 1, "width": w, "height": h, "lines": [{ "words": [good.clone()], "dir": "rtl" }] }])),
    ] {
        assert!(a.call("ocr_add_words", &json!({ "doc": scan, "pages": pages })).is_err(), "{what}");
        assert_eq!(text_of(&mut a, scan).trim(), "", "{what}");
    }
    // A word with no width is dropped, not drawn.
    let flat = json!({ "text": "flat", "quad": [5, 5, 5, 5, 5, 9, 5, 9] });
    let r = ok(&mut a, "ocr_add_words", json!({ "doc": scan, "pages": [{ "page": 1, "width": w, "height": h, "lines": [{ "words": [flat] }] }] }));
    assert_eq!(r["words"], 0);
    let _ = std::fs::remove_dir_all(dir);
}

/// The page's glyphs as the engine's own text reader finds them in the content: text and box
/// (points, top-left origin). No space is made up from a gap here, so a space is one written.
fn glyphs(a: &Automation, doc: u64) -> Vec<(String, [f32; 4])> {
    let bytes = a.session().get(pdfcraft_engine::DocId(doc)).unwrap().bytes.clone();
    let out = pdfcraft_render::PageRenderer::new(bytes, Default::default()).render(pdfcraft_render::RenderRequest {
        page: 0,
        kind: pdfcraft_render::RequestKind::Text,
        scale: 1.0,
        ..Default::default()
    });
    out.text.expect("the page's text").glyphs.iter().map(|g| (g.text.clone(), g.rect)).collect()
}

#[test]
fn a_space_is_laid_across_each_gap_of_a_line_and_lines_keep_their_order() {
    let (dir, mut a, scan, _) = setup("spaces");
    let (w, h) = render(&mut a, scan, false).unwrap();
    let k = w as f32 / ok(&mut a, "doc_info", json!({ "doc": scan }))["pages"][0]["width"].as_f64().unwrap() as f32;
    // Two columns whose lines share baselines: the reader gives the left column's lines,
    // then the right column's. Each pair of words has a 10 px gap.
    let line = |x: f32, y: f32, a: &str, b: &str| json!({ "words": [word(a, x, y, 40.0, 14.0), word(b, x + 50.0, y, 40.0, 14.0)] });
    let lines = [
        line(10.0, 20.0, "Lefta", "one"),
        line(10.0, 40.0, "Leftb", "two"),
        line(150.0, 20.0, "Righta", "three"),
        line(150.0, 40.0, "Rightb", "four"),
    ];
    let r = ok(&mut a, "ocr_add_words", json!({ "doc": scan, "source": "test", "pages": [{ "page": 1, "width": w, "height": h, "lines": lines }] }));
    // Spaces are not words.
    assert_eq!(r["words"], 8, "{r}");
    assert_eq!(r["pages"][0]["words"], 8, "{r}");
    let g = glyphs(&a, scan);
    let spaces: Vec<[f32; 4]> = g.iter().filter(|(t, _)| t == " ").map(|(_, b)| *b).collect();
    // One space in each line, none after a line's last word.
    assert_eq!(spaces.len(), 4, "{g:?}");
    for (x, y) in [(10.0, 20.0), (10.0, 40.0), (150.0, 20.0), (150.0, 40.0)] {
        // The gap runs from the first word's end (x + 40) to the second's start (x + 50).
        let (x0, x1, top, bottom) = ((x + 40.0) / k, (x + 50.0) / k, y / k, (y + 14.0) / k);
        assert!(
            spaces.iter().any(|b| (b[0] - x0).abs() < 0.6 && (b[2] - x1).abs() < 0.6 && b[1] < bottom && b[3] > top),
            "a space from {x0} to {x1} on the line at {top}: {spaces:?}"
        );
    }
    // The words read in the reader's order, spaced within lines: the left column first.
    let text: String = g.iter().map(|(t, _)| t.as_str()).collect();
    let at = |s: &str| text.find(s).unwrap_or_else(|| panic!("{s:?} in {text:?}"));
    assert!(at("Lefta one") < at("Leftb two") && at("Leftb two") < at("Righta three") && at("Righta three") < at("Rightb four"), "{text:?}");
    // The page's text from the engine's extractor has the words apart too.
    let t = text_of(&mut a, scan);
    assert!(t.contains("Lefta one") && t.contains("Rightb four"), "{t:?}");
    let _ = std::fs::remove_dir_all(dir);
}

#[test]
fn words_that_touch_still_get_their_space_and_a_word_left_out_does_not_join_its_neighbours() {
    let (dir, mut a, scan, _) = setup("touch");
    let (w, h) = render(&mut a, scan, false).unwrap();
    let k = w as f32 / ok(&mut a, "doc_info", json!({ "doc": scan }))["pages"][0]["width"].as_f64().unwrap() as f32;
    // "ab" overlaps "cd" by 2 px: its space is a sliver from where "ab" ends. "ef" has no box
    // and is dropped; "cd" and "gh" still get the space between them.
    let flat = json!({ "text": "ef", "quad": [5, 5, 5, 5, 5, 9, 5, 9] });
    let words = json!([word("ab", 10.0, 20.0, 30.0, 14.0), word("cd", 38.0, 20.0, 30.0, 14.0), flat, word("gh", 80.0, 20.0, 30.0, 14.0)]);
    let r = ok(&mut a, "ocr_add_words", json!({ "doc": scan, "pages": [{ "page": 1, "width": w, "height": h, "lines": [{ "words": words }] }] }));
    assert_eq!(r["words"], 3, "{r}");
    let g = glyphs(&a, scan);
    let mut spaces: Vec<[f32; 4]> = g.iter().filter(|(t, _)| t == " ").map(|(_, b)| *b).collect();
    spaces.sort_by(|a, b| a[0].total_cmp(&b[0]));
    assert_eq!(spaces.len(), 2, "{g:?}");
    // The sliver: from the end of "ab" (40 px), a tenth of the line's height (1.4 px) wide.
    assert!((spaces[0][0] - 40.0 / k).abs() < 0.3 && (spaces[0][2] - 41.4 / k).abs() < 0.3, "{spaces:?}");
    // The gap from "cd" (ends at 68 px) to "gh" (starts at 80 px).
    assert!((spaces[1][0] - 68.0 / k).abs() < 0.3 && (spaces[1][2] - 80.0 / k).abs() < 0.3, "{spaces:?}");
    let _ = std::fs::remove_dir_all(dir);
}

#[test]
fn the_words_of_a_line_are_set_at_the_lines_size_whatever_their_letters() {
    let (dir, mut a, scan, _) = setup("size");
    let (w, h) = render(&mut a, scan, false).unwrap();
    // The reader gives each word its line's box: "The" (capitals) and "same" (x-height only)
    // are set at one size, the line's, not each at its own ink's ("same" would be nearly
    // twice as large, and extractors that weigh gaps by the font size join the words).
    let words = json!([word("The", 10.0, 20.0, 30.0, 14.0), word("same", 44.0, 20.0, 40.0, 14.0)]);
    ok(&mut a, "ocr_add_words", json!({ "doc": scan, "pages": [{ "page": 1, "width": w, "height": h, "lines": [{ "words": words }] }] }));
    let g = glyphs(&a, scan);
    let height = |c: &str| g.iter().find(|(t, _)| t == c).map(|(_, b)| b[3] - b[1]).unwrap_or_else(|| panic!("{c} in {g:?}"));
    assert!((height("T") - height("s")).abs() < 0.01 * height("T"), "T {} s {}", height("T"), height("s"));
    let _ = std::fs::remove_dir_all(dir);
}
