//! Shaping, face choice and embedding of [`super`]. Latin (with Yoruba's marks) runs against the
//! bundled Inter face; Arabic, Hebrew, Devanagari, Chinese and emoji against the Noto files in
//! `PDFCRAFT_TEST_FONTS` (Hearth's typst/fonts), and say they are skipped without it.

use super::*;

fn inter_only() -> FaceSet {
    FaceSet::from_static([("Inter", crate::INTER_REGULAR)])
}

/// Hearth's order: Inter, IBM Plex Sans Arabic, then the Noto faces, then emoji. `None` without the test fonts.
fn noto() -> Option<FaceSet> {
    let dir = PathBuf::from(std::env::var_os("PDFCRAFT_TEST_FONTS")?);
    let files = [
        "Inter-Regular.ttf",
        "IBMPlexSansArabic-Regular.ttf",
        "NotoSansArabic-Regular.ttf",
        "NotoSansHebrew-Regular.ttf",
        "NotoSansDevanagari-Regular.ttf",
        "NotoSansCJKsc-Regular.otf",
        "NotoEmoji.ttf",
    ];
    Some(FaceSet::from_paths(files.iter().map(|f| dir.join(f))))
}

macro_rules! fonts_or_skip {
    ($name:literal) => {
        match noto() {
            Some(set) => set,
            None => {
                eprintln!("skipping {}: set PDFCRAFT_TEST_FONTS to a folder with the Noto faces", $name);
                return;
            }
        }
    };
}

/// A right-to-left line read as poppler and PDFium read it: the drawn text reversed, character by
/// character.
fn read_rtl(line: &ShapedLine) -> String {
    copied(line).chars().rev().collect()
}

/// The characters a reader gets back, glyph by glyph in drawing order.
fn copied(line: &ShapedLine) -> String {
    line.glyphs.iter().map(|g| g.text.as_str()).collect()
}

#[test]
fn yoruba_marks_are_placed_on_their_letters_and_copy_back_as_typed() {
    let set = inter_only();
    let mut w = UnicodeWriter::new(&set, &[]);
    // ẹ́ and ọ́ have no precomposed form: the acute (U+0301) sits over the dotted letter.
    let name = "Adéṣọlá Ọlọ́rùn ẹ́";
    w.check(name).unwrap();
    let line = w.shape(name).unwrap();
    assert!(!line.rtl);
    assert_eq!(copied(&line), name, "every character copies back once, in order");
    let marks: Vec<usize> = line.glyphs.iter().enumerate().filter(|(_, g)| g.text == "\u{301}").map(|(i, _)| i).collect();
    assert_eq!(marks.len(), 2, "{:?}", line.glyphs);
    for i in marks {
        // The mark is drawn over the letter before it, not after it.
        let (m, base) = (&line.glyphs[i], &line.glyphs[i - 1]);
        assert!(m.x - base.x < 0.6 && m.x >= base.x - 1e-9, "the acute sits over its letter: {} vs {}", m.x, base.x);
    }
    assert!(line.advance > 5.0 && line.advance < 12.0, "{}", line.advance);
}

#[test]
fn text_no_face_has_is_refused_naming_the_character() {
    let set = inter_only();
    let w = UnicodeWriter::new(&set, &[]);
    assert_eq!(w.check("Wang 王芳"), Err(TextError::Undrawable('王')));
    let empty = FaceSet::from_static([]);
    let w = UnicodeWriter::new(&empty, &[]);
    assert_eq!(w.check("Ọlá"), Err(TextError::Undrawable('Ọ')));
    let msg = TextError::Undrawable('王').message("the signer's name");
    assert!(msg.contains("U+738B") && msg.contains("the signer's name"), "{msg}");
}

#[test]
fn a_missing_font_file_matters_only_when_text_needs_it() {
    let set = FaceSet::from_paths([PathBuf::from("/nonexistent/Inter.ttf")]);
    let w = UnicodeWriter::new(&set, &[]);
    assert!(matches!(w.check("Ọlá"), Err(TextError::Font(e)) if e.contains("/nonexistent/Inter.ttf")));
    let set = FaceSet::from_static([("Inter", crate::INTER_REGULAR)]);
    let mut slots = set.slots;
    slots.push(Slot { source: Source::Path(PathBuf::from("/nonexistent/CJK.otf")), loaded: OnceLock::new() });
    let set = FaceSet { slots };
    let w = UnicodeWriter::new(&set, &[]);
    assert_eq!(w.check("Ọlá"), Ok(()), "Inter has it; the missing file is never read");
    assert!(matches!(w.check("王"), Err(TextError::Font(_))));
}

