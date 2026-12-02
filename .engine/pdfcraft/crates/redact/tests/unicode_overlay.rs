//! A redaction mark's overlay text in any script the installed faces cover: accepted when it is
//! marked and drawn from those faces when it is applied (shaped, embedded as subsets with
//! `/ToUnicode`), where before anything past Western European was refused. Text no face has is
//! still refused before anything is redacted. A test binary of its own, as it installs the faces
//! for the whole process; they come from `PDFCRAFT_TEST_FONTS` (Hearth's typst/fonts), and
//! without it every test here says it is skipped.

use std::sync::{Arc, Once};

use pdfcraft_annot::{Meta, NewAnnotation, OverlayLook, Shape, Style, add_annotation, rect_quad};
use pdfcraft_cos::{Document, Object, SaveOptions, write_full};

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

/// `pages` pages, each with one line of Helvetica text, "Secret salary figures".
fn doc(pages: usize) -> Document {
    let content = b"BT /F1 12 Tf 20 250 Td (Secret salary figures) Tj ET";
    let mut objs: Vec<Vec<u8>> = vec![b"<< /Type /Catalog /Pages 2 0 R >>".to_vec()];
    let kids: Vec<String> = (0..pages).map(|i| format!("{} 0 R", 5 + 2 * i)).collect();
    objs.push(format!("<< /Type /Pages /Kids [{}] /Count {pages} >>", kids.join(" ")).into_bytes());
    objs.push(b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>".to_vec());
    objs.push(b"<< >>".to_vec());
    for i in 0..pages {
        objs.push(
            format!("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 300] /Contents {} 0 R /Resources << /Font << /F1 3 0 R >> >> >>", 6 + 2 * i)
                .into_bytes(),
        );
        let mut stream = format!("<< /Length {} >>\nstream\n", content.len()).into_bytes();
        stream.extend_from_slice(content);
        stream.extend_from_slice(b"\nendstream");
        objs.push(stream);
    }
    let mut out = b"%PDF-1.7\n".to_vec();
    let mut offsets = Vec::new();
    for (i, o) in objs.iter().enumerate() {
        offsets.push(out.len());
        out.extend_from_slice(format!("{} 0 obj\n", i + 1).as_bytes());
        out.extend_from_slice(o);
        out.extend_from_slice(b"\nendobj\n");
    }
    let xref = out.len();
    out.extend_from_slice(format!("xref\n0 {}\n0000000000 65535 f \n", objs.len() + 1).as_bytes());
    for o in offsets {
        out.extend_from_slice(format!("{o:010} 00000 n \n").as_bytes());
    }
    out.extend_from_slice(format!("trailer\n<< /Size {} /Root 1 0 R >>\nstartxref\n{xref}\n%%EOF\n", objs.len() + 1).as_bytes());
    Document::open(Arc::new(out)).unwrap()
}

/// Mark the text line on `page` with `overlay`.
fn mark(doc: &mut Document, page: usize, overlay: &str) -> Result<(), String> {
    let shape = Shape::Redact { quads: vec![rect_quad([10.0, 200.0, 290.0, 270.0])], overlay: overlay.into(), look: OverlayLook::default() };
    let style = Style::default_for(&shape);
    add_annotation(doc, &NewAnnotation { page, shape, style, contents: String::new(), author: "T".into() }, &Meta::default())
        .map(|_| ())
        .map_err(|e| e.to_string())
}

/// Page `page`'s content, every stream, and its fonts by name.
fn page(doc: &Document, page: usize) -> (String, pdfcraft_cos::Dict) {
    let p = pdfcraft_model::pages(doc).swap_remove(page);
    let list = match &*doc.resolve(p.dict.get(b"Contents").unwrap()) {
        Object::Array(a) => a.clone(),
        o => vec![o.clone()],
    };
    let mut content = Vec::new();
    for o in list {
        if let Object::Stream(s) = &*doc.resolve(&o) {
            content.extend(s.decoded().unwrap());
        }
    }
    let res = doc.resolve(p.dict.get(b"Resources").unwrap()).as_dict().cloned().unwrap();
    let fonts = doc.resolve(res.get(b"Font").unwrap()).as_dict().cloned().unwrap();
    (String::from_utf8_lossy(&content).into_owned(), fonts)
}

#[test]
fn overlay_text_in_other_scripts_is_drawn_from_the_installed_faces() {
    if !faces() {
        return;
    }
    for overlay in ["Ọ̀rọ̀ àṣírí", "سري للغاية", "חסוי", "गोपनीय", "机密", "🔒 2026", "سري 15"] {
        let mut d = doc(2);
        mark(&mut d, 0, overlay).unwrap_or_else(|e| panic!("{overlay}: {e}"));
        mark(&mut d, 1, overlay).unwrap();
        pdfcraft_redact::apply(&mut d, None).unwrap_or_else(|e| panic!("{overlay}: {e}"));
        let d = Document::open(Arc::new(write_full(&d, &SaveOptions::default()).unwrap())).unwrap();
        let mut shared = None;
        for p in 0..2 {
            let (content, fonts) = page(&d, p);
            assert!(!content.contains("Secret"), "{overlay}: redacted");
            assert!(content.contains("/PCU0 "), "{overlay}: drawn from the faces: {content}");
            let font = fonts.get(b"PCU0").unwrap().clone();
            let dict = d.resolve(&font).as_dict().cloned().unwrap();
            assert_eq!(dict.name(b"Subtype"), Some(&b"Type0"[..]));
            assert!(dict.get(b"ToUnicode").is_some());
            // One font object for both pages.
            assert_eq!(*shared.get_or_insert(font.clone()), font, "{overlay}");
        }
    }
    // Western European overlay text is drawn in Helvetica, as before.
    let mut d = doc(1);
    mark(&mut d, 0, "REDACTED").unwrap();
    pdfcraft_redact::apply(&mut d, None).unwrap();
    let (content, fonts) = page(&d, 0);
    assert!(content.contains("/PCHelv ") && fonts.get(b"PCU0").is_none(), "{content}");
}

#[test]
fn overlay_text_no_face_has_is_refused_naming_it() {
    if !faces() {
        return;
    }
    let mut d = doc(1);
    let err = mark(&mut d, 0, "ลับ").unwrap_err();
    assert!(err.contains("U+0E25"), "{err}");
}
