//! Known-answer test vectors (crypt/vectors/*.json): fixed inputs, fixed
//! "random" bytes, and the exact outputs. The server's Go tests read the
//! stream vectors too, so both implementations stay byte-for-byte the same.
//!
//! `HEARTH_WRITE_VECTORS=1 cargo test vectors` writes the files; a plain
//! run checks that the code still makes exactly what is committed, and that
//! every vector opens again.

use std::path::PathBuf;

use serde_json::{Value, json};

use crate::account::{self, Cost};
use crate::identity::Identity;
use crate::metadata::{self, Draft, Member};
use crate::prim::{self, hex, unhex};
use crate::stream::{self, Header, KeySource};
use crate::talk::{self, Head};
use crate::wrap;

/// Deterministic bytes: SHA-256(label || counter), concatenated. Only for
/// vectors; never a source of keys in real use.
fn det(label: &str, n: usize) -> Vec<u8> {
    let mut out = Vec::new();
    let mut i = 0u32;
    while out.len() < n {
        out.extend_from_slice(&prim::sha256(&[label.as_bytes(), &i.to_be_bytes()].concat()));
        i += 1;
    }
    out.truncate(n);
    out
}

fn det32(label: &str) -> [u8; 32] {
    prim::array(&det(label, 32)).unwrap()
}

/// The vectors' plaintext of length n: byte i is i mod 251 (a prime, so no
/// chunk repeats another).
pub fn pattern(n: usize) -> Vec<u8> {
    (0..n).map(|i| (i % 251) as u8).collect()
}

fn stream_vectors() -> Value {
    let mut out = Vec::new();
    let mut cases: Vec<(u8, usize, bool)> = Vec::new();
    for keyed in [false, true] {
        for n in [0, 1, 4095, 4096, 4097, 3 * 4096 + 5] {
            cases.push((12, n, keyed));
        }
    }
    cases.push((20, (1 << 20) + 1, false));
    cases.push((20, 1000, true));
    for (exp, n, keyed) in cases {
        let name = format!("e{exp}-n{n}-{}", if keyed { "keyed" } else { "plain" });
        let file_key = det32(&format!("{name} file key"));
        let salt: [u8; 16] = prim::array(&det(&format!("{name} salt"), 16)).unwrap();
        let (header, keyed_json) = if keyed {
            let key_id: [u8; 16] = prim::array(&det(&format!("{name} key id"), 16)).unwrap();
            let owner = det32(&format!("{name} owner key"));
            let nonce: [u8; 12] = prim::array(&det(&format!("{name} wrap nonce"), 12)).unwrap();
            let h = Header::new_keyed(exp, &salt, &key_id, &owner, &file_key, &nonce).unwrap();
            (h, json!({"keyId": hex(&key_id), "ownerKey": hex(&owner), "wrapNonce": hex(&nonce)}))
        } else {
            (Header::new(exp, &salt).unwrap(), Value::Null)
        };
        let payload = stream::payload_key(&file_key, &header);
        let sealed = stream::encrypt(&file_key, header, &pattern(n));
        out.push(json!({
            "name": name, "exp": exp, "plaintextLen": n, "fileKey": hex(&file_key), "salt": hex(&salt),
            "keyed": keyed_json, "payloadKey": hex(payload.as_ref()), "sealedLen": sealed.len(),
            "sealedSha256": hex(&prim::sha256(&sealed)),
            "sealedHex": if sealed.len() <= 70_000 { Value::String(hex(&sealed)) } else { Value::Null },
        }));
    }
    json!({"about": "Sealed stream v1 (docs/encryption.md). Plaintext byte i is i mod 251.", "vectors": out})
}

fn identity(label: &str) -> Identity {
    Identity::from_seeds(&det32(&format!("{label} x-wing seed")), &det32(&format!("{label} ed25519 seed")))
}

