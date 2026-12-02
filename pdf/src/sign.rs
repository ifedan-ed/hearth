//! `hearth_sign` and `hearth_dss`: certificate signatures at the PAdES
//! levels PdfCraft's automation table does not reach on its own.
//!
//! PdfCraft's engine signs (PAdES B-B, `ETSI.CAdES.detached`), embeds an
//! RFC 3161 signature timestamp through a transport the caller gives it
//! (B-T), writes a document security store with certificates and
//! revocation evidence (B-LT), and appends document timestamps (B-LTA).
//! This module is that caller: it opens the file, fetches the timestamp
//! and the revocation lists, and chains the three incremental updates.
//! Every update is incremental, so earlier signatures stay intact.

use std::cell::RefCell;
use std::path::{Component, Path, PathBuf};
use std::sync::Arc;

use pdfcraft_engine::sign::{self, Certificate, DigitalId};
use pdfcraft_engine::{Session, SignOptions};
use serde_json::{Value, json};

use crate::net;

/// A path inside the job folder: relative, no `..`, no root.
pub(crate) fn inside(root: &Path, rel: &str) -> Result<PathBuf, String> {
    let p = Path::new(rel);
    if rel.is_empty() || p.components().any(|c| !matches!(c, Component::Normal(_))) {
        return Err(format!("{rel:?}: paths must stay inside the job folder"));
    }
    Ok(root.join(p))
}

fn read(root: &Path, a: &Value, key: &str) -> Result<Vec<u8>, String> {
    let rel = a[key].as_str().ok_or_else(|| format!("{key} is required"))?;
    std::fs::read(inside(root, rel)?).map_err(|e| format!("{rel}: {e}"))
}

/// A timestamp authority reached over HTTP. It keeps each answer, so the
/// authority's own certificates (inside the token) can go into the
/// document security store afterwards.
struct HttpTsa {
    url: String,
    answers: RefCell<Vec<Vec<u8>>>,
}

impl sign::TimestampAuthority for HttpTsa {
    fn timestamp(&self, request: &[u8]) -> Result<Vec<u8>, sign::SignError> {
        let answer = net::timestamp(&self.url, request).map_err(sign::SignError::Crypto)?;
        self.answers.borrow_mut().push(answer.clone());
        Ok(answer)
    }
}

impl HttpTsa {
    /// The certificates carried in every token received so far.
    fn certificates(&self) -> Vec<Certificate> {
        let mut out = Vec::new();
        for answer in self.answers.borrow().iter() {
            // TimeStampResp ::= SEQUENCE { status, timeStampToken ContentInfo }
            let token = sign::der::Tlv::parse_all(answer).ok().and_then(|t| t.children().ok()).and_then(|c| c.get(1).map(|t| t.raw.to_vec()));
            if let Some(token) = token {
                out.extend(sign::timestamp::token_certs(&token));
            }
        }
        out
    }
}

/// The signature's picture: exactly one of `image` (a PNG or JPEG in the
/// job folder), `text` (typed, drawn in PdfCraft's script face) or
/// `strokes` (a drawing: lines of [x, y] points, y up, the pad 1 wide).
fn graphic(root: &Path, g: &Value) -> Result<Option<sign::Graphic>, String> {
    let Some(o) = g.as_object() else { return Ok(None) };
    if o.len() != 1 {
        return Err("graphic takes exactly one of image, text or strokes".into());
    }
    if let Some(rel) = o.get("image").and_then(Value::as_str) {
        let file = std::fs::File::open(inside(root, rel)?).map_err(|e| format!("{rel}: {e}"))?;
        return Ok(Some(pdfcraft_engine::SignatureImage::read(file).map_err(|e| e.to_string())?.graphic()));
    }
    if let Some(text) = o.get("text").and_then(Value::as_str) {
        if let Some(c) = pdfcraft_engine::script_missing(text) {
            return Err(format!("the signature face cannot draw {c:?}; type it in Latin, Greek or Cyrillic letters, or draw it"));
        }
        return pdfcraft_engine::typed_signature_graphic(text).map(Some).ok_or_else(|| "nothing in the typed signature can be drawn".to_string());
    }
    if let Some(strokes) = o.get("strokes") {
        let strokes: Vec<Vec<[f64; 2]>> = serde_json::from_value(strokes.clone()).map_err(|e| format!("graphic.strokes: {e}"))?;
        return Ok(Some(sign::Graphic::Strokes(strokes)));
    }
    Err("graphic takes exactly one of image, text or strokes".into())
}

