#!/usr/bin/env python3
"""The reference for the chunker "cdc1" (docs/sync-api.md, section 21).

This file and that section say the same thing; where a reader finds a
difference, the section's text is wrong or this is, and the vectors in
vectors.json (written by this file) decide: an implementation is right
when it reproduces every one of them.

It is written to be read, not to be fast (about a megabyte a second).
Run `python3 cdc1.py` to print the vectors as JSON, and `python3 cdc1.py
fuzz` to print the cross-check set (fuzz.json): inputs described by a
recipe, so that every implementation builds the same bytes, and the cuts
this reference makes of them.
"""
import hashlib
import json
import struct

MIN = 512 * 1024          # no chunk is shorter, except a file's last
NORMAL = 2 * 1024 * 1024  # before this length a cut is harder, after it easier
MAX = 8 * 1024 * 1024     # no chunk is longer
BITS_SMALL = 23           # zero top bits needed below NORMAL
BITS_LARGE = 19           # zero top bits needed from NORMAL on
WINDOW = 64               # the fingerprint depends on this many bytes
M64 = (1 << 64) - 1

# The gear table: one 64-bit number per byte value, fixed for ever for
# "cdc1". Entry b is the first 8 bytes, big-endian, of
# SHA-256("hearth cdc1 gear" followed by the one byte b).
GEAR = [struct.unpack(">Q", hashlib.sha256(b"hearth cdc1 gear" + bytes([b])).digest()[:8])[0]
        for b in range(256)]


def cut_lengths(data):
    """The lengths of the chunks of data, in order.

    The fingerprint after byte i is the gear hash of the 64 bytes ending
    at i: h = (h << 1) + GEAR[byte], modulo 2^64, so a byte's share has
    left the hash after 64 steps. Because MIN is far above 64, the hash
    is started 64 bytes before the first place a cut may fall, and what
    it is there depends on those 64 bytes alone.
    """
    out = []
    start = 0
    n = len(data)
    while start < n:
        rest = n - start
        if rest <= MIN:
            out.append(rest)
            break
        h = 0
        length = MIN - WINDOW
        cut = None
        while length < rest:
            h = ((h << 1) + GEAR[data[start + length]]) & M64
            length += 1
            if length < MIN:
                continue
            bits = BITS_SMALL if length < NORMAL else BITS_LARGE
            if (h >> (64 - bits)) == 0 or length == MAX:
                cut = length
                break
        if cut is None:
            cut = rest
        out.append(cut)
        start += cut
    return out


def manifest(data):
    """(lengths, chunk hashes, whole-file hash, manifest digest)."""
    lengths = cut_lengths(data)
    hashes = []
    digest = hashlib.sha256()
    at = 0
    for length in lengths:
        hsh = hashlib.sha256(data[at:at + length]).digest()
        hashes.append(hsh)
        digest.update(hsh + struct.pack("<Q", length))
        at += length
    return lengths, hashes, hashlib.sha256(data).hexdigest(), digest.hexdigest()


def stream(n):
    """n bytes of test input: SHA-256("hearth cdc1 test" + k as 8 bytes,
    little-endian) for k = 0, 1, 2, ... joined and cut to n."""
    out = bytearray()
    k = 0
    while len(out) < n:
        out += hashlib.sha256(b"hearth cdc1 test" + struct.pack("<Q", k)).digest()
        k += 1
    return bytes(out[:n])


def vector(name, what, data, base=None):
    lengths, hashes, whole, digest = manifest(data)
    v = {"name": name, "input": what, "size": len(data), "hash": "sha256:" + whole,
         "chunks": len(lengths), "lengths": lengths, "manifestDigest": "sha256:" + digest}
    if hashes:
        v["firstChunk"] = "sha256:" + hashes[0].hex()
        v["lastChunk"] = "sha256:" + hashes[-1].hex()
    if base is not None:
        v["chunksAlsoIn"] = {base[0]: len(set(hashes) & set(base[1]))}
    return v, hashes


