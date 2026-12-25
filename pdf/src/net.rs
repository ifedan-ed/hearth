//! The network fetches signing makes: asking a time-stamping authority
//! for a timestamp (RFC 3161 over HTTP), and fetching the OCSP answers and
//! revocation lists that certificates name. All are bounded in time and
//! size; PdfCraft's sign crate never opens a socket itself, so this is the
//! whole of the engine's network use.

use std::io::Read;
use std::net::{IpAddr, Ipv4Addr};
use std::time::Duration;

use ureq::unversioned::resolver::{DefaultResolver, ResolvedSocketAddrs, Resolver};
use ureq::unversioned::transport::{DefaultConnector, NextTimeout};

/// How long one request may take, connecting included.
const TIMEOUT: Duration = Duration::from_secs(20);
/// The largest answer read: timestamps are a few kilobytes, CRLs rarely
/// more than a few hundred.
const MAX_BODY: u64 = 4 << 20;

fn config() -> ureq::config::Config {
    // No redirects: a revocation list address checked as public must not
    // hand the request on to another one.
    ureq::Agent::config_builder().timeout_global(Some(TIMEOUT)).http_status_as_error(true).max_redirects(0).build()
}

/// The agent for the timestamp authority, whose address is the server's
/// own setting (it may well be on its own network).
fn agent() -> ureq::Agent {
    config().into()
}

/// The agent for addresses a certificate names: it connects to public
/// addresses only.
fn public_agent() -> ureq::Agent {
    ureq::Agent::with_parts(config(), DefaultConnector::default(), PublicOnly(DefaultResolver::default()))
}

/// Resolves names as usual and refuses a host with any address that is
/// not public. It is the resolver the connection is made with, so the
/// addresses checked are the ones connected to: a name looked up once for
/// a check and again to connect can answer differently the second time.
#[derive(Debug)]
struct PublicOnly(DefaultResolver);

impl Resolver for PublicOnly {
    fn resolve(&self, uri: &ureq::http::Uri, config: &ureq::config::Config, timeout: NextTimeout) -> Result<ResolvedSocketAddrs, ureq::Error> {
        let addrs = self.0.resolve(uri, config, timeout)?;
        if addrs.iter().any(|a| !public(a.ip())) {
            return Err(ureq::Error::Io(std::io::Error::other("not a public address")));
        }
        Ok(addrs)
    }
}

/// Whether an address is on the open internet, by the rule Hearth's own
/// connections keep to (internal/netguard, Internet): not this machine, a
/// private or link-local network (a cloud's metadata service is
/// 169.254.169.254), a carrier's or a private network's, or a reserved block, nor
/// an IPv6 address that stands for such an IPv4 one or tunnels to one.
fn public(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v) => {
            let [a, b, c, _] = v.octets();
            let special = a == 0 || a >= 224 || (a == 100 && b & 0xC0 == 64) || (a == 192 && b == 0 && c == 0) || (a == 198 && b & 0xFE == 18);
            !(special || v.is_private() || v.is_loopback() || v.is_link_local())
        }
        IpAddr::V6(v) => match v.segments() {
            // IPv4-mapped (::ffff:a.b.c.d) and 6to4: judged by that address.
            [0, 0, 0, 0, 0, 0xffff, hi, lo] | [0x2002, hi, lo, ..] => public(IpAddr::V4(Ipv4Addr::from((u32::from(hi) << 16) | u32::from(lo)))),
            // Teredo and the documentation block.
            [0x2001, 0 | 0xdb8, ..] => false,
            // Global unicast is 2000::/3: all else is local, reserved,
            // multicast or a translator's prefix.
            [first, ..] => first & 0xe000 == 0x2000,
        },
    }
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
    let resp = public_agent().get(url).call().map_err(|e| format!("revocation list {url}: {e}"))?;
    let body = read_body(resp).map_err(|e| format!("revocation list {url}: {e}"))?;
    Ok(pem_to_der(&body).unwrap_or(body))
}

/// POSTs an OCSP request to a responder a certificate names (checked as
/// revocation list addresses are) and returns the DER answer.
pub fn ocsp(url: &str, request: &[u8]) -> Result<Vec<u8>, String> {
    if !allowed(url) {
        return Err(format!("not an http(s) OCSP responder: {url}"));
    }
    let resp = public_agent()
        .post(url)
        .header("Content-Type", "application/ocsp-request")
        .send(request)
        .map_err(|e| format!("OCSP responder {url}: {e}"))?;
    read_body(resp).map_err(|e| format!("OCSP responder {url}: {e}"))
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
    fn public_addresses_are_told_from_the_rest() {
        for ip in ["8.8.8.8", "193.0.6.139", "2a00:1450:4009:81f::200e", "::ffff:8.8.8.8", "2002:808:808::1"] {
            assert!(public(ip.parse().unwrap()), "{ip} is public");
        }
        for ip in [
            "127.0.0.1", "10.0.0.8", "172.17.0.1", "192.168.1.1", "169.254.169.254", "0.0.0.0", "255.255.255.255", "224.0.0.1", "::", "::1",
            "fe80::1", "fd00::1", "::ffff:127.0.0.1", "::ffff:169.254.169.254", "::ffff:6440:1", "64:ff9b::a9fe:a9fe", "2002:7f00:1::", "ff02::1", "2001:0:4136:e378::1", "2001:db8::1", "::127.0.0.1",
        ] {
            assert!(!public(ip.parse().unwrap()), "{ip} is not");
        }
    }

    #[test]
    fn only_http_urls_are_fetched() {
        assert!(crl("file:///etc/passwd").is_err());
        assert!(crl("ldap://example.org/cn=x").is_err());
        assert!(timestamp("ftp://x", b"").is_err());
        for url in ["http://127.0.0.1/x.crl", "http://10.1.2.3:8080/x.crl", "http://[::1]/x.crl", "http://localhost/x.crl", "http://[::ffff:169.254.169.254]/x"] {
            let err = crl(url).expect_err(url);
            assert!(err.contains("not a public address"), "{url}: {err}");
            assert!(ocsp(url, b"").expect_err(url).contains("not a public address"), "{url}");
        }
    }
}
