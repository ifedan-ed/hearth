//! A recognised page as the helper answers it: lines in reading order,
//! each a list of words with a box and a confidence.
//!
//! The models find text lines (regions), not words. A region's box is a
//! quadrilateral that follows the line, tilted with it on a photographed
//! page, so a word's box is cut from its line's along the line: each word
//! takes the share of the line's length its letters take, a letter's
//! width estimated from its kind (an "i" is narrower than an "m"). A text
//! layer laid from these boxes selects word by word and follows a tilted
//! line, which upright boxes could not.
//!
//! Regions on one row of the reading order (oar-ocr's column-aware rows)
//! join one line, left to right as the order gives them.

use serde::Serialize;

/// One word: its text, its box as four corners (top left, top right,
/// bottom right, bottom left, in pixels of the picture read, x right and
/// y down), and its line's confidence (0 to 1).
#[derive(Serialize, Debug, Clone, PartialEq)]
pub struct Word {
    pub text: String,
    pub quad: [f32; 8],
    pub conf: f32,
}

/// One line of the reading order.
#[derive(Serialize, Debug, Clone, PartialEq, Default)]
pub struct Line {
    pub words: Vec<Word>,
}

/// A region as the page is assembled from it: its text, its corners and
/// its confidence, and the row of the reading order it is on.
pub struct Region<'a> {
    pub text: &'a str,
    pub corners: Vec<[f32; 2]>,
    pub conf: f32,
    pub row: usize,
}

/// lines puts regions, in reading order, into lines of words.
pub fn lines(regions: &[Region]) -> Vec<Line> {
    let mut out: Vec<Line> = Vec::new();
    let mut last_row = None;
    for r in regions {
        let words = words(r);
        if words.is_empty() {
            continue;
        }
        match out.last_mut() {
            Some(line) if last_row == Some(r.row) => line.words.extend(words),
            _ => out.push(Line { words }),
        }
        last_row = Some(r.row);
    }
    out
}

/// The four corners of a region in the order the protocol gives them. A
/// detector's box has four (top left first, clockwise); any other
/// polygon is replaced by its upright bounds, so every word still gets a
/// box that holds it.
fn corners(c: &[[f32; 2]]) -> Option<[[f32; 2]; 4]> {
    if c.iter().flatten().any(|v| !v.is_finite()) || c.is_empty() {
        return None;
    }
    if let [a, b, d, e] = c {
        return Some([*a, *b, *d, *e]);
    }
    let (mut x0, mut y0, mut x1, mut y1) = (f32::INFINITY, f32::INFINITY, f32::NEG_INFINITY, f32::NEG_INFINITY);
    for p in c {
        x0 = x0.min(p[0]);
        y0 = y0.min(p[1]);
        x1 = x1.max(p[0]);
        y1 = y1.max(p[1]);
    }
    Some([[x0, y0], [x1, y0], [x1, y1], [x0, y1]])
}

/// How wide a letter is, in an average letter's widths: enough to place
/// word boundaries near where they are in proportional type.
fn advance(c: char) -> f32 {
    match c {
        ' ' => 0.55,
        'i' | 'j' | 'l' | 'I' | '.' | ',' | ':' | ';' | '\'' | '!' | '|' | '`' => 0.45,
        'f' | 't' | 'r' | '(' | ')' | '[' | ']' | '-' | '"' | '1' => 0.65,
        'm' | 'w' | 'M' | 'W' | '@' => 1.45,
        c if c.is_uppercase() => 1.2,
        _ => 1.0,
    }
}