#[test]
fn very_long_text_is_refused() {
    let set = inter_only();
    let mut w = UnicodeWriter::new(&set, &[]);
    let long = "ọ".repeat(MAX_CHARS + 1);
    assert_eq!(w.check(&long), Err(TextError::TooLong));
    assert!(matches!(w.shape(&long), Err(TextError::TooLong)));
    // Long but allowed: shaped, and measured in proportion.
    let ok = "Ọlá ".repeat(200);
    let line = w.shape(&ok).unwrap();
    assert!(line.advance > 200.0);
}

#[test]
fn the_subset_is_a_type0_font_with_its_glyphs_and_text() {
    let set = inter_only();
    let mut w = UnicodeWriter::new(&set, &["Helv"]);
    let line = w.shape("Ọlọ́rùn").unwrap();
    let ops = w.show(&line, 12.0, 3.0, 4.0).unwrap();
    let ops = String::from_utf8(ops).unwrap();
    // The line as typed, Ọlọ́rùn in UTF-16, then the glyphs.
    assert!(ops.starts_with("/Span <</ActualText <FEFF1ECC006C1ECD0301007200F9006E>>> BDC\n1 0 0 1 3 4 Tm\n/PCU0 12 Tf\n["), "{ops}");
    assert!(ops.ends_with("EMC\n"), "{ops}");
    assert!(ops.contains("] TJ"), "{ops}");
    let mut doc = Document::new_empty();
    let mut fonts = Dict::new();
    w.embed(&mut doc, &mut fonts).unwrap();
    let top = doc.resolve(fonts.get(b"PCU0").unwrap()).as_dict().cloned().unwrap();
    assert_eq!(top.name(b"Subtype"), Some(b"Type0".as_slice()));
    assert_eq!(top.name(b"Encoding"), Some(b"Identity-H".as_slice()));
    let base = top.name(b"BaseFont").unwrap().to_vec();
    assert_eq!(base[6], b'+', "a subset tag: {}", String::from_utf8_lossy(&base));
    let to_unicode = match doc.resolve(top.get(b"ToUnicode").unwrap()).as_ref() {
        Object::Stream(s) => String::from_utf8(s.decoded().unwrap()).unwrap(),
        _ => panic!("no ToUnicode stream"),
    };
    // Ọ (U+1ECC) and the combining acute (U+0301) each have a code.
    assert!(to_unicode.contains("<1ECC>") && to_unicode.contains("<0301>"), "{to_unicode}");
    // The descendant's program is the subset: far below Inter's 400 KB.
    let Object::Array(desc) = doc.resolve(top.get(b"DescendantFonts").unwrap()).as_ref().clone() else { panic!() };
    let cid = doc.resolve(&desc[0]).as_dict().cloned().unwrap();
    assert_eq!(cid.name(b"Subtype"), Some(b"CIDFontType2".as_slice()));
    let fd = doc.resolve(cid.get(b"FontDescriptor").unwrap()).as_dict().cloned().unwrap();
    let Object::Stream(program) = doc.resolve(fd.get(b"FontFile2").unwrap()).as_ref().clone() else { panic!() };
    let bytes = program.decoded().unwrap();
    assert!(bytes.len() < 30_000, "subset is {} bytes", bytes.len());
    assert!(FontRef::new(&bytes).is_ok(), "the subset parses as a font");
}

#[test]
fn arabic_joins_reads_right_to_left_and_copies_back() {
    let set = fonts_or_skip!("arabic_joins_reads_right_to_left_and_copies_back");
    let mut w = UnicodeWriter::new(&set, &[]);
    let name = "عبد الله محمد";
    w.check(name).unwrap();
    let line = w.shape(name).unwrap();
    assert!(line.rtl);
    assert!(line.glyphs.iter().all(|g| g.face == 1), "one face, IBM Plex Sans Arabic, spaces included");
    // No /ActualText around right-to-left text: readers order it themselves.
    let ops = String::from_utf8(w.show(&line, 10.0, 0.0, 0.0).unwrap()).unwrap();
    assert!(!ops.contains("ActualText") && !ops.contains("EMC"), "{ops}");
    // Drawn left to right, so the text read back from right to left is the name.
    assert_eq!(read_rtl(&line), name);
    // Each glyph stands for its own letters (a ligature for both of its): a reader copying glyph
    // by glyph gets each letter once, with no dot drawn as a glyph of its own.
    for name in ["علي", "أحمد", "محمد", "يوسف", "شريف"] {
        let l = w.shape(name).unwrap();
        assert!(l.glyphs.iter().all(|g| !g.text.is_empty()), "{name}: a glyph without text");
        assert_eq!(read_rtl(&l), name);
    }
    // A ligature's letters are given in drawing order (a reader reverses them with the line):
    // lam-alef, which Arabic requires, and Plex's sheen-reh.
    let la = w.shape("لا").unwrap();
    assert_eq!((la.glyphs.len(), la.glyphs[0].text.as_str()), (1, "ال"));
    let sh = w.shape("شريف").unwrap();
    assert!(sh.glyphs.iter().any(|g| g.text == "رش"), "{:?}", sh.glyphs);
    // Joining: the same letter takes different glyphs in different positions (initial/final mim).
    let mims: std::collections::HashSet<u16> = line.glyphs.iter().filter(|g| g.text == "م").map(|g| g.gid).collect();
    assert!(mims.len() >= 2, "contextual forms: {mims:?}");
}

