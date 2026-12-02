//! Add text, watermarks, headers and footers in every script the installed faces cover (Yoruba
//! with tones, Arabic with dots and hamza, Hebrew, Devanagari, Chinese, emoji, right to left with
//! digits): drawn from the faces (pdfcraft_fonts::unicode_text) as subsets with `/ToUnicode`,
//! where before anything past Western European was refused. Western European text keeps the
//! standard fonts. A test binary of its own, as it installs the faces for the whole process; they
//! come from `PDFCRAFT_TEST_FONTS` (Hearth's typst/fonts), and without it every test here says it
//! is skipped. Whether poppler and PDFium copy each text back exactly is Hearth's test
//! (TestPDFToolsInEveryScript), on the built engine.

use std::sync::{Arc, Once};

use pdfcraft_cos::{Dict, Document, Object, SaveOptions, write_full};
use pdfcraft_edit::{AddedText, Content, Context, Family, HeaderFooter, Watermark, add_content, add_header_footer, add_watermark, update_content};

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

/// The texts every tool is tried with.
const SCRIPTS: [&str; 7] = [
    "Adéṣọlá Ọlọ́rùn ẹ́ ṣé",
    "علي أحمد محمد يوسف شريف",
    "שלום עולם",
    "नमस्ते किरण",
    "王芳 合同 签名",
    "Done 😀 👍🏽 🇳🇬",
    "لاغوس 2026 رقم 15",
];

