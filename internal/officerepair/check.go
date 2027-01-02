package officerepair

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path"
	"strings"
)

// Check says whether an office file is sound as a package: a readable
// zip whose every entry's CRC holds, every XML part well-formed, and (for
// OOXML) every part's type declared, every internal relationship leading
// to a part that is there and the main part present; (for OpenDocument)
// mimetype first and stored, content.xml and the manifest present. A file
// that passes is what office programs need to start reading; whether the
// XML follows each program's schema is the office engine's step to prove
// (step 3). nil when sound.
func Check(file []byte) error {
	zr, err := zip.NewReader(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		return fmt.Errorf("zip: %w", err)
	}
	parts := map[string][]byte{}
	var first string
	for i, f := range zr.File {
		if i == 0 {
			first = f.Name
		}
		r, err := f.Open()
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		d, err := io.ReadAll(io.LimitReader(r, DefaultLimits.MaxPart))
		r.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		if textual(f.Name) && f.Name != "mimetype" && !strictXML(d) {
			return fmt.Errorf("%s: not well-formed XML", f.Name)
		}
		parts[strings.ToLower(f.Name)] = d
	}
	if _, ok := parts["mimetype"]; ok {
		if first != "mimetype" || zr.File[0].Method != zip.Store {
			return fmt.Errorf("mimetype is not the first, stored entry")
		}
		for _, need := range []string{"content.xml", "meta-inf/manifest.xml"} {
			if _, ok := parts[need]; !ok {
				return fmt.Errorf("%s missing", need)
			}
		}
		return nil
	}
	ct, ok := parts["[content_types].xml"]
	if !ok {
		return fmt.Errorf("[Content_Types].xml missing")
	}
	defs, overs := oldTypes(ct)
	mainFound := false
	for key, d := range parts {
		if key == "[content_types].xml" {
			continue
		}
		ext := strings.TrimPrefix(path.Ext(key), ".")
		if _, ok := overs[key]; !ok && defs[ext] == "" {
			return fmt.Errorf("%s: no content type", key)
		}
		if !strings.HasSuffix(key, ".rels") {
			continue
		}
		src := relsSource(key)
		if src == "\x00" {
			return fmt.Errorf("%s: relationships outside _rels", key)
		}
		for _, r := range parseRels(d) {
			if r.External || strings.HasPrefix(r.Target, "#") {
				continue
			}
			t := strings.ToLower(resolveTarget(src, r.Target))
			if _, ok := parts[t]; !ok {
				t = strings.ToLower(joinTarget(src, r.Target)) // pkg.target
			}
			if _, ok := parts[t]; !ok {
				return fmt.Errorf("%s: %s leads to missing %s", key, r.ID, t)
			}
			if src == "" && strings.HasSuffix(r.Type, "/officeDocument") {
				mainFound = strings.Contains(overs[t], "main+xml")
			}
		}
	}
	if !mainFound {
		return fmt.Errorf("no main part")
	}
	return nil
}
