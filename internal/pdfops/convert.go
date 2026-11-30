package pdfops

import (
	"context"
	"io"
	"path"

	"hearth/internal/fault"
	"hearth/internal/files"
)

// errConvertOff: no converter is wired in at all (a server without
// Office); with one, its own refusal says why it cannot now.
var errConvertOff = fault.New(503, "convert_off", "Converting office files to PDF needs Office, which this server does not have")

// Convert turns the office file id into a PDF next to it, through the
// office engine (Converter): the file is read as the person may read it,
// and the PDF is written beside it through files.Service like every other
// tool's result.
func (s *Service) Convert(ctx context.Context, u files.User, id int64) (files.Node, error) {
	n, err := s.node(ctx, u, id, true)
	if err != nil {
		return files.Node{}, err
	}
	if s.convert == nil {
		return files.Node{}, errConvertOff
	}
	pdf, err := s.convert.ToPDF(ctx, u, n)
	if err != nil {
		return files.Node{}, err
	}
	defer pdf.Close()
	return s.saveNew(ctx, u, io.LimitReader(pdf, MaxInput), path.Dir(n.Path), base(n.Name)+".pdf")
}