/// What a visible signature shows besides the picture.
fn appearance(a: &Value) -> sign::Appearance {
    let mut shown = sign::Appearance::default();
    let flag = |k: &str, d: bool| a[k].as_bool().unwrap_or(d);
    shown.name = flag("name", shown.name);
    shown.date = flag("date", shown.date);
    shown.reason = flag("reason", shown.reason);
    shown.location = flag("location", shown.location);
    shown.distinguished_name = flag("distinguished_name", shown.distinguished_name);
    shown.labels = flag("labels", shown.labels);
    shown
}

fn open(session: &mut Session, name: &str, bytes: Vec<u8>) -> Result<pdfcraft_engine::DocId, String> {
    session.open(name, None, Arc::new(bytes), None).map_err(|e| e.to_string())
}

/// Refuses a dynamic XFA form, whose pages a viewer lays out from the
/// form. Opening one lays it out (the engine's own layout, an appended
/// revision), and a signature signs that: the file then carries the
/// engine's laid-out pages as page content, which blanks or redraws them
/// for every viewer. Hearth's Signing (internal/signing, ErrDynamicXFA)
/// and the PDF workspace refuse such a form before they get here; the
/// engine refuses too, so no caller (the fidelity harness's sign
/// operation called it directly) signs one by going round them. The
/// message starts with Hearth's code for it.
fn refuse_dynamic_xfa(session: &Session, doc: pdfcraft_engine::DocId) -> Result<(), String> {
    let dynamic = session.get(doc).is_some_and(|d| d.info.xfa == Some(pdfcraft_render::Xfa::Dynamic));
    if dynamic {
        return Err("xfa_dynamic: this is a dynamic XFA form: it can be read, not signed (signing would blank its pages for most viewers)".into());
    }
    Ok(())
}

