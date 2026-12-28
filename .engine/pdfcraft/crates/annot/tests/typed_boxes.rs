//! Text boxes a browser's editor (pdf.js) stored without an appearance, because Helvetica has no
//! letters for their text, drawn from the installed faces (pdfcraft_fonts::unicode_text). A test
//! binary of its own, as it installs the faces for the whole process; they come from
//! `PDFCRAFT_TEST_FONTS` (Hearth's typst/fonts), and without it the test says it is skipped.

use std::sync::Arc;

use pdfcraft_annot::{draw_undrawn_text_boxes, page_refs, undrawn_text_boxes};
use pdfcraft_cos::{Document, Object};

/// A page with one annotation per entry (its keys).
fn page(annotations: &[String]) -> Document {
    let kids: Vec<String> = (0..annotations.len()).map(|i| format!("{} 0 R", 4 + i)).collect();
    let mut objs = vec![
        "<< /Type /Catalog /Pages 2 0 R >>".to_string(),
        "<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 600 800] >>".to_string(),
        format!("<< /Type /Page /Parent 2 0 R /Annots [{}] >>", kids.join(" ")),
    ];
    objs.extend(annotations.iter().map(|a| format!("<< /Type /Annot /Subtype /FreeText /F 4 {a} >>")));
    let mut out = b"%PDF-1.7\n".to_vec();
    let mut offsets = Vec::new();
    for (i, o) in objs.iter().enumerate() {
        offsets.push(out.len());
        out.extend_from_slice(format!("{} 0 obj\n{o}\nendobj\n", i + 1).as_bytes());
    }
    let xref = out.len();
    out.extend_from_slice(format!("xref\n0 {}\n0000000000 65535 f \n", objs.len() + 1).as_bytes());
    for o in offsets {
        out.extend_from_slice(format!("{o:010} 00000 n \n").as_bytes());
    }
    out.extend_from_slice(format!("trailer\n<< /Size {} /Root 1 0 R >>\nstartxref\n{xref}\n%%EOF\n", objs.len() + 1).as_bytes());
    Document::open(Arc::new(out)).unwrap()
}

fn hex(s: &str) -> String {
    s.encode_utf16().map(|u| format!("{u:04X}")).collect()
}

/// A box as pdf.js writes it.
fn typed(text: &str, turn: i64) -> String {
    format!("/Rect [100 600 300 640] /DA (/Helv 10 Tf 1 0 0 rg) /Contents <FEFF{}> /Border [0 0 0] /Rotate {turn}", hex(text))
}

/// The appearance's operators and how many fonts it has, or `None` without one.
fn drawn(doc: &Document, i: usize) -> Option<(String, usize)> {
    let page = doc.get(*page_refs(doc).unwrap().first().unwrap());
    let r = page.as_dict().unwrap().get(b"Annots").unwrap().as_array().unwrap()[i].as_ref().unwrap();
    let d = doc.get(r);
    let ap = d.as_dict().unwrap().get(b"AP")?;
    let n = doc.resolve(ap).as_dict().unwrap().get(b"N").cloned().unwrap();
    let Object::Stream(s) = &*doc.resolve(&n) else { panic!("no stream") };
    let fonts = s.dict.get(b"Resources").unwrap().as_dict().unwrap().get(b"Font").unwrap().as_dict().unwrap().iter().count();
    Some((String::from_utf8_lossy(&s.decoded_within(1 << 20).unwrap()).into_owned(), fonts))
}

#[test]
fn boxes_a_browser_left_undrawn_are_drawn_with_embedded_fonts() {
    let Some(dir) = std::env::var_os("PDFCRAFT_TEST_FONTS") else {
        eprintln!("skipping: set PDFCRAFT_TEST_FONTS to a folder with Inter and the Noto faces");
        return;
    };
    let dir = std::path::PathBuf::from(dir);
    let files = ["Inter-Regular.ttf", "NotoSansArabic-Regular.ttf", "NotoSansCJKsc-Regular.otf"];
    assert!(pdfcraft_fonts::unicode_text::install(pdfcraft_fonts::unicode_text::FaceSet::from_paths(files.iter().map(|f| dir.join(f)))));

    let mut doc = page(&[
        typed("Check ✓ 日本 Привет ك é\nsecond ক", 0),
        typed("plain é", 0),
        typed("日本", 90),
        // Another program's box: its own look is not guessed at.
        format!("/Rect [100 500 300 540] /DA (/Helv 10 Tf 0 g) /Contents <FEFF{}>", hex("日本")),
    ]);
    assert_eq!(undrawn_text_boxes(&doc).len(), 2);
    assert_eq!(draw_undrawn_text_boxes(&mut doc).unwrap(), 2);
    let (ops, fonts) = drawn(&doc, 0).unwrap();
    assert_eq!(fonts, 3, "Inter, Arabic and CJK");
    // The first row's baseline a size below the top, the second 1.35 sizes lower, at the size and
    // colour chosen, as pdf.js draws the boxes it can.
    for want in ["1 0 0 rg", " 10 Tf", "100 630 Tm", "100 616.5 Tm"] {
        assert!(ops.contains(want), "{want} not in {ops}");
    }
    assert!(drawn(&doc, 1).is_none() && drawn(&doc, 3).is_none());
    assert!(drawn(&doc, 2).unwrap().0.contains("0 1 -1 0 0 0 cm"));
    assert_eq!(undrawn_text_boxes(&doc).len(), 0);
}