fn wrap_vectors() -> Value {
    let id = identity("alice");
    let key = det32("folder key");
    let context = metadata::wrap_context("4711", 1);
    let rnd: [u8; 64] = prim::array(&det("wrap randomness", 64)).unwrap();
    let wrapped = wrap::wrap_with_randomness(&id.public_bundle(), &key, &context, &rnd).unwrap();
    json!({"about": "X-Wing key wrap v1 (docs/encryption.md).", "vectors": [{
        "privateBundle": hex(&id.private_bundle()), "publicBundle": hex(&id.public_bundle()),
        "fingerprint": hex(&id.fingerprint()), "key": hex(&key), "context": String::from_utf8(context).unwrap(),
        "randomness": hex(&rnd), "wrapped": hex(&wrapped),
    }]})
}

fn metadata_vectors() -> Value {
    let alice = identity("alice");
    let bob = identity("bob");
    let key = det32("folder key");
    let ctx = metadata::wrap_context("4711", 1);
    let wrap_for = |id: &Identity, label: &str| {
        let rnd: [u8; 64] = prim::array(&det(label, 64)).unwrap();
        base64_of(&wrap::wrap_with_randomness(&id.public_bundle(), &key, &ctx, &rnd).unwrap())
    };
    let draft = Draft {
        folder: "4711".into(),
        counter: 3,
        generation: 1,
        members: vec![
            Member { user: "alice".into(), fp: hex(&alice.fingerprint()), write: true, key: wrap_for(&alice, "wrap alice") },
            Member { user: "bob".into(), fp: hex(&bob.fingerprint()), write: false, key: wrap_for(&bob, "wrap bob") },
        ],
    };
    let entries = r#"{"entries":{"0123456789abcdef0123456789abcdef":{"name":"Report.pdf","parent":"","dir":false,"key":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","size":123,"mime":"application/pdf","mtime":1764000000}}}"#;
    let nonce: [u8; 12] = prim::array(&det("metadata nonce", 12)).unwrap();
    let env = metadata::seal_with_nonce(&draft, entries, &key, &alice, &nonce).unwrap();
    json!({"about": "Folder metadata v1 (docs/encryption.md). Alice signs; Bob reads. signerPublic is base64 (with padding), other keys hex.", "vectors": [{
        "signerPrivate": hex(&alice.private_bundle()), "signerPublic": base64_of(&alice.public_bundle()),
        "folder": "4711", "counter": 3,
        "readerPrivate": hex(&bob.private_bundle()), "readerPublic": hex(&bob.public_bundle()),
        "folderKey": hex(&key), "draft": serde_json::to_value(&draft).unwrap(), "entries": entries,
        "nonce": hex(&nonce), "envelope": env,
    }]})
}

fn account_vectors() -> Value {
    let id = identity("carol");
    let ak = det32("account key");
    let recovery = det32("recovery key");
    let cost = account::DEFAULT_COST;
    let n = |l: &str| -> [u8; 12] { prim::array(&det(l, 12)).unwrap() };
    let salt: [u8; 16] = prim::array(&det("argon2 salt", 16)).unwrap();
    let passphrase = "correct horse battery staple";
    let c = account::create_with(&id, &ak, &recovery, passphrase, cost, &n("seal nonce"), &salt, &n("pass nonce"), &n("recovery nonce")).unwrap();
    let Cost { memory_kib, passes, lanes } = cost;
    json!({"about": "Account sealing v1 (docs/encryption.md).", "vectors": [{
        "privateBundle": hex(&id.private_bundle()), "publicBundle": hex(&c.public), "accountKey": hex(&ak),
        "recoveryKey": hex(&recovery), "recoveryText": c.recovery_key.as_str(), "passphrase": passphrase,
        "argon2": {"memoryKiB": memory_kib, "passes": passes, "lanes": lanes, "salt": hex(&salt)},
        "sealedPrivate": hex(&c.sealed_private), "passWrap": hex(&c.pass_wrap), "recoveryWrap": hex(&c.recovery_wrap),
    }]})
}

