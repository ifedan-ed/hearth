package testpdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
)

// SharedPage is a PDF of n pages that all draw one compressed content
// stream of lines lines of text (about 125 characters each, in tiny type
// at places of their own, so a reader keeps every one): the file stays a
// few kilobytes per megabyte of a page's text and a few dozen bytes per
// page, while its text is n times the stream's. What a hostile upload
// looks like to the content index (internal/index, MaxBookChars).
func SharedPage(n, lines int) []byte {
	var c strings.Builder
	for i := 0; i < lines; i++ {
		// 30 columns of 1,500 rows, half a point high.
		x, y := 5+(i/1500%30)*19, 840-(i%1500)/2
		fmt.Fprintf(&c, "BT /F1 0.5 Tf %d %d.%d Td (%06d %s) Tj ET\n", x, y, (i%2)*5, i, prose)
	}
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write([]byte(c.String()))
	_ = zw.Close()
	b := newBuilder()
	contents := b.add(fmt.Sprintf("<< /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", z.Len(), z.String()))
	for i := 0; i < n; i++ {
		b.pages = append(b.pages, b.add(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", contents)))
	}
	return b.done()
}
