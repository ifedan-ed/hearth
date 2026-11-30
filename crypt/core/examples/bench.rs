//! Native speed of the core, for docs/performance.md:
//!   cargo run --release --example bench
//! One thread. Stream sealing and opening over 256 MiB in 1 MiB chunks,
//! account creation and unlocking (Argon2id, 64 MiB, 3 passes), and key
//! wrapping and unwrapping (X-Wing).

use std::time::Instant;

use hearth_crypt::identity::Identity;
use hearth_crypt::stream::{self, Header, KeySource};
use hearth_crypt::{account, wrap};
use zeroize::Zeroizing;

fn main() {
    let total = 256usize << 20;
    let data: Vec<u8> = (0..total).map(|i| (i % 251) as u8).collect();
    let key = [7u8; 32];
    let t = Instant::now();
    let sealed = stream::encrypt(&key, Header::random(20).unwrap(), &data);
    let seal = t.elapsed().as_secs_f64();
    let t = Instant::now();
    let opened = stream::decrypt(KeySource::File(Zeroizing::new(key)), &sealed).unwrap();
    let open = t.elapsed().as_secs_f64();
    assert_eq!(opened.len(), total);
    let mib = (total >> 20) as f64;
    println!("stream seal: {:.0} MiB/s, open: {:.0} MiB/s ({} MiB, 1 MiB chunks)", mib / seal, mib / open, total >> 20);

    let t = Instant::now();
    let c = account::create("a passphrase").unwrap();
    println!("account create (incl. Argon2id 64 MiB x3): {:.0} ms", t.elapsed().as_secs_f64() * 1e3);
    let t = Instant::now();
    account::unlock(&c.public, &c.sealed_private, &c.pass_wrap, "a passphrase").unwrap();
    println!("account unlock: {:.0} ms", t.elapsed().as_secs_f64() * 1e3);

    let me = Identity::generate().unwrap();
    let public = me.public_bundle();
    let n = 200;
    let t = Instant::now();
    let wraps: Vec<_> = (0..n).map(|_| wrap::wrap(&public, &key, b"folder:1:gen:1").unwrap()).collect();
    let w = t.elapsed().as_secs_f64() / n as f64;
    let t = Instant::now();
    for x in &wraps {
        wrap::unwrap(&me, x, b"folder:1:gen:1").unwrap();
    }
    let u = t.elapsed().as_secs_f64() / n as f64;
    println!("wrap: {:.0} us, unwrap: {:.0} us (X-Wing)", w * 1e6, u * 1e6);
}