fn talk_vectors() -> Value {
    let alice = identity("talk alice");
    let bob = identity("talk bob");
    let unlock = det32("talk unlock key");
    let n = |l: &str| -> [u8; 12] { prim::array(&det(l, 12)).unwrap() };
    let sealed = talk::seal_identity_with(&unlock, &alice, 1, 1, &n("talk identity nonce")).unwrap();
    let prf = det32("talk prf output");
    let cred = prim::sha256(b"credential id");
    let prf_wrap = talk::prf_wrap_with(&prf, &unlock, 1, &cred, &n("talk prf nonce")).unwrap();
    let room_key = det32("talk room key");
    let g = talk::generation_from(&alice, zeroize::Zeroizing::new(room_key), 10, 1, 1, 1);
    let rnd: [u8; 64] = prim::array(&det("talk wrap randomness", 64)).unwrap();
    let wrapped = wrap::wrap_with_randomness(&bob.public_bundle(), &room_key, &talk::room_context(10, 1), &rnd).unwrap();
    let head = Head { kind: talk::kind::MESSAGE, room: 10, generation: 1, sender: 1, sender_pgen: 1, reference: 0,
        client: prim::array(&det("talk client id", 16)).unwrap() };
    let payload = r#"{"v":1,"text":"Hello, Bob"}"#;
    let message = talk::seal_message(&alice, &room_key, &head, payload.as_bytes()).unwrap();
    json!({"about": "Talk v1 (docs/talk-format.md). Alice (user 1, key generation 1) writes in room 10; Bob reads. Hex throughout.", "vectors": [{
        "alicePrivate": hex(&alice.private_bundle()), "alicePublic": hex(&alice.public_bundle()),
        "bobPrivate": hex(&bob.private_bundle()), "bobPublic": hex(&bob.public_bundle()),
        "unlockKey": hex(&unlock), "user": 1, "pgen": 1, "sealedIdentity": hex(&sealed),
        "prfInput": hex(&talk::prf_input()), "prfOutput": hex(&prf), "credentialHash": hex(&cred), "prfWrap": hex(&prf_wrap),
        "room": 10, "generation": 1, "roomKey": hex(&room_key), "commitment": hex(&g.commitment),
        "generationSignature": hex(&g.signature), "wrapRandomness": hex(&rnd), "bobWrap": hex(&wrapped),
        "clientId": hex(&head.client), "payload": payload, "message": hex(&message),
    }]})
}

fn base64_of(b: &[u8]) -> String {
    use base64::Engine;
    base64::engine::general_purpose::STANDARD.encode(b)
}

fn dir() -> PathBuf {
    PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../vectors")
}

/// Writes the vectors (HEARTH_WRITE_VECTORS=1) or checks the committed
/// ones still match exactly.
#[test]
fn vectors_match() {
    let all = [
        ("stream.json", stream_vectors()),
        ("wrap.json", wrap_vectors()),
        ("metadata.json", metadata_vectors()),
        ("account.json", account_vectors()),
        ("talk.json", talk_vectors()),
    ];
    for (file, v) in all {
        let text = serde_json::to_string_pretty(&v).unwrap() + "\n";
        let path = dir().join(file);
        if std::env::var_os("HEARTH_WRITE_VECTORS").is_some() {
            std::fs::create_dir_all(dir()).unwrap();
            std::fs::write(&path, text).unwrap();
        } else {
            let committed = std::fs::read_to_string(&path).unwrap_or_else(|_| panic!("{file} missing: run with HEARTH_WRITE_VECTORS=1"));
            assert_eq!(committed, text, "{file} differs from what the code makes");
        }
    }
}

