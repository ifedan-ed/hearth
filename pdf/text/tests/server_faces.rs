//! A letter the PDF's subset lacks, with the complete face of that same
//! font offered (PdfCraft's server_faces, patch 0021): the draft writes it
//! in that face, missing nothing and substituting nothing, as the save
//! does. Its own test binary, because the offered faces are kept for the
//! whole process and would change what the unit tests' substitution
//! cases expect.
//!
//! The face is Libertinus Serif from Typst's bundled fonts (typst/fonts,
//! SIL OFL), which abstract-typst.pdf embeds as a subset; the test reads
//! it from PDFCRAFT_TEST_FONTS and is skipped without it.

use hearth_pdf_text::Editor;

#[test]
fn a_letter_the_subset_lacks_comes_from_the_offered_complete_face() {
    let Some(fonts) = std::env::var_os("PDFCRAFT_TEST_FONTS") else {
        eprintln!("skipping: set PDFCRAFT_TEST_FONTS to Hearth's typst/fonts");
        return;
    };
    let path = format!("{}/testdata/abstract-typst.pdf", env!("CARGO_MANIFEST_DIR"));
    let e = Editor::open(std::fs::read(&path).unwrap()).unwrap();
    let blocks = e.blocks(0).unwrap();
    let b = blocks
        .iter()
        .enumerate()
        .find(|(_, b)| b.lines.iter().all(|l| l.base_font.contains("LibertinusSerif-Regular")) && b.text.split_whitespace().count() > 8)
        .map(|(i, b)| (i, b.text.clone()))
        .expect("a block set in Libertinus Serif Regular alone");
    let text = b.1.replacen(' ', " Žižek ", 1);

    // Before: the subset lacks Ž, which a stand-in would draw.
    let before = e.session(0, b.0).unwrap().draft(&text, &[], None).unwrap();
    assert!(before.missing.contains('Ž'), "missing {:?}", before.missing);

    // The server's complete face offered: nothing is missing or substituted.
    let bytes = std::fs::read(std::path::Path::new(&fonts).join("LibertinusSerif-Regular.otf")).unwrap();
    let (family, style) = pdfcraft_fonts::server_faces::add(bytes).unwrap();
    assert_eq!((family.as_str(), style.as_str()), ("Libertinus Serif", "Regular"));
    let after = e.session(0, b.0).unwrap().draft(&text, &[], None).unwrap();
    assert!(after.missing.is_empty() && after.substituted.is_none(), "missing {:?}, substituted {:?}", after.missing, after.substituted);
    assert!(after.complete);
    // The complete face's letters are runs of their own (another font
    // resource) within the row; the row reads as typed.
    let drawn: String = after.lines.iter().map(|l| l.text.as_str()).collect();
    assert!(drawn.contains("Žižek"), "{drawn:?}");
}
