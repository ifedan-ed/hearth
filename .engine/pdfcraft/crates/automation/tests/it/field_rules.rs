//! Field rules as a form editor writes them (Hearth's Prepare form): a number with a range, a date,
//! a character limit, required, and a custom validate script, through the same tools the CLI and
//! MCP use. They must survive a save, be listed back by `form_fields` (the script by its event),
//! and be enforced when the form is filled with JavaScript on, as Acrobat enforces them.

use pdfcraft_automation::{Automation, Content};
use pdfcraft_engine::{Edit, NewField, Session};
use serde_json::{Value, json};

fn tool(a: &mut Automation, name: &str, args: Value) -> Value {
    match a.call(name, &args).unwrap().remove(0) {
        Content::Json(v) => v,
        other => panic!("expected JSON: {other:?}"),
    }
}

/// An email check as a validate script: an empty value passes, anything else must look like an
/// address, or the value is refused (event.rc false) with a message.
const EMAIL: &str = "(function () { var v = String(event.value); if (v === \"\") return; \
if (!/^[^\\s@]+@[^\\s@]+\\.[^\\s@]+$/.test(v)) { app.alert(\"Enter an email address.\"); event.rc = false; } })();";

fn setup(test: &str) -> (Automation, u64) {
    let dir = std::env::temp_dir().join(format!("pdfcraft-field-rules-{test}-{}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    let mut s = Session::new();
    let bytes = s.create_blank(300.0, 400.0, 1).unwrap();
    let id = s.open("form.pdf", None, bytes, None).unwrap();
    for (i, name) in ["age", "email", "born", "note"].into_iter().enumerate() {
        let y = 300.0 - i as f64 * 40.0;
        s.apply(id, Edit::AddField { page: 0, rect: [30.0, y, 210.0, y + 22.0], kind: NewField::Text { multiline: false }, name: Some(name.into()) })
            .unwrap();
    }
    std::fs::write(dir.join("form.pdf"), s.save_bytes(id).unwrap().as_slice()).unwrap();
    let mut a = Automation::new().with_root(&dir).unwrap().with_clock(|| 1_700_000_000);
    let id = tool(&mut a, "doc_open", json!({"path": "form.pdf"}))["doc"].as_u64().unwrap();
    // The validate script is set first, then the properties: a range written after it would
    // replace it (one validate action a field), and a script written after a range would too.
    tool(&mut a, "form_set_script", json!({"doc": id, "field": "email", "event": "validate", "script": EMAIL}));
    tool(&mut a, "form_set_props", json!({"doc": id, "field": "email", "required": true, "max_length": 80}));
    tool(
        &mut a,
        "form_set_props",
        json!({"doc": id, "field": "age", "format": {"type": "number", "decimals": 0, "separator": 1}, "validate": {"min": 18, "max": 99}}),
    );
    tool(&mut a, "form_set_props", json!({"doc": id, "field": "born", "format": {"type": "date", "pattern": "dd/mm/yyyy"}}));
    tool(&mut a, "doc_save", json!({"doc": id, "path": "rules.pdf"}));
    let id = tool(&mut a, "doc_open", json!({"path": "rules.pdf"}))["doc"].as_u64().unwrap();
    (a, id)
}

fn field<'a>(fields: &'a Value, name: &str) -> &'a Value {
    fields["fields"].as_array().unwrap().iter().find(|f| f["name"] == name).unwrap()
}

#[test]
fn rules_are_listed_back_after_a_save() {
    let (mut a, id) = setup("listed");
    let fields = tool(&mut a, "form_fields", json!({"doc": id}));
    let email = field(&fields, "email");
    assert_eq!(email["scripts"]["validate"], json!(EMAIL));
    assert_eq!(email["required"], json!(true));
    assert_eq!(email["max_length"], json!(80));
    assert!(email.get("format").is_none(), "{email}");
    let age = field(&fields, "age");
    assert_eq!(age["format"]["type"], json!("number"));
    assert_eq!(age["format"]["decimals"], json!(0));
    assert_eq!(age["validate"], json!({"min": 18.0, "max": 99.0}));
    assert!(age.get("scripts").is_none(), "AF calls are described, not listed as scripts: {age}");
    let born = field(&fields, "born");
    assert_eq!(born["format"], json!({"type": "date", "pattern": "dd/mm/yyyy"}));
    assert!(field(&fields, "note").get("scripts").is_none());
}

#[test]
fn rules_are_enforced_when_filled() {
    let (mut a, id) = setup("enforced");
    let fill = |a: &mut Automation, name: &str, v: &str| a.call("form_fill", &json!({"doc": id, "values": {name: v}})).map(|_| ());
    assert!(fill(&mut a, "email", "not an address").is_err(), "the validate script refuses it");
    fill(&mut a, "email", "ada@example.org").unwrap();
    assert!(fill(&mut a, "age", "twelve").is_err(), "the number keystroke refuses letters");
    assert!(fill(&mut a, "age", "12").is_err(), "the range refuses 12");
    fill(&mut a, "age", "42").unwrap();
    assert!(fill(&mut a, "born", "31/02/2026").is_err(), "the date keystroke refuses a day that does not exist");
    fill(&mut a, "born", "28/02/2026").unwrap();
    let fields = tool(&mut a, "form_fields", json!({"doc": id}));
    assert_eq!(field(&fields, "email")["value"], json!("ada@example.org"));
    assert_eq!(field(&fields, "age")["value"], json!("42"));
}