def main():
    MiB = 1024 * 1024
    table = b"".join(struct.pack(">Q", g) for g in GEAR)
    out = {
        "chunker": "cdc1",
        "parameters": {"min": MIN, "normal": NORMAL, "max": MAX, "bitsSmall": BITS_SMALL,
                       "bitsLarge": BITS_LARGE, "window": WINDOW},
        "gear": {"0": "%016x" % GEAR[0], "1": "%016x" % GEAR[1], "255": "%016x" % GEAR[255],
                 "tableSha256": hashlib.sha256(table).hexdigest()},
        "manifestDigest": "SHA-256 over, for each chunk in order, its 32-byte hash then its length as 8 bytes little-endian",
        "vectors": [],
    }
    t = stream(64 * MiB)
    base, base_hashes = vector("stream-64m", "stream(67108864)", t)
    out["vectors"].append(base)
    first = base["lengths"][0]
    cases = [
        ("empty", "no bytes", b"", None),
        ("one-byte", "stream(1)", t[:1], None),
        ("at-min", "stream(524288)", t[:MIN], None),
        ("min-plus-one", "stream(524289)", t[:MIN + 1], None),
        ("first-chunk-exact", "stream(%d): the first chunk of stream-64m and nothing more" % first, t[:first], None),
        ("first-chunk-plus-one", "stream(%d)" % (first + 1), t[:first + 1], None),
        ("zeros-20m", "20971520 zero bytes", bytes(20 * MiB), None),
        ("overwrite-middle", "stream-64m with the 1048576 bytes at offset 33554432 replaced by the first 1048576 bytes of stream-64m, each XOR 0xff",
         t[:32 * MiB] + bytes(b ^ 0xFF for b in t[:MiB]) + t[33 * MiB:], ("stream-64m", base_hashes)),
        ("insert-quarter", "stream-64m with the same 1048576 changed bytes inserted at offset 16777216 (everything after moves)",
         t[:16 * MiB] + bytes(b ^ 0xFF for b in t[:MiB]) + t[16 * MiB:], ("stream-64m", base_hashes)),
        ("remove-start", "stream-64m without its first 1000 bytes", t[1000:], ("stream-64m", base_hashes)),
    ]
    for name, what, data, b in cases:
        v, _ = vector(name, what, data, b)
        out["vectors"].append(v)
    print(json.dumps(out, indent=1))