/// `hearth_sign`: a PAdES B-B signature, or B-T with `tsa`. Arguments:
/// - `path`, `out`: the document and where the signed file goes;
/// - `id`, `password`: a PKCS#12 digital ID in the job folder;
/// - `field` (an empty signature field) or `page` (1-based) with `rect`
///   ([x0, y0, x1, y1] in PDF user space, origin bottom-left); neither
///   gives an invisible signature;
/// - `reason`, `location`, `contact`, `certify` (1 no changes, 2 form
///   filling, 3 also comments), `graphic`, `appearance`;
/// - `tsa`: the timestamp authority's URL.
///
/// The certificates involved (the signer's chain and the authority's) are
/// written next to `out` as `<out>.cert<n>.der` and listed in the answer,
/// for `hearth_ltv`.
///
/// Long-term validation is a second step on purpose: revocation evidence
/// must be newer than the signature (validators check its freshness
/// against the timestamp), so it is gathered once the signature exists,
/// and Hearth can issue its own certificate authority's revocation list
/// in between.
pub fn sign(root: &Path, a: &Value) -> Result<Value, String> {
    let bytes = read(root, a, "path")?;
    let out_rel = a["out"].as_str().ok_or("out is required")?;
    let out = inside(root, out_rel)?;
    let id: DigitalId = sign::pkcs12::open(&read(root, a, "id")?, a["password"].as_str().unwrap_or("")).map_err(|e| match e {
        sign::SignError::WrongPassword => "the digital ID's password is wrong".to_string(),
        e => e.to_string(),
    })?;
    let page = a["page"].as_u64().unwrap_or(1).max(1) as usize - 1;
    let rect = match a["rect"].as_array() {
        Some(r) if r.len() == 4 => {
            let n: Vec<f64> = r.iter().map(|v| v.as_f64().unwrap_or(0.0)).collect();
            let u = [n[0].min(n[2]), n[1].min(n[3]), n[0].max(n[2]), n[1].max(n[3])];
            if u[2] - u[0] < 4.0 || u[3] - u[1] < 4.0 {
                return Err("the signature rectangle is too small".into());
            }
            Some(u)
        }
        Some(_) => return Err("rect is [x0, y0, x1, y1]".into()),
        None => None,
    };
    let field = a["field"].as_str().map(str::to_string);
    let visible = rect.is_some() || field.is_some();
    let certify = match a["certify"].as_u64() {
        None => None,
        Some(n @ 1..=3) => Some(n as u8),
        Some(_) => return Err("certify is 1, 2 or 3".into()),
    };
    let graphic = if visible { graphic(root, &a["graphic"])? } else { None };
    let opts = SignOptions {
        field,
        page,
        rect,
        reason: a["reason"].as_str().map(str::to_string),
        location: a["location"].as_str().map(str::to_string),
        contact: a["contact"].as_str().map(str::to_string),
        certify,
        appearance: if visible { appearance(&a["appearance"]) } else { sign::Appearance::default() },
        graphic,
        ..SignOptions::default()
    };
    let tsa = a["tsa"].as_str().filter(|u| !u.is_empty()).map(|url| HttpTsa { url: url.to_string(), answers: RefCell::new(Vec::new()) });
    let name = out.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();

    let mut session = Session::new();
    let doc = open(&mut session, &name, bytes)?;
    refuse_dynamic_xfa(&session, doc)?;
    let signed = match &tsa {
        Some(t) => session.sign_with_timestamp(doc, &id, opts, t),
        None => session.sign(doc, &id, opts),
    }
    .map_err(|e| e.to_string())?;
    std::fs::write(&out, signed.as_ref()).map_err(|e| format!("{out_rel}: {e}"))?;

    let mut certs: Vec<Certificate> = std::iter::once(id.certificate.clone()).chain(id.chain.iter().cloned()).collect();
    if let Some(t) = &tsa {
        certs.extend(t.certificates());
    }
    let mut written = Vec::new();
    let mut seen = std::collections::HashSet::new();
    for c in certs.iter().filter(|c| seen.insert(c.raw.clone())) {
        let rel = format!("{out_rel}.cert{}.der", written.len() + 1);
        std::fs::write(inside(root, &rel)?, &c.raw).map_err(|e| format!("{rel}: {e}"))?;
        written.push(rel);
    }
    Ok(json!({
        "path": out_rel,
        "bytes": signed.len(),
        "level": if tsa.is_some() { "B-T" } else { "B-B" },
        "signer": id.certificate.display_name(),
        "certs": written,
    }))
}