/// Every committed vector opens back to its input, read only from the
/// files (as another implementation would).
#[test]
fn vectors_open() {
    let read = |f: &str| -> Value { serde_json::from_str(&std::fs::read_to_string(dir().join(f)).unwrap()).unwrap() };
    let b = |v: &Value| unhex(v.as_str().unwrap()).unwrap();
    for v in read("stream.json")["vectors"].as_array().unwrap() {
        let Some(sealed) = v["sealedHex"].as_str() else { continue };
        let sealed = unhex(sealed).unwrap();
        let source = if v["keyed"].is_null() {
            KeySource::File(zeroize::Zeroizing::new(prim::array(&b(&v["fileKey"])).unwrap()))
        } else {
            KeySource::Owner(zeroize::Zeroizing::new(prim::array(&b(&v["keyed"]["ownerKey"])).unwrap()))
        };
        let plain = stream::decrypt(source, &sealed).unwrap();
        assert_eq!(plain, pattern(v["plaintextLen"].as_u64().unwrap() as usize), "{}", v["name"]);
    }
    let w = &read("wrap.json")["vectors"][0];
    let id = Identity::from_private_bundle(&b(&w["privateBundle"])).unwrap();
    let k = wrap::unwrap(&id, &b(&w["wrapped"]), w["context"].as_str().unwrap().as_bytes()).unwrap();
    assert_eq!(k.to_vec(), b(&w["key"]));
    use base64::Engine;
    let m = &read("metadata.json")["vectors"][0];
    let signer = base64::engine::general_purpose::STANDARD.decode(m["signerPublic"].as_str().unwrap()).unwrap();
    let body = metadata::open(m["envelope"].as_str().unwrap(), &signer, m["folder"].as_str().unwrap(), m["counter"].as_u64().unwrap()).unwrap();
    let bob = Identity::from_private_bundle(&b(&m["readerPrivate"])).unwrap();
    let wrapped = base64::engine::general_purpose::STANDARD.decode(&body.members[1].key).unwrap();
    let fk = wrap::unwrap(&bob, &wrapped, &metadata::wrap_context("4711", body.generation)).unwrap();
    assert_eq!(metadata::decrypt(&body, &fk).unwrap(), m["entries"].as_str().unwrap());
    let a = &read("account.json")["vectors"][0];
    let id = account::unlock(&b(&a["publicBundle"]), &b(&a["sealedPrivate"]), &b(&a["passWrap"]), a["passphrase"].as_str().unwrap()).unwrap();
    assert_eq!(id.private_bundle().to_vec(), b(&a["privateBundle"]));
    let id = account::unlock_recovery(&b(&a["publicBundle"]), &b(&a["sealedPrivate"]), &b(&a["recoveryWrap"]), a["recoveryText"].as_str().unwrap()).unwrap();
    assert_eq!(id.private_bundle().to_vec(), b(&a["privateBundle"]));
    let t = &read("talk.json")["vectors"][0];
    let alice_pub = b(&t["alicePublic"]);
    let unlock: [u8; 32] = prim::array(&b(&t["unlockKey"])).unwrap();
    let alice = talk::open_identity(&unlock, &b(&t["sealedIdentity"]), &alice_pub, 1, 1).unwrap();
    assert_eq!(alice.private_bundle().to_vec(), b(&t["alicePrivate"]));
    assert_eq!(talk::prf_unwrap(&b(&t["prfOutput"]), &b(&t["prfWrap"]), 1).unwrap().to_vec(), b(&t["unlockKey"]));
    let commit: [u8; 32] = prim::array(&b(&t["commitment"])).unwrap();
    talk::verify_generation(&alice_pub, 10, 1, 1, 1, &commit, &b(&t["generationSignature"])).unwrap();
    let bob = Identity::from_private_bundle(&b(&t["bobPrivate"])).unwrap();
    let rk = talk::unwrap_room_key(&bob, &b(&t["bobWrap"]), 10, 1, &commit).unwrap();
    let (_, p) = talk::open_message(&rk, &alice_pub, &b(&t["message"])).unwrap();
    assert_eq!(p, t["payload"].as_str().unwrap().as_bytes());
}