#[test]
fn mixed_scripts_and_numbers_keep_their_order() {
    let set = fonts_or_skip!("mixed_scripts_and_numbers_keep_their_order");
    let mut w = UnicodeWriter::new(&set, &[]);
    // Right to left with a number and a Latin name inside it.
    let name = "محمد 123 Smith";
    let line = w.shape(name).unwrap();
    assert!(line.rtl);
    let drawn = copied(&line);
    // Left to right on the page: the Latin word, the number, then the Arabic (read from the right).
    assert!(drawn.starts_with("Smith 123") || drawn.starts_with("Smith") , "{drawn}");
    assert!(drawn.contains("123"), "digits stay in order: {drawn}");
    let faces: std::collections::BTreeSet<usize> = line.glyphs.iter().map(|g| g.face).collect();
    assert_eq!(faces, [0, 1].into(), "Inter and IBM Plex Sans Arabic");
    // A row of digits wrapped from an Arabic name keeps the name's direction.
    assert!(!w.shape("2026").unwrap().rtl);
    assert!(w.shape_in("2026", Some(true)).unwrap().rtl);
    // Every script of the set on one line.
    let all = "Ọlá 王芳 שלום नमस्ते محمد 😀";
    w.check(all).unwrap();
    let line = w.shape(all).unwrap();
    let faces: std::collections::BTreeSet<usize> = line.glyphs.iter().map(|g| g.face).collect();
    assert_eq!(faces, [0, 1, 3, 4, 5, 6].into());
}

#[test]
fn devanagari_reorders_and_copies_back_in_typing_order() {
    let set = fonts_or_skip!("devanagari_reorders_and_copies_back_in_typing_order");
    let mut w = UnicodeWriter::new(&set, &[]);
    // कि: the i-matra is drawn before the consonant but typed after it.
    let line = w.shape("किरण").unwrap();
    let texts: String = line.glyphs.iter().map(|g| g.text.as_str()).collect();
    let mut sorted: Vec<char> = texts.chars().collect();
    sorted.sort_unstable();
    let mut want: Vec<char> = "किरण".chars().collect();
    want.sort_unstable();
    assert_eq!(sorted, want, "every character once");
}

#[test]
fn chinese_embeds_a_cff_subset() {
    let set = fonts_or_skip!("chinese_embeds_a_cff_subset");
    let mut w = UnicodeWriter::new(&set, &[]);
    let line = w.shape("王芳").unwrap();
    assert!(line.glyphs.iter().all(|g| g.face == 5));
    assert_eq!(copied(&line), "王芳");
    w.show(&line, 10.0, 0.0, 0.0).unwrap();
    let mut doc = Document::new_empty();
    let mut fonts = Dict::new();
    w.embed(&mut doc, &mut fonts).unwrap();
    let top = doc.resolve(fonts.get(b"PCU0").unwrap()).as_dict().cloned().unwrap();
    assert!(matches!(top.get(b"Encoding"), Some(Object::Ref(_))), "codes map to CIDs through an embedded CMap");
    let Object::Array(desc) = doc.resolve(top.get(b"DescendantFonts").unwrap()).as_ref().clone() else { panic!() };
    let cid = doc.resolve(&desc[0]).as_dict().cloned().unwrap();
    assert_eq!(cid.name(b"Subtype"), Some(b"CIDFontType0".as_slice()));
    let fd = doc.resolve(cid.get(b"FontDescriptor").unwrap()).as_dict().cloned().unwrap();
    let Object::Stream(program) = doc.resolve(fd.get(b"FontFile3").unwrap()).as_ref().clone() else { panic!() };
    assert_eq!(program.dict.name(b"Subtype"), Some(b"CIDFontType0C".as_slice()));
    let bytes = program.decoded().unwrap();
    assert!(bytes.len() < 40_000, "two glyphs of a 16 MB face: {} bytes", bytes.len());
}