/// `hearth_ltv`: makes the document's signatures verifiable for the long
/// term (PAdES B-LT) by adding a document security store, then optionally
/// a document timestamp over everything (B-LTA). Arguments:
/// - `path`, `out`;
/// - `certs`, `crls`, `ocsps`: DER files in the job folder (the
///   certificates `hearth_sign` listed, Hearth's own revocation list);
/// - `fetch`: also fetch, for every certificate whose issuer is known, an
///   OCSP answer, or else the revocation lists it names;
/// - `archive` with `tsa`: the document timestamp.
///
/// The certificates of every signature already in the file are added to
/// those given, so a document signed by several people gets evidence for
/// all of them.
pub fn ltv(root: &Path, a: &Value) -> Result<Value, String> {
    let bytes = read(root, a, "path")?;
    let out_rel = a["out"].as_str().ok_or("out is required")?;
    let out = inside(root, out_rel)?;
    let files = |key: &str| -> Result<Vec<Vec<u8>>, String> {
        a[key].as_array().map(|l| l.iter().filter_map(Value::as_str).map(|rel| std::fs::read(inside(root, rel)?).map_err(|e| format!("{rel}: {e}"))).collect()).unwrap_or(Ok(Vec::new()))
    };
    let mut certs: Vec<Certificate> = Vec::new();
    let mut add = |c: Certificate| {
        if !certs.iter().any(|k| k.raw == c.raw) {
            certs.push(c);
        }
    };
    for raw in files("certs")? {
        add(Certificate::parse(&raw).map_err(|e| format!("a certificate given: {e}"))?);
    }
    let name = out.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();
    let mut session = Session::new();
    let doc = open(&mut session, &name, bytes)?;
    if let Some(d) = session.get(doc) {
        for s in d.signatures.iter().filter(|s| s.signed) {
            for c in s.certificate.iter().chain(s.chain.iter()) {
                add(c.clone());
            }
        }
    }

    let mut ev = sign::dss::Evidence { certs: certs.iter().map(|c| c.raw.clone()).collect(), crls: files("crls")?, ocsps: files("ocsps")? };
    let mut notes = Vec::new();
    if a["fetch"].as_bool().unwrap_or(false) {
        fetch(&certs, &mut ev, &mut notes);
    }
    let mut stamped = session.embed_ltv(doc, &ev).map_err(|e| e.to_string())?;
    let mut level = "B-LT";
    if a["archive"].as_bool().unwrap_or(false) {
        let url = a["tsa"].as_str().filter(|u| !u.is_empty()).ok_or("archive needs tsa")?;
        let tsa = HttpTsa { url: url.to_string(), answers: RefCell::new(Vec::new()) };
        let doc = open(&mut session, &name, stamped.as_ref().clone())?;
        stamped = session.timestamp_document(doc, &tsa, String::new()).map_err(|e| e.to_string())?;
        level = "B-LTA";
    }
    std::fs::write(&out, stamped.as_ref()).map_err(|e| format!("{out_rel}: {e}"))?;
    Ok(json!({
        "path": out_rel,
        "bytes": stamped.len(),
        "level": level,
        "certs": ev.certs.len(),
        "crls": ev.crls.len(),
        "ocsps": ev.ocsps.len(),
        "notes": notes,
    }))
}

/// Fetches revocation evidence for every certificate that is not a root:
/// an OCSP answer when the issuer is known and the certificate names a
/// responder (answers are made on request, so always newer than the
/// signature), otherwise its revocation lists. An answer is kept only when
/// it parses and speaks for that certificate (signed by its issuer where
/// the issuer is known), so nothing else a URL returns ends up in the
/// document.
fn fetch(certs: &[Certificate], ev: &mut sign::dss::Evidence, notes: &mut Vec<String>) {
    use sign::revocation::{CertificateList, OcspResponse, RevocationStatus};
    let at = sign::Time::from_unix(now());
    for c in certs.iter().filter(|c| !c.is_self_signed()) {
        let issuer = certs.iter().find(|i| i.subject.raw == c.issuer.raw && c.signed_by(&i.public_key));
        if let Some(i) = issuer {
            let mut answered = false;
            for url in &c.ocsp_urls {
                match net::ocsp(url, &ocsp_request(c, i)) {
                    Ok(der) if OcspResponse::parse(&der).is_ok_and(|r| r.check(c, i, at) != RevocationStatus::Unknown) => {
                        if !ev.ocsps.contains(&der) {
                            ev.ocsps.push(der);
                        }
                        answered = true;
                        break;
                    }
                    Ok(_) => notes.push(format!("{url}: no usable answer for {}", c.display_name())),
                    Err(e) => notes.push(e),
                }
            }
            if answered {
                continue;
            }
        }
        for url in &c.crl_urls {
            match net::crl(url) {
                Ok(der) => {
                    // With the issuer at hand the list must verify under its key
                    // and cover the certificate; a cross-signed certificate's
                    // issuer may be outside the set, and then the list must at
                    // least parse and be issued under that issuer's name.
                    let ok = CertificateList::parse(&der).is_ok_and(|l| match issuer {
                        Some(i) => l.check(c, i, at) != RevocationStatus::Unknown,
                        None => l.issuer_raw == c.issuer.raw && l.this_update <= at && l.next_update.is_none_or(|n| at <= n),
                    });
                    if !ok {
                        notes.push(format!("{url}: not a current revocation list from {}'s issuer", c.display_name()));
                    } else if !ev.crls.contains(&der) {
                        ev.crls.push(der);
                    }
                }
                Err(e) => notes.push(e),
            }
        }
    }
}

