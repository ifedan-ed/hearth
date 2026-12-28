//! Text field values in scripts the form's font can't hold (Arabic, Chinese, Devanagari, Yoruba
//! with tones), drawn from the installed faces (pdfcraft_fonts::unicode_text) instead of as `?`. A
//! test binary of its own, as it installs the faces for the whole process; the faces come from
//! `PDFCRAFT_TEST_FONTS` (Hearth's typst/fonts), and without it every test here says it is skipped.

use std::sync::{Arc, Once};

use pdfcraft_cos::{Document, Object, SaveOptions, write_incremental};
use pdfcraft_forms::{FieldValue, fields, need_appearances, set_value, undrawn_fields};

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
            "NotoSansSymbols2-Regular.ttf",
        ];
        assert!(pdfcraft_fonts::unicode_text::install(pdfcraft_fonts::unicode_text::FaceSet::from_paths(files.iter().map(|f| dir.join(f)))));
    });
    true
}

/// A page with one Helvetica text field per entry of `names` (`multi` ones multiline, right-aligned
/// for `right`).
fn form(names: &[(&str, bool, bool)]) -> Document {
    let fields: Vec<(String, String)> = names
        .iter()
        .map(|(name, multi, right)| {
            let ff = if *multi { " /Ff 4096" } else { "" };
            let q = if *right { " /Q 2" } else { "" };
            (name.to_string(), format!("/FT /Tx{ff}{q}"))
        })
        .collect();
    form_with(&fields)
}