/// words cuts a region's line into its words along the line.
fn words(r: &Region) -> Vec<Word> {
    let text = r.text.trim();
    let Some([tl, tr, br, bl]) = corners(&r.corners) else { return Vec::new() };
    if text.is_empty() {
        return Vec::new();
    }
    let total: f32 = text.chars().map(advance).sum();
    // A point a fraction f along the top and the bottom edge.
    let along = |a: [f32; 2], b: [f32; 2], f: f32| [a[0] + (b[0] - a[0]) * f, a[1] + (b[1] - a[1]) * f];
    let mut out = Vec::new();
    let mut at = 0.0f32;
    let mut start: Option<(f32, String)> = None;
    for c in text.chars() {
        let w = advance(c);
        if c.is_whitespace() {
            if let Some((s, t)) = start.take() {
                out.push((s, at, t));
            }
        } else {
            match &mut start {
                Some((_, t)) => t.push(c),
                None => start = Some((at, c.to_string())),
            }
        }
        at += w;
    }
    if let Some((s, t)) = start {
        out.push((s, at, t));
    }
    out.into_iter()
        .map(|(s, e, t)| {
            let (f0, f1) = (s / total, e / total);
            let (a, b) = (along(tl, tr, f0), along(tl, tr, f1));
            let (c, d) = (along(bl, br, f1), along(bl, br, f0));
            Word { text: t, quad: [a[0], a[1], b[0], b[1], c[0], c[1], d[0], d[1]], conf: r.conf }
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn region(text: &str, corners: Vec<[f32; 2]>, row: usize) -> Region<'_> {
        Region { text, corners, conf: 0.9, row }
    }

    #[test]
    fn a_line_is_cut_into_its_words_along_the_line() {
        let r = region("two words", vec![[0.0, 0.0], [90.0, 0.0], [90.0, 10.0], [0.0, 10.0]], 0);
        let ls = lines(&[r]);
        assert_eq!(ls.len(), 1);
        let ws = &ls[0].words;
        assert_eq!(ws.iter().map(|w| w.text.as_str()).collect::<Vec<_>>(), ["two", "words"]);
        // The first word starts at the line's start, the last ends at its end,
        // and the space between them is a gap, not part of either.
        assert_eq!(ws[0].quad[0], 0.0);
        assert!((ws[1].quad[2] - 90.0).abs() < 1e-3);
        assert!(ws[0].quad[2] < ws[1].quad[0]);
    }

    #[test]
    fn a_tilted_line_gives_tilted_words() {
        // A line rising to the right: every word box rises with it.
        let r = region("ab cd", vec![[0.0, 20.0], [100.0, 0.0], [102.0, 10.0], [2.0, 30.0]], 0);
        let ws = &lines(&[r])[0].words;
        for w in ws {
            assert!(w.quad[3] < w.quad[1], "the top edge rises: {:?}", w.quad);
        }
    }

    #[test]
    fn regions_on_one_row_join_one_line_and_rows_make_lines() {
        let a = region("left", vec![[0.0, 0.0], [40.0, 0.0], [40.0, 10.0], [0.0, 10.0]], 0);
        let b = region("right", vec![[60.0, 0.0], [100.0, 0.0], [100.0, 10.0], [60.0, 10.0]], 0);
        let c = region("next", vec![[0.0, 20.0], [40.0, 20.0], [40.0, 30.0], [0.0, 30.0]], 1);
        let ls = lines(&[a, b, c]);
        assert_eq!(ls.len(), 2);
        assert_eq!(ls[0].words.len(), 2);
        assert_eq!(ls[1].words[0].text, "next");
    }

    #[test]
    fn empty_text_and_broken_boxes_are_left_out() {
        let blank = region("  ", vec![[0.0, 0.0], [1.0, 0.0], [1.0, 1.0], [0.0, 1.0]], 0);
        let nan = region("x", vec![[f32::NAN, 0.0], [1.0, 0.0], [1.0, 1.0], [0.0, 1.0]], 1);
        assert!(lines(&[blank, nan]).is_empty());
    }

    #[test]
    fn a_polygon_that_is_not_four_corners_gets_its_bounds() {
        let r = region("x", vec![[0.0, 0.0], [5.0, -1.0], [10.0, 0.0], [10.0, 8.0], [0.0, 8.0]], 0);
        let w = &lines(&[r])[0].words[0];
        assert_eq!(w.quad, [0.0, -1.0, 10.0, -1.0, 10.0, 8.0, 0.0, 8.0]);
    }
}