#[test]
fn emoji_are_drawn_in_noto_emoji() {
    let set = fonts_or_skip!("emoji_are_drawn_in_noto_emoji");
    let mut w = UnicodeWriter::new(&set, &[]);
    let line = w.shape("Ada 😀").unwrap();
    assert_eq!(line.glyphs.last().unwrap().face, 6);
    assert_eq!(copied(&line), "Ada 😀");
    // Written under the face's own name.
    let mut one = UnicodeWriter::new(&set, &[]);
    one.show(&line, 10.0, 0.0, 0.0).unwrap();
    let mut doc = Document::new_empty();
    let mut fonts = Dict::new();
    one.embed(&mut doc, &mut fonts).unwrap();
    let emoji = doc.resolve(fonts.get(b"PCU1").unwrap()).as_dict().cloned().unwrap();
    let base = String::from_utf8_lossy(emoji.name(b"BaseFont").unwrap()).into_owned();
    assert!(base.ends_with("+NotoEmoji-Regular"), "{base}");
    // A sequence joined with ZWJ and a skin tone, and a flag, stay one grapheme in the emoji face.
    for seq in ["👩🏽‍💻", "🇳🇬"] {
        let line = w.shape(seq).unwrap();
        assert!(line.glyphs.iter().all(|g| g.face == 6), "{seq}");
        assert_eq!(copied(&line), seq);
    }
    // A symbol the first face has (Inter's ❤) is drawn from it, monochrome like the rest; the
    // variation selector asking for emoji style draws nothing and still copies back.
    let line = w.shape("❤️").unwrap();
    assert_eq!(line.glyphs[0].face, 0);
    assert_eq!(copied(&line), "❤️");
}

/// A form field's appearance is drawn without a document at hand: its fonts come back as direct
/// objects with nothing lost on the way (each entry as written, the program whole).
#[test]
fn fonts_for_an_appearance_outside_a_document_are_whole() {
    fn nulls(o: &Object) -> usize {
        match o {
            Object::Null => 1,
            Object::Dict(d) => d.iter().map(|(_, v)| nulls(v)).sum(),
            Object::Array(a) => a.iter().map(nulls).sum(),
            Object::Stream(s) => s.dict.iter().map(|(_, v)| nulls(v)).sum(),
            _ => 0,
        }
    }
    let set = inter_only();
    let mut w = UnicodeWriter::new(&set, &["Helv"]);
    let line = w.shape("Ọlọ́rùn").unwrap();
    w.show(&line, 10.0, 0.0, 0.0).unwrap();
    let mut fonts = Dict::new();
    w.embed_direct(&mut fonts).unwrap();
    let top = fonts.get(b"PCU0").unwrap().clone();
    assert!(!matches!(top, Object::Ref(_)), "a direct object");
    assert_eq!(nulls(&top), 0, "{top:?}");
    let Object::Dict(top) = top else { panic!() };
    let Some(Object::Array(desc)) = top.get(b"DescendantFonts") else { panic!() };
    let Object::Dict(cid) = &desc[0] else { panic!() };
    let Some(Object::Dict(fd)) = cid.get(b"FontDescriptor") else { panic!() };
    let Some(Object::Stream(program)) = fd.get(b"FontFile2") else { panic!() };
    let bytes = program.decoded().unwrap();
    assert_eq!(program.dict.get(b"Length1").and_then(Object::as_int), i64::try_from(bytes.len()).ok());
    assert!(FontRef::new(&bytes).is_ok());
}

/// Letter spacing goes between grapheme clusters: a cluster of a letter and its marks (Yoruba's
/// ẹ́) is drawn exactly as without spacing, and the next cluster moves by the spacing. Word
/// spacing adds to the spaces only; the width counts both.
#[test]
fn spacing_goes_between_clusters_never_between_a_letter_and_its_marks() {
    let set = inter_only();
    let mut w = UnicodeWriter::new(&set, &[]);
    let one = w.shape("ẹ́").unwrap();
    let spaced = Spacing { letter: 3.0, word: 5.0, slant: 0.0 };
    assert_eq!(w.show(&one, 10.0, 0.0, 0.0).unwrap(), w.show_with(&one, 10.0, 0.0, 0.0, &spaced).unwrap(), "one cluster: nothing between its glyphs");
    let two = w.shape("ab").unwrap();
    let plain = String::from_utf8(w.show(&two, 10.0, 0.0, 0.0).unwrap()).unwrap();
    let wide = String::from_utf8(w.show_with(&two, 10.0, 0.0, 0.0, &Spacing { letter: 1.0, ..Spacing::default() }).unwrap()).unwrap();
    // 1 point at 10 points is a tenth of an em: the pen moves 100 thousandths further before b.
    assert!(!plain.contains("-100 ") && wide.contains("-100 <"), "{plain}\n{wide}");
    let words = w.shape("a b").unwrap();
    assert!((words.width(10.0, &spaced) - (words.advance * 10.0 + 3.0 * 3.0 + 5.0)).abs() < 1e-9);
    // A slant shears the text matrix; none writes the matrix as before.
    let slanted = String::from_utf8(w.show_with(&two, 10.0, 5.0, 6.0, &Spacing { slant: 0.2126, ..Spacing::default() }).unwrap()).unwrap();
    assert!(slanted.contains("1 0 0.213 1 5 6 Tm"), "{slanted}");
    assert!(plain.contains("1 0 0 1 0 0 Tm"), "{plain}");
}

