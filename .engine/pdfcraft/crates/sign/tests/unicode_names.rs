//! Visible signatures of signers named in other scripts: Yoruba with its dots and tones, Arabic,
//! Hebrew, Devanagari, Chinese, emoji, and hostile mixtures. A test binary of its own, as it
//! installs the Noto faces for the whole process ([`pdfcraft_fonts::unicode_text::install`]); the
//! other signing tests keep the bundled Inter alone. The faces come from `PDFCRAFT_TEST_FONTS`
//! (Hearth's typst/fonts); without it every test here says it is skipped.

use std::sync::{Arc, Once};

use pdfcraft_cos::{Document, Object};
use pdfcraft_sign::{Appearance, Certificate, DigitalId, Name, SignOptions, Status, Time, TrustStore, pkcs12, signatures};

fn data(name: &str) -> Vec<u8> {
    std::fs::read(format!("{}/tests/data/{name}", env!("CARGO_MANIFEST_DIR"))).unwrap()
}

/// One page and nothing else.
fn page() -> Vec<u8> {
    let objs: [&[u8]; 3] = [
        b"<< /Type /Catalog /Pages 2 0 R >>",
        b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
        b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 300] >>",
    ];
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
    out
}

fn open(b: &[u8]) -> Document {
    Document::open(Arc::new(b.to_vec())).unwrap()
}

/// Install Hearth's faces once; false (and a note) without the test fonts.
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

/// A digital ID whose certificate names `name`.
fn id_named(name: &str) -> DigitalId {
    let id = pkcs12::open(&data("ec-p256.p12"), "test").unwrap();
    let subject = Name::build(name, "", "", "signer@example.com", "NG");
    let cert = Certificate::self_signed(&subject, &id.key, Time::from_unix(1_700_000_000), 5, &[1]).unwrap();
    DigitalId { key: id.key, certificate: cert, chain: Vec::new(), friendly_name: None }
}

fn opts(reason: Option<&str>, location: Option<&str>) -> SignOptions {
    SignOptions {
        page: 0,
        rect: Some([20.0, 100.0, 280.0, 160.0]),
        reason: reason.map(Into::into),
        location: location.map(Into::into),
        date: "D:20261125120000+01'00'".into(),
        appearance: Appearance { reason: reason.is_some(), location: location.is_some(), ..Appearance::default() },
        ..SignOptions::default()
    }
}

/// Sign the page as `name`; the signature validates against its own certificate. Returns the file
/// and the appearance's /Font resources.
fn sign_valid(name: &str, o: &SignOptions) -> (Vec<u8>, pdfcraft_cos::Dict, Document) {
    let id = id_named(name);
    let signed = pdfcraft_sign::sign(&open(&page()), &id, o).unwrap_or_else(|e| panic!("{name}: {e}"));
    let doc = open(&signed);
    let trust = TrustStore { certs: vec![id.certificate.clone()] };
    let s = signatures(&doc, &signed, &trust).into_iter().find(|s| s.signed).unwrap();
    assert_eq!(s.status, Status::Valid, "{name}: {:?}", s.details);
    assert_eq!(s.signer.as_deref(), Some(name));
    let fonts = appearance_fonts(&doc);
    (signed, fonts, doc)
}

fn appearance_fonts(doc: &Document) -> pdfcraft_cos::Dict {
    let catalog = doc.get(doc.root().unwrap()).as_dict().cloned().unwrap();
    let form = doc.resolve(catalog.get(b"AcroForm").unwrap()).as_dict().cloned().unwrap();
    let fields = doc.resolve(form.get(b"Fields").unwrap()).as_array().cloned().unwrap();
    let field = doc.resolve(&fields[0]).as_dict().cloned().unwrap();
    let ap = doc.resolve(field.get(b"AP").unwrap()).as_dict().cloned().unwrap();
    let Object::Stream(s) = &*doc.resolve(ap.get(b"N").unwrap()) else { panic!("no normal appearance") };
    let res = doc.resolve(s.dict.get(b"Resources").unwrap()).as_dict().cloned().unwrap();
    doc.resolve(res.get(b"Font").unwrap()).as_dict().cloned().unwrap()
}

/// The `/BaseFont` of each font in `fonts`, without the subset tag.
fn families(doc: &Document, fonts: &pdfcraft_cos::Dict) -> Vec<String> {
    let mut out: Vec<String> = fonts
        .iter()
        .map(|(_, f)| {
            let d = doc.resolve(f).as_dict().cloned().unwrap();
            let base = String::from_utf8_lossy(d.name(b"BaseFont").unwrap()).into_owned();
            base.rsplit('+').next().unwrap().to_string()
        })
        .collect();
    out.sort();
    out
}

#[test]
fn a_yoruba_signer_signs_with_inter_subset() {
    if !faces() {
        return;
    }
    let name = "Adéṣọlá Ọlọ́rùn-Ẹ̀kọ́";
    let (signed, fonts, doc) = sign_valid(name, &opts(Some("Mo fọwọ́ sí i"), Some("Ìbàdàn")));
    assert_eq!(families(&doc, &fonts), ["Inter-Regular"], "one face for every line");
    // A subset, not Inter's 400 KB: the whole signed page stays small.
    assert!(signed.len() < 40_000, "{} bytes", signed.len());
}

#[test]
fn an_arabic_signer_signs_with_reason_and_location() {
    if !faces() {
        return;
    }
    let name = "محمد عبد الله";
    let (_, fonts, doc) = sign_valid(name, &opts(Some("أوافق على هذه الوثيقة"), Some("لاغوس، نيجيريا")));
    assert_eq!(families(&doc, &fonts), ["IBMPlexSansArabic-Regular", "Inter-Regular"]);
}

#[test]
fn signers_in_other_scripts_sign() {
    if !faces() {
        return;
    }
    for name in ["王芳", "דוד כהן", "प्रिया शर्मा", "Ada 😀", "👩🏽‍💻 Ngozi 🇳🇬"] {
        sign_valid(name, &opts(None, None));
    }
}

#[test]
fn hostile_names_sign_or_are_refused_cleanly() {
    if !faces() {
        return;
    }
    // Right to left with numbers and a Latin word in it.
    sign_valid("محمد 2026 بن Smith ١٢٣", &opts(None, None));
    // Every script at once.
    sign_valid("Ọlá 王 שלום नमस्ते محمد 😀", &opts(Some("Ọlá 王 محمد"), None));
    // Very long: shrunk and wrapped, still signed.
    let long = "عبد الرحمن Adéṣọlá ".repeat(40);
    sign_valid(long.trim(), &opts(None, None));
    // Direction controls and joiners in odd places.
    sign_valid("\u{202E}Ada\u{202C} \u{200D}محمد\u{200F}", &opts(None, None));
    // A script none of the faces has: refused before anything is written, naming it.
    let id = id_named("สมชาย");
    let err = pdfcraft_sign::sign(&open(&page()), &id, &opts(None, None)).unwrap_err().to_string();
    assert!(err.contains("U+0E2A") && err.contains("the signer's name") && err.contains("sign without a visible appearance"), "{err}");
    // Invisible, the same signer signs.
    let invisible = SignOptions { rect: None, ..opts(None, None) };
    pdfcraft_sign::sign(&open(&page()), &id, &invisible).unwrap();
    // Too long for any appearance.
    let id = id_named(&"ọ".repeat(5000));
    let err = pdfcraft_sign::sign(&open(&page()), &id, &opts(None, None)).unwrap_err().to_string();
    assert!(err.contains("too long"), "{err}");
}
