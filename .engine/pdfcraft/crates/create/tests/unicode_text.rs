//! A new PDF from text in every script the installed faces cover: Yoruba with tones, Arabic with
//! dots and hamza (set from the right margin), Hebrew, Devanagari, Chinese (wrapped between
//! characters, as it has no spaces), emoji. Before, Arabic and Chinese were refused and every
//! other non-Western text embedded the whole of Inter. A test binary of its own, as it installs
//! the faces for the whole process; they come from `PDFCRAFT_TEST_FONTS` (Hearth's typst/fonts),
//! and without it every test here says it is skipped.

use std::sync::{Arc, Once};

use pdfcraft_cos::{Document, Object, SaveOptions, write_full};
use pdfcraft_create::{LETTER, from_text};

fn faces() -> bool {
    static ONCE: Once = Once::new();
    let Some(dir) = std::env::var_os("PDFCRAFT_TEST_FONTS") else {
        eprintln!("skipping: set PDFCRAFT_TEST_FONTS to a folder with Inter and the Noto faces");
        return false;
    };
    ONCE.call_once(|| {
        let dir = std::path::PathBuf::from(dir);
        let files = [
            "Inter-Regular.ttf",
            "IBMPlexSansArabic-Regular.ttf",
            "NotoSansArabic-Regular.ttf",
            "NotoSansHebrew-Regular.ttf",
            "NotoSansDevanagari-Regular.ttf",
            "NotoSansCJKsc-Regular.otf",
            "NotoEmoji.ttf",
        ];
        assert!(pdfcraft_fonts::unicode_text::install(pdfcraft_fonts::unicode_text::FaceSet::from_paths(files.iter().map(|f| dir.join(f)))));
    });
    true
}

/// Each page's decoded content.
fn contents(doc: &Document) -> Vec<String> {
    let root = doc.root().unwrap();
    let tree = doc.get(root).as_dict().unwrap().reference(b"Pages").unwrap();
    let kids = doc.get(tree).as_dict().unwrap().get(b"Kids").unwrap().as_array().cloned().unwrap();
    kids.iter()
        .map(|k| {
            let page = doc.resolve(k).as_dict().cloned().unwrap();
            let Object::Stream(s) = &*doc.resolve(page.get(b"Contents").unwrap()) else { panic!() };
            String::from_utf8_lossy(&s.decoded().unwrap()).into_owned()
        })
        .collect()
}

/// The x of each text matrix, row by row.
fn starts(content: &str) -> Vec<f64> {
    content.lines().filter(|l| l.ends_with(" Tm")).map(|l| l.split(' ').nth(4).unwrap().parse().unwrap()).collect()
}

#[test]
fn every_script_is_set_from_the_faces_as_subsets() {
    if !faces() {
        return;
    }
    let text = "Ẹ kú àbọ̀, Adéṣọlá Ọlọ́rùn ẹ́\nعلي أحمد محمد يوسف شريف\nשלום עולם\nनमस्ते किरण\n王芳 合同 签名\nDone 😀 👍🏽\nلاغوس 2026 رقم 15";
    let doc = from_text("Àkọsílẹ̀", text, LETTER, 12.0).unwrap();
    let bytes = write_full(&doc, &SaveOptions::default()).unwrap();
    // Seven faces' subsets: kilobytes, never a whole face (Noto Sans CJK alone is 16 MB).
    assert!(bytes.len() < 250_000, "{} bytes", bytes.len());
    let doc = Document::open(Arc::new(bytes)).unwrap();
    let fonts: Vec<String> = doc
        .scan_objects()
        .filter_map(|(_, o)| {
            o.as_dict()
                .filter(|d| d.name(b"Subtype") == Some(&b"Type0"[..]))
                .and_then(|d| d.name(b"BaseFont").map(|b| String::from_utf8_lossy(b).into_owned()))
        })
        .collect();
    for face in [
        "Inter-Regular",
        "IBMPlexSansArabic-Regular",
        "NotoSansHebrew-Regular",
        "NotoSansDevanagari-Regular",
        "NotoSansCJKsc-Regular",
        "NotoEmoji-Regular",
    ] {
        assert!(fonts.iter().any(|f| f.ends_with(&format!("+{face}"))), "{face}: {fonts:?}");
    }
    let c = &contents(&doc)[0];
    assert!(!c.contains('?'), "{c}");
    // Left-to-right rows start at the margin; the Arabic and Hebrew ones end at the right margin.
    let xs = starts(c);
    assert_eq!(xs.len(), 7, "{c}");
    assert_eq!(xs[0], 72.0);
    assert!(xs[1] > 300.0 && xs[2] > 300.0 && xs[6] > 300.0, "{xs:?}");
    assert_eq!((xs[3], xs[4], xs[5]), (72.0, 72.0, 72.0));
}

#[test]
fn chinese_wraps_between_characters_and_shares_its_font_across_pages() {
    if !faces() {
        return;
    }
    let text = "合同签名，双方同意以下条款。".repeat(400);
    let doc = from_text("合同", &text, LETTER, 12.0).unwrap();
    let doc = Document::open(Arc::new(write_full(&doc, &SaveOptions::default()).unwrap())).unwrap();
    let pages = contents(&doc);
    assert!(pages.len() >= 2, "{} pages", pages.len());
    let rows: usize = pages.iter().map(|c| starts(c).len()).sum();
    // 5,600 characters of 12 points in 468-point rows: about 39 a row.
    assert!(rows > 100, "{rows} rows");
    let programs =
        doc.scan_objects().filter(|(_, o)| matches!(o.as_ref(), Object::Stream(s) if s.dict.name(b"Subtype") == Some(&b"CIDFontType0C"[..]))).count();
    assert_eq!(programs, 1, "one CJK subset for every page");
}

#[test]
fn text_no_face_has_is_refused_with_its_line() {
    if !faces() {
        return;
    }
    let err = from_text("t", "Ọlá\nสวัสดี", LETTER, 12.0).unwrap_err().to_string();
    assert!(err.contains("(line 2)") && err.contains("U+0E2A") && err.contains("fonts set up for other scripts"), "{err}");
}
