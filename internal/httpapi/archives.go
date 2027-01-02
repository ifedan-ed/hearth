package httpapi

// Files' archives (internal/archives): compress to a zip, look inside an
// archive, extract it, follow and cancel the jobs, and the admins'
// limits. The work runs in the jobs process; its progress comes on the
// event stream as files.archive.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/archives"
)

type archiveContentsInput struct {
	Body struct {
		Path string `json:"path" maxLength:"4096"`
		// Password: for a RAR archive whose names are encrypted.
		Password string `json:"password,omitempty" maxLength:"1024" writeOnly:"true"`
	}
}

type archiveCompressInput struct{ Body archives.CompressRequest }

type archiveExtractInput struct{ Body archives.ExtractRequest }

type archiveSettingsInput struct{ Body archives.ArchiveSettings }

type archiveJobsOutput struct {
	Body struct {
		Jobs []archives.ArchiveJob `json:"jobs"`
	}
}

func (s *Server) registerArchives() {
	tags := []string{"Files"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Tags: tags, Summary: summary}
	}

	// A POST, so a password never sits in an address or a log line.
	register(s, op("archive-contents", http.MethodPost, "/files/archives/contents", "An archive's contents, without extracting it"), Browser,
		func(ctx context.Context, in *archiveContentsInput) (*body[archives.ArchiveListing], error) {
			return out(s.archives.Contents(ctx, fuser(principal(ctx)), in.Body.Path, in.Body.Password))
		})
	// 200 with the job (not 202, which the web client reads as no body).
	register(s, op("archive-compress", http.MethodPost, "/files/archives/compress", "Make a zip of files and folders (in the background)"), Browser,
		func(ctx context.Context, in *archiveCompressInput) (*body[archives.ArchiveJob], error) {
			return out(s.archives.Compress(ctx, fuser(principal(ctx)), in.Body))
		})
	extract := op("archive-extract", http.MethodPost, "/files/archives/extract", "Extract an archive, or the items chosen (in the background)")
	extract.MaxBodyBytes = 8 << 20 // Up to 10,000 items chosen, by their paths.
	register(s, extract, Browser,
		func(ctx context.Context, in *archiveExtractInput) (*body[archives.ArchiveJob], error) {
			return out(s.archives.Extract(ctx, fuser(principal(ctx)), in.Body))
		})
	register(s, op("archive-jobs", http.MethodGet, "/files/archives/jobs", "One's compressing and extracting of the last day"), Browser,
		func(ctx context.Context, _ *struct{}) (*archiveJobsOutput, error) {
			jobs, err := s.archives.Jobs(ctx, fuser(principal(ctx)))
			o := &archiveJobsOutput{}
			o.Body.Jobs = jobs
			return o, err
		})
	register(s, op("archive-cancel", http.MethodPost, "/files/archives/jobs/{id}/cancel", "Stop one's compress or extract; what it made is taken away"), Browser,
		func(ctx context.Context, in *idPath) (*body[archives.ArchiveJob], error) {
			return out(s.archives.Cancel(ctx, fuser(principal(ctx)), in.ID))
		})

	admin := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-archive-settings", Method: http.MethodGet, Path: "/admin/archives", Tags: admin,
		Summary: "The limits on one extraction"}, Admin,
		func(ctx context.Context, _ *struct{}) (*body[archives.ArchiveSettings], error) {
			return out(s.archives.Settings(ctx))
		})
	register(s, huma.Operation{OperationID: "admin-archive-settings-set", Method: http.MethodPut, Path: "/admin/archives", Tags: admin,
		Summary: "Set the limits on one extraction"}, AdminFresh,
		func(ctx context.Context, in *archiveSettingsInput) (*empty, error) {
			return &empty{}, s.archives.SetSettings(ctx, in.Body)
		})
}
