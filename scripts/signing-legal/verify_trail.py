"""Check the audit trail attached to a Hearth signing certificate, without
Hearth: read audit-trail.json out of the PDF and recompute every event's
hash by the published rule (docs/signing-legal.md, "The audit trail's hash
chain"). An independent implementation of internal/signing/trail, so the
rule is proven to be what the document says, not only what Hearth's own
code does.

Runs where pyHanko is installed (its PDF reader finds the attachment);
scripts/test-signing-legal.sh runs it in the hearth-pyhanko-test image:

    python3 verify_trail.py certificate.pdf [signed-document.pdf]

With the signed document, it also checks that the document's first
signedBytes bytes have the SHA-256 the trail names (an archive timestamp
added later only appends). Prints a summary; exits 1 on any mismatch.
"""

import hashlib
import json
import sys

from pyhanko.pdf_utils.reader import PdfFileReader

DOMAIN = b"hearth-signing-trail-v1\n"
FORMAT = "hearth-signing-trail/1"


def event_hash(request, e):
    """The SHA-256 of one event, as hex, by the published rule."""
    fields = [
        e["prev"],
        str(request),
        str(e["seq"]),
        stamp(e["at"]),
        e["kind"],
        e["actor"],
        str(e["signer"]) if e.get("signer") else "",
        e["ip"],
        e["userAgent"],
        e["sha256Before"],
        e["sha256After"],
        e["detail"],
    ]
    out = bytearray(DOMAIN)
    for f in fields:
        b = f.encode("utf-8")
        out += str(len(b)).encode() + b":" + b + b"\n"
    return hashlib.sha256(bytes(out)).hexdigest()


def stamp(at):
    """An RFC 3339 time as the rule writes it: UTC, six decimals."""
    from datetime import datetime, timezone

    t = datetime.fromisoformat(at.replace("Z", "+00:00")).astimezone(timezone.utc)
    return t.strftime("%Y-%m-%dT%H:%M:%S.") + f"{t.microsecond:06d}Z"


def attached_trail(path):
    """The trail JSON attached to the PDF (document-level attachments)."""
    with open(path, "rb") as f:
        r = PdfFileReader(f)
        names = r.root["/Names"]["/EmbeddedFiles"]["/Names"]
        for i in range(0, len(names), 2):
            spec = names[i + 1].get_object()
            data = spec["/EF"]["/F"].get_object().data
            try:
                doc = json.loads(data)
            except ValueError:
                continue
            if doc.get("format") == FORMAT:
                return doc
    raise SystemExit(f"{path}: no {FORMAT} attachment")


def main():
    trail = attached_trail(sys.argv[1])
    prev = ""
    for i, e in enumerate(trail["events"], 1):
        if e["seq"] != i or e["prev"] != prev or event_hash(trail["request"], e) != e["hash"]:
            print(f"BROKEN at event {i} ({e['kind']})")
            sys.exit(1)
        prev = e["hash"]
    if prev != trail["head"]:
        print("BROKEN: the stated head is not the last event's hash")
        sys.exit(1)
    print(f"trail intact: request {trail['request']}, {len(trail['events'])} events, head {prev}")
    if len(sys.argv) > 2:
        doc = trail["document"]
        with open(sys.argv[2], "rb") as f:
            data = f.read()
        got = hashlib.sha256(data[: doc["signedBytes"]]).hexdigest()
        if got != doc["signedSha256"]:
            print(f"document does NOT match: {got} != {doc['signedSha256']}")
            sys.exit(1)
        print(f"document matches the trail's signed SHA-256 over its first {doc['signedBytes']} bytes")


if __name__ == "__main__":
    main()