/// A new PDF from text is longer than any appearance: its own length is the bound.
#[test]
fn a_document_long_text_takes_its_own_bound() {
    let set = inter_only();
    let long = "ẹ".repeat(MAX_CHARS + 10);
    assert_eq!(UnicodeWriter::new(&set, &[]).check(&long), Err(TextError::TooLong));
    let mut w = UnicodeWriter::with_limit(&set, &[], long.chars().count());
    w.check(&long).unwrap();
    assert!(w.shape(&long).unwrap().advance > 0.0);
}

/// Fonts built outside a document (a redaction's overlay, laid out before anything changes) go
/// into it once, every part an object of its own, and every page can name them.
#[test]
fn fonts_built_apart_are_stored_once_by_reference() {
    let set = inter_only();
    let mut w = UnicodeWriter::new(&set, &["PCU0"]);
    let line = w.shape("Ọlọ́rùn").unwrap();
    w.show(&line, 12.0, 0.0, 0.0).unwrap();
    let mut direct = Dict::new();
    w.embed_direct(&mut direct).unwrap();
    let mut doc = Document::new_empty();
    let stored = store_fonts(&mut doc, &direct);
    assert_eq!(stored.len(), 1);
    let (name, font) = stored.iter().next().unwrap();
    assert_eq!(name.as_slice(), b"PCU1", "named apart from the taken name");
    let font = doc.resolve(font).as_dict().cloned().expect("a reference to the font");
    assert!(matches!(font.get(b"ToUnicode"), Some(Object::Ref(_))), "{font:?}");
    assert_eq!(clusters("Ọlọ́rùn").count(), 6, "ọ́ is one cluster");
}

/// PDFium drops characters past U+FFFF from an /ActualText: an emoji's cluster is left out of the
/// marked spans (it copies through /ToUnicode), the text around it is marked as typed.
#[test]
fn emoji_stay_outside_the_marked_text() {
    let set = fonts_or_skip!("emoji_stay_outside_the_marked_text");
    let mut w = UnicodeWriter::new(&set, &[]);
    let line = w.shape("Ẹ 😀 ok").unwrap();
    let ops = String::from_utf8(w.show(&line, 10.0, 0.0, 0.0).unwrap()).unwrap();
    assert_eq!(ops.matches(" BDC").count(), 2, "{ops}");
    assert_eq!(ops.matches("EMC").count(), 2, "{ops}");
    // "Ẹ " and " ok", never the emoji's UTF-16 (D83D DE00).
    assert!(ops.contains("<FEFF1EB80020>") && ops.contains("<FEFF0020006F006B>"), "{ops}");
    assert!(!ops.contains("D83D"), "{ops}");
    let plain = w.shape("Ẹ ok").unwrap();
    let ops = String::from_utf8(w.show(&plain, 10.0, 0.0, 0.0).unwrap()).unwrap();
    assert!(ops.starts_with("/Span <</ActualText <FEFF1EB80020006F006B>>> BDC\n1 0 0 1 0 0 Tm"), "one span, as before: {ops}");
}

/// A reader that copies glyph by glyph and ignores /ActualText (pdf.js) reads कि as typed: the
/// i-sign, drawn before its consonant, gives क and the consonant ि.
#[test]
fn a_cluster_drawn_out_of_order_copies_in_typing_order() {
    let set = fonts_or_skip!("a_cluster_drawn_out_of_order_copies_in_typing_order");
    let mut w = UnicodeWriter::new(&set, &[]);
    let line = w.shape("नमस्ते किरण").unwrap();
    assert_eq!(copied(&line), "नमस्ते किरण", "{:?}", line.glyphs);
    assert!(line.glyphs.iter().all(|g| !g.text.is_empty()), "every glyph has text: {:?}", line.glyphs);
}
