// The changes Hearth makes to pdf.js's worker, so that saving what a
// person filled in or drew changes nothing else in the file
// (docs/decisions.md, "PDF editing fidelity"). The web app's build applies
// them to the minified worker it ships (vite.config.ts); the fidelity
// harness applies them to the readable one it runs in Node
// (internal/pdfops/fidelity/pdfjs-save.mjs), so both save alike.
//
// 1. A field's appearance dictionary (/MK): pdf.js deleted it when it was
//    empty. Removing a key the signed revision had is a change no
//    signature allows (pyHanko calls it suspicious): filling a signed form
//    broke its signature. An /MK the field had is kept.
// 2. A field's modification date (/M): pdf.js stamped every field it
//    saved. Adding a key breaks signatures the same way; /M is updated
//    only where the field already had one.
// 3. Hybrid XFA forms: pdf.js wrote every field whose value it read from
//    the XFA data (with a new appearance) on every save, so adding one
//    comment to an IRS form rewrote all its fields. Fields the person did
//    not change are left as they are.
// 4. A field with several widgets (a Yes/No pair of tick boxes, one
//    field with a kid per answer): pdf.js wrote /V on the field from the
//    first widget it saved and ignored the rest, so moving a tick from
//    Yes to No saved /V /Off (from the Yes kid, now off) beside the No
//    kid's /AS /No. Readers that go by /V (pdf.js itself, on opening
//    again) showed nothing ticked. A widget turned on now sets the
//    field's /V even when another widget saved the field first; one
//    turned off never overwrites it.
//
// Each change names the exact code it replaces and how often it must
// occur; a pdf.js whose code no longer matches stops the build, so the
// changes are looked at again on every upgrade.

const patches = {
  min: [
    ['n.size>0?e.set("MK",n):e.delete("MK")', 'n.size>0?e.set("MK",n):a instanceof Dict||e.delete("MK")', 1],
    [/\b([a-z])\.set\("M",`D:\$\{getModificationDate\(\)\}`\)/g, (_, d) => `${d}.has("M")&&${d}.set("M",\`D:\${getModificationDate()}\`)`, 3],
    ['if(!this._hasValueFromXFA&&void 0===o&&void 0===r)return;', 'if(void 0===o&&void 0===r)return;', 1],
    ['if(void 0===o&&!this._hasValueFromXFA&&Array.isArray(i)', 'if(void 0===o&&Array.isArray(i)', 1],
    ['n.put(r,{data:e});return e}}else e.set("V",t);return null}', 'n.put(r,{data:e});return e}t!==Name.get("Off")&&n.get(r)?.data instanceof Dict&&n.get(r).data.set("V",t)}else e.set("V",t);return null}', 1],
  ],
  legacy: [
    ['    if (mk.size > 0) {\n      dict.set("MK", mk);\n    } else {\n      dict.delete("MK");\n    }',
      '    if (mk.size > 0) {\n      dict.set("MK", mk);\n    } else if (!(oldMK instanceof Dict)) {\n      dict.delete("MK");\n    }', 1],
    [/(\w+)\.set\("M", `D:\$\{getModificationDate\(\)\}`\);/g, (_, d) => `if (${d}.has("M")) ${d}.set("M", \`D:\${getModificationDate()}\`);`, 3],
    ['if (!this._hasValueFromXFA && rotation === undefined && flags === undefined) {', 'if (rotation === undefined && flags === undefined) {', 1],
    ['if (rotation === undefined && !this._hasValueFromXFA && Array.isArray(value)', 'if (rotation === undefined && Array.isArray(value)', 1],
    ['      return newParentDict;\n    }\n    return null;\n  }',
      '      return newParentDict;\n    } else if (value !== Name.get("Off") && changes.get(parentRef)?.data instanceof Dict) {\n      changes.get(parentRef).data.set("V", value);\n    }\n    return null;\n  }', 1],
  ],
}

// patchWorker applies the changes to a worker's code: flavour "min" for
// build/pdf.worker.min.mjs, "legacy" for legacy/build/pdf.worker.mjs.
export function patchWorker(code, flavour) {
  for (const [from, to, times] of patches[flavour]) {
    const found = typeof from === 'string' ? code.split(from).length - 1 : (code.match(from) ?? []).length
    if (found !== times) throw new Error(`pdf.js worker patch: expected ${times} of ${from}, found ${found}; pdf.js changed, look at web/scripts/pdfjs-worker-patches.mjs`)
    code = typeof from === 'string' ? code.replace(from, to) : code.replace(from, to)
  }
  return code
}