def fuzz_part(part):
    """The bytes of one part of a fuzz recipe:
    ["stream", n, s]          n bytes of SHA-256("hearth cdc1 fuzz" + s as 8
                              bytes little-endian + k as 8 bytes little-endian)
                              for k = 0, 1, ... joined;
    ["zeros", n]              n zero bytes;
    ["byte", n, v]            n bytes of value v;
    ["repeat", n, period, s]  the first `period` bytes of ["stream", period, s]
                              repeated to n bytes;
    ["hex", n, digits]        the n bytes written as 2n hexadecimal digits;
                              n must be the number of bytes the digits
                              give, or the recipe is wrong.
    """
    kind, n = part[0], part[1]
    if kind == "stream":
        out = bytearray()
        k = 0
        while len(out) < n:
            out += hashlib.sha256(b"hearth cdc1 fuzz" + struct.pack("<QQ", part[2], k)).digest()
            k += 1
        return bytes(out[:n])
    if kind == "zeros":
        return bytes(n)
    if kind == "byte":
        return bytes([part[2]]) * n
    if kind == "hex":
        digits = part[2]
        if any(c not in "0123456789abcdefABCDEF" for c in digits) or len(digits) % 2:
            raise ValueError("hex part: not hexadecimal digits in pairs")
        data = bytes.fromhex(digits)
        if len(data) != n:
            raise ValueError("hex part: %d bytes in the digits, n says %d" % (len(data), n))
        return data
    if kind == "repeat":
        unit = fuzz_part(["stream", part[2], part[3]])
        return (unit * (n // len(unit) + 1))[:n]
    raise ValueError(kind)


def fuzz():
    """The cross-check set: recipes chosen once by a seeded generator and
    written out whole, so no implementation needs this generator."""
    import random
    rnd = random.Random(20261127)
    MiB = 1024 * 1024
    # Lengths that sit on the edges of the rules, then random mixtures.
    edges = [0, 1, 63, 64, MIN - WINDOW, MIN - 1, MIN, MIN + 1, NORMAL - 1, NORMAL, NORMAL + 1,
             MAX - 1, MAX, MAX + 1, 2 * MAX, 2 * MAX + 1]
    recipes = [[["stream", n, i]] for i, n in enumerate(edges)]
    recipes += [[["zeros", MAX + MIN]], [["byte", 3 * MAX // 2, 0xFF]],
                [["repeat", 12 * MiB, 1, 7]], [["repeat", 12 * MiB, 64, 8]], [["repeat", 12 * MiB, 4096, 9]],
                [["repeat", 12 * MiB, 3 * MiB, 10]]]
    while len(recipes) < 64:
        parts = []
        for _ in range(rnd.randint(1, 4)):
            kind = rnd.choice(["stream", "stream", "stream", "zeros", "byte", "repeat"])
            n = rnd.choice([rnd.randint(1, 4096), rnd.randint(MIN // 2, MIN * 2), rnd.randint(MIN, 3 * MAX // 2)])
            if kind == "stream":
                parts.append(["stream", n, rnd.randint(0, 1 << 30)])
            elif kind == "zeros":
                parts.append(["zeros", n])
            elif kind == "byte":
                parts.append(["byte", n, rnd.randint(0, 255)])
            else:
                parts.append(["repeat", n, rnd.choice([1, 2, 63, 64, 65, 1000, 65536, MIN + 7]), rnd.randint(0, 1 << 30)])
        recipes.append(parts)
    # The edges of the rules themselves, added after the 64 above so that
    # those keep their names. W23 is a window of 64 bytes whose fingerprint
    # has its top 23 bits zero (a cut at any length from MIN); W19 one whose
    # top 19 are zero and top 23 are not (a cut only from NORMAL on). A
    # prefix of zeros never cuts, so the window alone decides: a cut at
    # exactly MIN; none at MIN - 1; a cut at NORMAL - 1 by the strict test;
    # none there by the loose one; a cut at exactly NORMAL by the loose
    # test; a cut at MAX - 1.
    w23 = ["hex", 64, "61981d8072ce5fc419f4ab2601674f4c12c7388d398526fa0e1702066effc9d8"
                      "b4036fc8023618a54a2b0796fbc447c34bb91bc580b07c3fcacfd517f602d10e"]
    w19 = ["hex", 64, "0517e5c8515ee0af8df2bad4cb34c8d2b625e8707ef76ef34627c15b0f2aa37e"
                      "d4f3920e99aa69654d86a4ee69ca0a943ae088bc999b8c9ff8f88e73dca6c674"]
    for at, w in [(MIN, w23), (MIN - 1, w23), (NORMAL - 1, w23), (NORMAL - 1, w19), (NORMAL, w19), (MAX - 1, w19)]:
        recipes.append([["zeros", at - WINDOW], w, ["stream", MiB, at]])
    cases = []
    for i, parts in enumerate(recipes):
        data = b"".join(fuzz_part(p) for p in parts)
        lengths, _, whole, digest = manifest(data)
        cases.append({"name": "fuzz-%02d" % i, "parts": parts, "size": len(data), "hash": "sha256:" + whole,
                      "lengths": lengths, "manifestDigest": "sha256:" + digest})
    print(json.dumps({"chunker": "cdc1", "about": " ".join(fuzz.__doc__.split("\n\n")[0].split()) + " See fuzz_part for the recipes.",
                      "cases": cases}, indent=1))


if __name__ == "__main__":
    import sys
    if sys.argv[1:] == ["fuzz"]:
        fuzz()
    else:
        main()
