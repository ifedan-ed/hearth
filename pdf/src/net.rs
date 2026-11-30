//! The network fetches signing makes: asking a time-stamping authority
//! for a timestamp (RFC 3161 over HTTP), and fetching the OCSP answers and
//! revocation lists that certificates name. All are bounded in time and
//! size; PdfCraft's sign crate never opens a socket itself, so this is the
//! whole of the engine's network use.

use std::io::Read;
use std::time::Duration;

/// How long one request may take, connecting included.
const TIMEOUT: Duration = Duration::from_secs(20);
/// The largest answer read: timestamps are a few kilobytes, CRLs rarely
/// more than a few hundred.
const MAX_BODY: u64 = 4 << 20;

fn agent() -> ureq::Agent {
    // No redirects: a revocation list address checked as public must not
    // hand the request on to another one.
    ureq::Agent::config_builder().timeout_global(Some(TIMEOUT)).http_status_as_error(true).max_redirects(0).build().into()
}

/// Only http and https: a URL inside a certificate is data from whoever
/// issued it, and nothing else may be fetched on its say-so.
fn allowed(url: &str) -> bool {
    url.starts_with("http://") || url.starts_with("https://")
}

fn read_body(resp: ureq::http::Response<ureq::Body>) -> Result<Vec<u8>, String> {
    let mut out = Vec::new();
    resp.into_body().into_reader().take(MAX_BODY + 1).read_to_end(&mut out).map_err(|e| e.to_string())?;
    if out.len() as u64 > MAX_BODY {
        return Err("the answer is larger than 4 MB".into());
    }
    Ok(out)
}

/// POSTs a DER timestamp request to `url` and returns the DER response.
pub fn timestamp(url: &str, request: &[u8]) -> Result<Vec<u8>, String> {
    if !allowed(url) {
        return Err(format!("the timestamp authority's address must be http or https: {url}"));
    }
    let resp = agent()
        .post(url)
        .header("Content-Type", "application/timestamp-query")
        .send(request)
        .map_err(|e| format!("timestamp authority {url}: {e}"))?;
    read_body(resp).map_err(|e| format!("timestamp authority {url}: {e}"))
}

/// GETs a revocation list (DER, or PEM which is turned into DER). The
/// address comes from a certificate, which anyone can make: a host that
/// resolves to a private, loopback or link-local address is refused, so a
/// signer cannot point the server at its own network (and the caller
/// embeds only answers that parse as a list signed by the issuer).
pub fn crl(url: &str) -> Result<Vec<u8>, String> {
    if !allowed(url) {
        return Err(format!("not an http(s) revocation list: {url}"));
    }
    public_host(url)?;
    let resp = agent().get(url).call().map_err(|e| format!("revocation list {url}: {e}"))?;
    let body = read_body(resp).map_err(|e| format!("revocation list {url}: {e}"))?;
    Ok(pem_to_der(&body).unwrap_or(body))
}

/// POSTs an OCSP request to a responder a certificate names (checked as
/// revocation list addresses are) and returns the DER answer.
pub fn ocsp(url: &str, request: &[u8]) -> Result<Vec<u8>, String> {
    if !allowed(url) {
        return Err(format!("not an http(s) OCSP responder: {url}"));
    }
    public_host(url)?;
    let resp = agent()
        .post(url)
        .header("Content-Type", "application/ocsp-request")
        .send(request)
        .map_err(|e| format!("OCSP responder {url}: {e}"))?;
    read_body(resp).map_err(|e| format!("OCSP responder {url}: {e}"))
}

/// Refuses a URL whose host resolves to an address that is not public.
fn public_host(url: &str) -> Result<(), String> {
    use std::net::{IpAddr, ToSocketAddrs};
    let rest = url.split_once("://").map(|(_, r)| r).unwrap_or(url);
    let authority = rest.split(['/', '?', '#']).next().unwrap_or("");
    let authority = authority.rsplit_once('@').map(|(_, h)| h).unwrap_or(authority);
    let default = if url.starts_with("https://") { 443 } else { 80 };
    let target = if authority.starts_with('[') || authority.matches(':').count() == 1 {
        authority.to_string()
    } else {
        format!("{authority}:{default}")
    };
    let addrs: Vec<_> = target.to_socket_addrs().map_err(|e| format!("revocation list {url}: {e}"))?.collect();
    let private = |ip: IpAddr| match ip {
        IpAddr::V4(v) => v.is_private() || v.is_loopback() || v.is_link_local() || v.is_unspecified() || v.is_broadcast() || v.octets()[0] == 100 && v.octets()[1] & 0xC0 == 64,
        IpAddr::V6(v) => v.is_loopback() || v.is_unspecified() || (v.segments()[0] & 0xfe00) == 0xfc00 || (v.segments()[0] & 0xffc0) == 0xfe80 || v.to_ipv4_mapped().is_some_and(|m| m.is_private() || m.is_loopback()),
    };
    if addrs.is_empty() || addrs.iter().any(|a| private(a.ip())) {
        return Err(format!("revocation list {url}: not a public address"));
    }
    Ok(())
}

/// The DER inside a PEM block ("-----BEGIN X509 CRL-----"), if it is one.
fn pem_to_der(body: &[u8]) -> Option<Vec<u8>> {
    let text = std::str::from_utf8(body).ok()?;
    let start = text.find("-----BEGIN")?;
    let after = &text[start..];
    let first = after.find('\n')?;
    let end = after.find("-----END")?;
    let b64: String = after[first..end].chars().filter(|c| !c.is_whitespace()).collect();
    decode_base64(&b64)
}

/// A plain base64 decoder (the standard alphabet with padding), enough for
/// PEM; not worth a dependency.
fn decode_base64(s: &str) -> Option<Vec<u8>> {
    let val = |c: u8| -> Option<u32> {
        Some(match c {
            b'A'..=b'Z' => c - b'A',
            b'a'..=b'z' => c - b'a' + 26,
            b'0'..=b'9' => c - b'0' + 52,
            b'+' => 62,
            b'/' => 63,
            _ => return None,
        } as u32)
    };
    let bytes = s.trim_end_matches('=').as_bytes();
    let mut out = Vec::with_capacity(bytes.len() * 3 / 4);
    let (mut acc, mut bits) = (0u32, 0u32);
    for &c in bytes {
        acc = (acc << 6) | val(c)?;
        bits += 6;
        if bits >= 8 {
            bits -= 8;
            out.push((acc >> bits) as u8);
            acc &= (1 << bits) - 1;
        }
    }
    Some(out)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn pem_becomes_der() {
        let pem = b"-----BEGIN X509 CRL-----\nAAEC\nAwQ=\n-----END X509 CRL-----\n";
        assert_eq!(pem_to_der(pem), Some(vec![0, 1, 2, 3, 4]));
        assert_eq!(pem_to_der(b"\x30\x03"), None);
    }

    #[test]
    fn only_http_urls_are_fetched() {
        assert!(crl("file:///etc/passwd").is_err());
        assert!(crl("ldap://example.org/cn=x").is_err());
        assert!(timestamp("ftp://x", b"").is_err());
        assert!(crl("http://127.0.0.1/x.crl").is_err());
        assert!(crl("http://10.1.2.3:8080/x.crl").is_err());
        assert!(crl("http://[::1]/x.crl").is_err());
        assert!(crl("http://localhost/x.crl").is_err());
    }
}