/// A page with one field per entry: its name and its own keys (`/FT`, `/Ff`, `/Opt`...), drawn
/// in Helvetica, each 250 by 40 points.
fn form_with(entries: &[(String, String)]) -> Document {
    let mut objs: Vec<String> = Vec::new();
    let widgets: Vec<String> = (0..entries.len()).map(|i| format!("{} 0 R", 6 + i)).collect();
    objs.push("<< /Type /Catalog /Pages 2 0 R /AcroForm 4 0 R >>".into());
    objs.push("<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 600 800] >>".into());
    objs.push(format!("<< /Type /Page /Parent 2 0 R /Annots [{}] >>", widgets.join(" ")));
    objs.push(format!("<< /Fields [{}] /DA (/Helv 0 Tf 0 g) /DR << /Font << /Helv 5 0 R >> >> >>", widgets.join(" ")));
    objs.push("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>".into());
    for (i, (name, keys)) in entries.iter().enumerate() {
        let y = 700 - 60 * i as i64;
        objs.push(format!("<< /Type /Annot /Subtype /Widget /T ({name}) {keys} /DA (/Helv 0 Tf 0 g) /Rect [50 {y} 300 {}] /P 3 0 R >>", y + 40));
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

/// `s` as a PDF text string in hex (UTF-16BE with its byte order mark), for a field's `/Opt`.
fn hex_text(s: &str) -> String {
    let units: String = s.encode_utf16().map(|u| format!("{u:04X}")).collect();
    format!("<FEFF{units}>")
}

/// The normal appearance of field `name`: its content and the /BaseFont of each font it uses.
fn appearance(doc: &Document, name: &str) -> (String, Vec<String>) {
    let all = fields(doc);
    let f = all.iter().find(|f| f.name == name).unwrap();
    let wd = doc.get(f.widgets[0].obj).as_dict().unwrap().clone();
    let ap = doc.resolve(wd.get(b"AP").unwrap()).as_dict().cloned().unwrap();
    let Object::Stream(s) = &*doc.resolve(ap.get(b"N").unwrap()) else { panic!("no appearance") };
    let res = doc.resolve(s.dict.get(b"Resources").unwrap()).as_dict().cloned().unwrap();
    let fonts = doc.resolve(res.get(b"Font").unwrap()).as_dict().cloned().unwrap();
    let mut bases: Vec<String> = fonts
        .iter()
        .map(|(_, f)| String::from_utf8_lossy(doc.resolve(f).as_dict().unwrap().name(b"BaseFont").unwrap()).rsplit('+').next().unwrap().to_string())
        .collect();
    bases.sort();
    (String::from_utf8_lossy(&s.decoded().unwrap()).into_owned(), bases)
}

/// A signer's name, initials and free text in Arabic, Chinese, Hindi and Yoruba: drawn, not `?`,
/// nothing marked undrawn, no viewer asked to redraw; the file saves and reopens with the fonts in
/// it, and Western text stays in Helvetica alone.
#[test]
fn values_in_other_scripts_are_drawn_from_the_installed_faces() {
    if !faces() {
        return;
    }
    let cases = [
        ("name", "محمد عبد الله", false, false, "IBMPlexSansArabic-Regular"),
        ("initials", "م. ع.", false, true, "IBMPlexSansArabic-Regular"),
        ("chinese", "王芳", false, false, "NotoSansCJKsc-Regular"),
        ("hindi", "प्रिया शर्मा", false, false, "NotoSansDevanagari-Regular"),
        ("note", "Ẹ kú àbọ̀\nأهلا وسهلا 2026", true, false, "IBMPlexSansArabic-Regular"),
        ("western", "Café", false, false, "Helvetica"),
    ];
    let layout: Vec<(&str, bool, bool)> = cases.iter().map(|(n, _, m, r, _)| (*n, *m, *r)).collect();
    let mut doc = form(&layout);
    for (name, value, ..) in &cases {
        set_value(&mut doc, name, &FieldValue::Text((*value).into())).unwrap();
    }
    assert!(undrawn_fields(&doc).is_empty(), "{:?}", undrawn_fields(&doc));
    assert!(!need_appearances(&doc), "nothing is left for other viewers to redraw");
    let bytes = write_incremental(&doc, &SaveOptions::default()).unwrap();
    let doc = Document::open(Arc::new(bytes)).unwrap();
    for (name, value, _, _, face) in &cases {
        let all = fields(&doc);
        assert_eq!(all.iter().find(|f| f.name == *name).unwrap().value, [value.to_string()], "{name}: stored as typed");
        let (content, bases) = appearance(&doc, name);
        assert!(!content.contains('?'), "{name}: {content}");
        assert!(bases.iter().any(|b| b == face), "{name}: {bases:?}");
        // Every embedded program is whole: its declared length is its length, and it parses.
        let all = fields(&doc);
        let f = all.iter().find(|f| f.name == *name).unwrap();
        let wd = doc.get(f.widgets[0].obj).as_dict().unwrap().clone();
        let ap = doc.resolve(wd.get(b"AP").unwrap()).as_dict().cloned().unwrap();
        let Object::Stream(s) = &*doc.resolve(ap.get(b"N").unwrap()) else { panic!() };
        let res = doc.resolve(s.dict.get(b"Resources").unwrap()).as_dict().cloned().unwrap();
        let fonts = doc.resolve(res.get(b"Font").unwrap()).as_dict().cloned().unwrap();
        for (_, font) in fonts.iter() {
            let font = doc.resolve(font).as_dict().cloned().unwrap();
            let Some(desc) = font.get(b"DescendantFonts") else { continue };
            let desc = doc.resolve(desc).as_array().cloned().unwrap();
            let cid = doc.resolve(&desc[0]).as_dict().cloned().unwrap();
            let fd = doc.resolve(cid.get(b"FontDescriptor").unwrap()).as_dict().cloned().unwrap();
            let file = fd.get(b"FontFile2").or_else(|| fd.get(b"FontFile3")).unwrap();
            let Object::Stream(program) = &*doc.resolve(file) else { panic!("{name}: no program") };
            let bytes = program.decoded().unwrap_or_else(|e| panic!("{name}: {e:?}"));
            assert!(bytes.len() > 100, "{name}");
            if let Some(len) = program.dict.get(b"Length1") {
                assert_eq!(doc.resolve(len).as_int(), i64::try_from(bytes.len()).ok(), "{name}");
            }
        }
        if *name == "western" {
            assert_eq!(bases, ["Helvetica"], "Western text is drawn as before");
        }
    }
}

/// A value with a character no installed face has (Tamil) keeps the old behaviour: stored as
/// typed, drawn with `?` and marked, so other viewers redraw it from the value.
#[test]
fn a_value_no_face_can_draw_is_still_marked() {
    if !faces() {
        return;
    }
    let mut doc = form(&[("tamil", false, false)]);
    set_value(&mut doc, "tamil", &FieldValue::Text("தமிழ்".into())).unwrap();
    assert_eq!(undrawn_fields(&doc), [("tamil".to_string(), 'த')]);
    assert!(need_appearances(&doc));
}

/// Comb fields and list boxes drew `?` for anything past Western European. A comb field now puts
/// one grapheme cluster in each cell (Yoruba's ẹ́ is one letter with its marks), filling them from
/// the right for a value that reads from the right; a list box whose options need the faces draws
/// them all from them, each option in its own direction.
#[test]
fn comb_fields_and_list_boxes_draw_other_scripts() {
    if !faces() {
        return;
    }
    // The box shows two rows: Yoruba (Inter) and Chinese; the Arabic below them is off view.
    let options = ["Ọ̀yọ́", "北京", "القاهرة", "Lagos", "Ìbàdàn"];
    let opt: Vec<String> = options.iter().map(|o| hex_text(o)).collect();
    let mut doc = form_with(&[
        ("code".into(), "/FT /Tx /Ff 16777216 /MaxLen 8".into()),
        ("arabic".into(), "/FT /Tx /Ff 16777216 /MaxLen 6".into()),
        ("number".into(), "/FT /Tx /Ff 16777216 /MaxLen 8".into()),
        ("city".into(), format!("/FT /Ch /Opt [{}]", opt.join(" "))),
    ]);
    set_value(&mut doc, "code", &FieldValue::Text("Ẹ́ṢỌ́-26".into())).unwrap();
    set_value(&mut doc, "arabic", &FieldValue::Text("محمد".into())).unwrap();
    set_value(&mut doc, "number", &FieldValue::Text("رقم 15".into())).unwrap();
    set_value(&mut doc, "city", &FieldValue::Choice(vec!["北京".into()])).unwrap();
    assert!(undrawn_fields(&doc).is_empty(), "{:?}", undrawn_fields(&doc));
    let doc = Document::open(Arc::new(write_incremental(&doc, &SaveOptions::default()).unwrap())).unwrap();
    let (code, bases) = appearance(&doc, "code");
    assert!(!code.contains('?') && bases.contains(&"Inter-Regular".to_string()), "{bases:?}\n{code}");
    // Six clusters (eight characters), six cells: one text matrix each.
    assert_eq!(code.matches(" Tm").count(), 6, "{code}");
    let (arabic, bases) = appearance(&doc, "arabic");
    assert!(bases.contains(&"IBMPlexSansArabic-Regular".to_string()), "{bases:?}");
    // Drawn from the left in the order they are seen, filling the last cells: the first letter
    // typed is in the rightmost cell.
    let xs: Vec<f64> = arabic.lines().filter(|l| l.ends_with(" Tm")).map(|l| l.split(' ').nth(4).unwrap().parse().unwrap()).collect();
    assert_eq!(xs.len(), 4, "{arabic}");
    assert!(xs.windows(2).all(|w| w[0] < w[1]) && xs[0] > 80.0 && xs[3] > 200.0, "{xs:?}");
    // Digits inside a right-to-left value keep their order: 1 left of 5, in the last cells.
    let (number, _) = appearance(&doc, "number");
    let (one, five) = (number.find("<FEFF0031>").unwrap(), number.find("<FEFF0035>").unwrap());
    assert!(one < five, "{number}");
    let xs: Vec<f64> = number.lines().filter(|l| l.ends_with(" Tm")).map(|l| l.split(' ').nth(4).unwrap().parse().unwrap()).collect();
    assert!(xs.windows(2).all(|w| w[0] < w[1]) && xs[0] > 50.0, "drawn left to right from the third cell: {xs:?}");
    let (city, bases) = appearance(&doc, "city");
    assert!(!city.contains('?'), "{city}");
    for face in ["Inter-Regular", "NotoSansCJKsc-Regular"] {
        assert!(bases.contains(&face.to_string()), "{face}: {bases:?}");
    }
    // Western options and fields are drawn in Helvetica as before.
    let mut western =
        form_with(&[("city".into(), "/FT /Ch /Opt [(Lagos) (Abuja)]".into()), ("code".into(), "/FT /Tx /Ff 16777216 /MaxLen 4".into())]);
    set_value(&mut western, "city", &FieldValue::Choice(vec!["Abuja".into()])).unwrap();
    set_value(&mut western, "code", &FieldValue::Text("AB12".into())).unwrap();
    assert_eq!(appearance(&western, "city").1, ["Helvetica"]);
    assert_eq!(appearance(&western, "code").1, ["Helvetica"]);
}

/// A value a browser's form filler (pdf.js) stored without an appearance, asking viewers to draw
/// it (`/NeedAppearances`), is drawn from the installed faces and the flag it set is cleared, so a
/// viewer that draws such a field in Helvetica no longer loses its letters. A letter no face has
/// takes none of the others with it.
#[test]
fn values_a_browser_left_undrawn_are_drawn() {
    if !faces() {
        return;
    }
    let mut doc = form(&[("name", false, false), ("plain", false, false)]);
    let flag = |doc: &mut Document| {
        let form = doc.get(doc.root().unwrap()).as_dict().unwrap().reference(b"AcroForm").unwrap();
        doc.update_dict(form, |d| d.set(b"NeedAppearances".to_vec(), Object::Bool(true))).unwrap();
    };
    let put = |doc: &mut Document, i: usize, v: &str| {
        let f = fields(doc)[i].obj;
        doc.update_dict(f, |d| {
            d.set(b"V".to_vec(), pdfcraft_cos::PdfString::text(v));
            d.remove(b"AP");
        })
        .unwrap();
    };
    let shown = |doc: &Document, i: usize| {
        let d = doc.get(fields(doc)[i].obj);
        let ap = d.as_dict().unwrap().get(b"AP").map(|a| doc.resolve(a).as_dict().unwrap().get(b"N").cloned().unwrap())?;
        let Object::Stream(s) = &*doc.resolve(&ap) else { panic!("no stream") };
        Some(s.dict.get(b"Resources").unwrap().as_dict().unwrap().get(b"Font").unwrap().as_dict().unwrap().iter().count())
    };
    put(&mut doc, 1, "plain é");
    flag(&mut doc);
    assert_eq!(pdfcraft_forms::draw_undrawn_values(&mut doc, true).unwrap(), 0, "Latin text is the browser's to draw");
    assert!(need_appearances(&doc));

    put(&mut doc, 0, "Check ✓ 日本 Привет ك ☐ é ক");
    assert_eq!(pdfcraft_forms::draw_undrawn_values(&mut doc, true).unwrap(), 1);
    assert!(!need_appearances(&doc), "a viewer asked to draw the field loses its letters again");
    assert!(shown(&doc, 0).unwrap() > 3, "the letters' fonts are not embedded");
    assert_eq!(shown(&doc, 1), None, "another field was changed");
    assert_eq!(undrawn_fields(&doc), [("name".to_string(), 'ক')]);
    assert_eq!(pdfcraft_fonts::unicode_text::faces().missing("Check ✓ ক日본 ক"), "ক");
    assert_eq!(pdfcraft_forms::draw_undrawn_values(&mut doc, true).unwrap(), 0, "drawn twice");

    // The form had the flag of its own: every field is drawn, as it asks, before it goes.
    put(&mut doc, 0, "Привет ✓");
    flag(&mut doc);
    assert_eq!(pdfcraft_forms::draw_undrawn_values(&mut doc, false).unwrap(), 1);
    assert!(!need_appearances(&doc) && shown(&doc, 1).is_some() && undrawn_fields(&doc).is_empty());
}
