//! Any bytes as a sealed stream: the header parser, the size rules, the
//! streaming decryptor (fed in two pieces at a fuzzed split) and the span
//! reader must refuse or open, never panic. A fixed key, so the fuzzer can
//! also reach chunk opening through inputs built from the seed corpus.
#![no_main]
use hearth_crypt::stream::{self, Decryptor, Header, KeySource, StreamKey};
use libfuzzer_sys::fuzz_target;
use zeroize::Zeroizing;

fuzz_target!(|data: &[u8]| {
    let split = data.first().copied().unwrap_or(0) as usize;
    let data = data.get(1..).unwrap_or(&[]);
    let _ = stream::decrypt(KeySource::File(Zeroizing::new([7; 32])), data);
    let _ = stream::decrypt(KeySource::Owner(Zeroizing::new([9; 32])), data);
    let mut d = Decryptor::new(KeySource::File(Zeroizing::new([7; 32])));
    let (a, b) = data.split_at(split.min(data.len()));
    if d.update(a).is_ok() && d.update(b).is_ok() {
        let _ = d.finish();
    }
    if let Ok(h) = Header::parse(data) {
        let n = data.len() as u64;
        if let Ok(plain) = stream::plain_size(n, h.exp(), h.len()) {
            assert_eq!(stream::sealed_size(plain, h.exp(), h.len()), Ok(n));
            let key = StreamKey::new(&[7; 32], h.clone());
            if let Ok(sp) = stream::span(plain, split as u64 * 97, 5000, h.exp(), h.len()) {
                let end = (sp.sealed_offset + sp.sealed_len) as usize;
                let _ = key.open_span(&sp, &data[sp.sealed_offset as usize..end]);
            }
        }
    }
});