/// `pages` blank Letter pages, each with a font of its own named `/PCU0` (a name the writer must
/// not take over) drawing nothing.
fn blank(pages: usize) -> Document {
    let mut objs: Vec<String> = vec!["<< /Type /Catalog /Pages 2 0 R >>".into()];
    let kids: Vec<String> = (0..pages).map(|i| format!("{} 0 R", 4 + i)).collect();
    objs.push(format!("<< /Type /Pages /Kids [{}] /Count {pages} >>", kids.join(" ")));
    objs.push("<< /Type /Font /Subtype /Type1 /BaseFont /Courier >>".into());
    for _ in 0..pages {
        objs.push("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /PCU0 3 0 R >> >> >>".into());
    }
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

/// Page `i`'s fonts.
fn page_fonts(doc: &Document, i: usize) -> Dict {
    let page = pdfcraft_model::pages(doc).swap_remove(i);
    let res = doc.resolve(page.dict.get(b"Resources").unwrap()).as_dict().cloned().unwrap();
    doc.resolve(res.get(b"Font").unwrap()).as_dict().cloned().unwrap()
}

/// The text page `i` shows through each font's `/ToUnicode`, glyph by glyph in drawing order, and
/// the fonts it names, from its content streams.
fn shown(doc: &Document, i: usize) -> (String, Vec<String>) {
    let fonts = page_fonts(doc, i);
    let page = pdfcraft_model::pages(doc).swap_remove(i);
    let list = match &*doc.resolve(page.dict.get(b"Contents").unwrap()) {
        Object::Array(a) => a.clone(),
        o => vec![o.clone()],
    };
    let mut content = Vec::new();
    for o in list {
        if let Object::Stream(s) = &*doc.resolve(&o) {
            content.extend(s.decoded().unwrap());
            content.push(b'\n');
        }
    }
    let content = String::from_utf8_lossy(&content).into_owned();
    let mut text = String::new();
    let mut used = Vec::new();
    let mut metrics = None;
    let tokens: Vec<&str> = content.split_whitespace().collect();
    for (k, t) in tokens.iter().enumerate() {
        if *t == "Tf" && k >= 2 {
            let name = tokens[k - 2].trim_start_matches('/');
            let font = doc.resolve(fonts.get(name.as_bytes()).unwrap_or_else(|| panic!("/{name} is not on the page"))).as_dict().cloned().unwrap();
            metrics = Some(pdfcraft_fonts::pdf::Metrics::from_dict(doc, &font));
            used.push(name.to_string());
        }
    }
    // Every hex string shown, decoded with the font in force where it stands.
    let mut current = None;
    let mut rest = content.as_str();
    while let Some(at) = rest.find(|c| c == '<' || c == '/') {
        rest = &rest[at..];
        if let Some(name) = rest.strip_prefix('/') {
            let end = name.find(|c: char| c.is_whitespace()).unwrap_or(name.len());
            if name[end..].trim_start().split_whitespace().nth(1) == Some("Tf") {
                let font = doc.resolve(fonts.get(name[..end].as_bytes()).unwrap()).as_dict().cloned().unwrap();
                current = Some(pdfcraft_fonts::pdf::Metrics::from_dict(doc, &font));
            }
            rest = &name[end..];
            continue;
        }
        let end = rest.find('>').unwrap();
        let hex = &rest[1..end];
        if !hex.starts_with('<') && hex.len() % 2 == 0 && hex.chars().all(|c| c.is_ascii_hexdigit()) {
            let bytes: Vec<u8> = (0..hex.len()).step_by(2).map(|i| u8::from_str_radix(&hex[i..i + 2], 16).unwrap()).collect();
            if let Some(m) = current.as_ref().or(metrics.as_ref()) {
                text.push_str(&m.decode(&bytes));
            }
        }
        rest = &rest[end + 1..];
    }
    (text, used)
}

/// The characters of `s` that draw something, sorted: what a reader gets back, whatever the order.
fn letters(s: &str) -> Vec<char> {
    let mut v: Vec<char> = s.chars().filter(|c| !c.is_whitespace() && !matches!(*c as u32, 0x200D | 0xFE0F)).collect();
    v.sort_unstable();
    v
}

fn text(s: &str) -> AddedText {
    AddedText { rect: [72.0, 600.0, 400.0, 700.0], text: s.to_string(), size: 14.0, ..AddedText::default() }
}

/// Saved and opened again, as Hearth reads what the engine wrote.
fn reopen(doc: &Document) -> Document {
    Document::open(Arc::new(write_full(doc, &SaveOptions::default()).unwrap())).unwrap()
}

#[test]
fn add_text_draws_every_script_from_the_installed_faces() {
    if !faces() {
        return;
    }
    for s in SCRIPTS {
        let mut doc = blank(1);
        add_content(&mut doc, 0, &Content::Text(text(s))).unwrap_or_else(|e| panic!("{s}: {e}"));
        let doc = reopen(&doc);
        let fonts = page_fonts(&doc, 0);
        let (shown, used) = shown(&doc, 0);
        assert_eq!(letters(&shown), letters(s), "{s}: every letter once, none as ?");
        assert!(used.iter().all(|n| n.starts_with("PCU") && n != "PCU0"), "{s}: the page's own /PCU0 kept: {used:?}");
        for n in &used {
            let font = doc.resolve(fonts.get(n.as_bytes()).unwrap()).as_dict().cloned().unwrap();
            assert_eq!(font.name(b"Subtype"), Some(&b"Type0"[..]), "{s}");
            assert!(font.get(b"ToUnicode").is_some(), "{s}");
            let base = String::from_utf8_lossy(font.name(b"BaseFont").unwrap()).into_owned();
            assert!(base.as_bytes()[6] == b'+', "{s}: a subset ({base})");
        }
    }
}

#[test]
fn western_text_keeps_the_standard_font() {
    if !faces() {
        return;
    }
    let mut doc = blank(1);
    add_content(&mut doc, 0, &Content::Text(text("Café crème, 5 €"))).unwrap();
    let (_, used) = shown(&doc, 0);
    let fonts = page_fonts(&doc, 0);
    assert_eq!(used, ["PCFHelvetica"]);
    assert!(!fonts.iter().any(|(n, _)| n.starts_with(b"PCU") && n.as_slice() != b"PCU0"), "nothing embedded");
}

#[test]
fn retyped_text_drops_the_fonts_it_no_longer_uses() {
    if !faces() {
        return;
    }
    let mut doc = blank(1);
    add_content(&mut doc, 0, &Content::Text(text("Ọlá"))).unwrap();
    assert!(page_fonts(&doc, 0).get(b"PCU1").is_some());
    update_content(&mut doc, 0, 0, &Content::Text(text("Ola"))).unwrap();
    let fonts = page_fonts(&doc, 0);
    assert!(fonts.get(b"PCU1").is_none() && fonts.get(b"PCU0").is_some(), "{fonts:?}");
}

#[test]
fn chinese_wraps_inside_its_box_and_bold_and_italic_show() {
    if !faces() {
        return;
    }
    let mut doc = blank(1);
    let long = "合同签名".repeat(20);
    let t = AddedText { rect: [72.0, 600.0, 272.0, 700.0], bold: true, italic: true, family: Family::Times, ..text(&long) };
    add_content(&mut doc, 0, &Content::Text(t.clone())).unwrap();
    let lines = pdfcraft_edit::added::lines(&t);
    assert!(lines.len() > 3, "{lines:?}");
    let mut writer = pdfcraft_fonts::unicode_text::UnicodeWriter::with_limit(pdfcraft_fonts::unicode_text::faces(), &[], 1000);
    assert!(lines.iter().all(|l| writer.width(l, 14.0) <= 200.0 + 1e-6), "every row inside the box");
    let page = pdfcraft_model::pages(&doc).swap_remove(0);
    let list = doc.resolve(page.dict.get(b"Contents").unwrap()).as_array().cloned().unwrap();
    let Object::Stream(s) = &*doc.resolve(list.last().unwrap()) else { panic!() };
    let content = String::from_utf8_lossy(&s.decoded().unwrap()).into_owned();
    assert!(content.contains("0 0 0 RG 0.42 w 2 Tr"), "bold: filled and outlined: {content}");
    assert!(content.contains("1 0 0.213 1 "), "italic: slanted: {content}");
}

#[test]
fn text_no_face_has_is_refused_naming_it() {
    if !faces() {
        return;
    }
    let mut doc = blank(1);
    let err = add_content(&mut doc, 0, &Content::Text(text("Ọlá สวัสดี"))).unwrap_err().to_string();
    assert!(err.contains("U+0E2A") && err.contains("none of the fonts set up"), "{err}");
}

#[test]
fn watermarks_and_headers_draw_every_script_once_for_all_pages() {
    if !faces() {
        return;
    }
    for s in SCRIPTS {
        let mut doc = blank(3);
        add_watermark(&mut doc, &[0, 1, 2], &Watermark { text: s.to_string(), ..Watermark::default() }, false).unwrap_or_else(|e| panic!("{s}: {e}"));
        let hf = HeaderFooter { text: [s.to_string(), String::new(), String::new(), String::new(), format!("{s} <<1>>"), String::new()], ..HeaderFooter::default() };
        add_header_footer(&mut doc, &[0, 1, 2], &hf, false, &Context { date: (2026, 11, 26) }).unwrap_or_else(|e| panic!("{s}: {e}"));
        let doc = reopen(&doc);
        for page in 0..3 {
            let (shown, used) = shown(&doc, page);
            assert_eq!(letters(&shown), letters(&format!("{s}{s}{s}{}", page + 1)), "{s}, page {}", page + 1);
            assert!(used.iter().all(|n| n.starts_with("PCU") && n != "PCU0"), "{s}: {used:?}");
        }
        // One font object per face for every page.
        let refs = |p: usize| page_fonts(&doc, p).iter().filter(|(n, _)| n.as_slice() != b"PCU0").map(|(_, f)| f.clone()).collect::<Vec<_>>();
        assert_eq!(refs(0), refs(2), "{s}");
    }
}

#[test]
fn a_western_watermark_is_as_before() {
    if !faces() {
        return;
    }
    let mut doc = blank(1);
    add_watermark(&mut doc, &[0], &Watermark { text: "DRAFT".into(), ..Watermark::default() }, false).unwrap();
    let (_, used) = shown(&doc, 0);
    assert!(used.iter().all(|n| n == "PCHelv"), "{used:?}");
}

/// Updating a watermark drawn from the faces (Replace) takes the old one's fonts off the page:
/// the page names one set, not one per update.
#[test]
fn an_updated_watermark_leaves_one_set_of_fonts() {
    if !faces() {
        return;
    }
    let mut doc = blank(1);
    let wm = Watermark { text: "Àṣírí".into(), ..Watermark::default() };
    add_watermark(&mut doc, &[0], &wm, false).unwrap();
    let count = |doc: &Document| page_fonts(doc, 0).iter().filter(|(n, _)| n.starts_with(b"PCU")).count();
    let once = count(&doc);
    for _ in 0..3 {
        add_watermark(&mut doc, &[0], &wm, true).unwrap();
    }
    assert_eq!(count(&doc), once);
    pdfcraft_edit::remove_marks(&mut doc, &[0], pdfcraft_edit::MarkKind::Watermark).unwrap();
    assert_eq!(count(&doc), 1, "only the page's own /PCU0 is left");
}