/// An OCSP request (RFC 6960 §4.1.1) for one certificate, its CertID
/// hashed with SHA-1 as responders universally accept.
fn ocsp_request(cert: &Certificate, issuer: &Certificate) -> Vec<u8> {
    let id = sign::revocation::CertId::build(cert, issuer, sign::DigestAlg::Sha1);
    // AlgorithmIdentifier { id-sha1, NULL }
    let alg = der(0x30, &[der(0x06, &[0x2b, 0x0e, 0x03, 0x02, 0x1a]), vec![0x05, 0x00]].concat());
    let cert_id = der(0x30, &[alg, der(0x04, &id.issuer_name_hash), der(0x04, &id.issuer_key_hash), der(0x02, &id.serial)].concat());
    let request = der(0x30, &cert_id);
    let tbs = der(0x30, &der(0x30, &request));
    der(0x30, &tbs)
}

/// One DER element: tag, definite length, content.
fn der(tag: u8, content: &[u8]) -> Vec<u8> {
    let mut out = vec![tag];
    let n = content.len();
    if n < 0x80 {
        out.push(n as u8);
    } else {
        let len: Vec<u8> = n.to_be_bytes().into_iter().skip_while(|b| *b == 0).collect();
        out.push(0x80 | len.len() as u8);
        out.extend(len);
    }
    out.extend_from_slice(content);
    out
}

fn now() -> i64 {
    std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|d| d.as_secs() as i64).unwrap_or(0)
}

/// `hearth_dss`: how many certificates, revocation lists and OCSP answers
/// the file's document security store holds, and for how many signatures
/// (VRI entries). `path` names the file.
pub fn dss(root: &Path, a: &Value) -> Result<Value, String> {
    let bytes = read(root, a, "path")?;
    let doc = pdfcraft_cos::Document::open(Arc::new(bytes)).map_err(|e| e.to_string())?;
    let Some(catalog) = doc.root() else { return Ok(json!({ "present": false })) };
    let store = doc.get(catalog).as_dict().and_then(|c| c.get(b"DSS").cloned()).map(|d| doc.resolve(&d)).and_then(|d| d.as_dict().cloned());
    let Some(store) = store else { return Ok(json!({ "present": false })) };
    let count = |key: &[u8]| store.get(key).map(|o| doc.resolve(o)).and_then(|o| o.as_array().map(Vec::len)).unwrap_or(0);
    let vri = store.get(b"VRI").map(|o| doc.resolve(o)).and_then(|o| o.as_dict().map(|d| d.len())).unwrap_or(0);
    Ok(json!({ "present": true, "certs": count(b"Certs"), "crls": count(b"CRLs"), "ocsps": count(b"OCSPs"), "vri": vri }))
}

#[cfg(test)]
mod tests {
    use std::sync::Arc;

    use pdfcraft_engine::Session;

    use super::refuse_dynamic_xfa;

    /// A dynamic XFA form is refused before anything is signed; a static
    /// PDF passes.
    #[test]
    fn a_dynamic_xfa_form_is_refused_and_a_plain_pdf_is_not() {
        let mut session = Session::new();
        let form = pdfcraft_xfa::fixtures::shell(&pdfcraft_xfa::fixtures::template(1));
        let doc = session.open("form.pdf", None, Arc::new(form), None).expect("opens");
        let err = refuse_dynamic_xfa(&session, doc).expect_err("a dynamic form is refused");
        assert!(err.starts_with("xfa_dynamic:"), "{err}");
        let bytes = session.create_blank(612.0, 792.0, 1).expect("a plain PDF");
        let plain = session.open("plain.pdf", None, bytes, None).expect("opens");
        assert!(refuse_dynamic_xfa(&session, plain).is_ok());
    }
}
