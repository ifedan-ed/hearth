package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/files"
	"hearth/internal/scan"
)

type scannerOutput struct {
	Body struct {
		// Configured: a scanner is set up (CLAMAV_ADDRESS); without one
		// nothing is scanned, whatever the settings say.
		Configured bool               `json:"configured"`
		State      *scan.State        `json:"state,omitempty"`
		Settings   files.ScanSettings `json:"settings"`
		Queue      files.ScanState    `json:"queue"`
		Findings   []files.Finding    `json:"findings"`
	}
}

type scanSettingsInput struct {
	Body files.ScanSettings
}

// registerScanner is Administration's virus scan section: whether clamd
// answers now, since when it has not, and its signatures' date; the mode
// and the largest file to scan; the queue of files waiting for their
// check and the verdict memory's size; the findings, with Delete and
// Ignore. The outage banner and the notification of a finding link here.
func (s *Server) registerScanner() {
	tags := []string{"Virus scan"}
	register(s, huma.Operation{OperationID: "admin-scanner", Method: http.MethodGet, Path: "/admin/scan", Tags: tags,
		Summary: "The virus scan: the scanner, the settings, the queue and the quarantine"}, Admin,
		func(ctx context.Context, _ *struct{}) (*scannerOutput, error) {
			out := &scannerOutput{}
			if s.scanner != nil {
				st := s.scanner.State(ctx)
				out.Body.Configured, out.Body.State = true, &st
			}
			var err error
			if out.Body.Settings, err = s.files.StoredScanSettings(ctx); err != nil {
				return nil, err
			}
			if out.Body.Queue, err = s.files.ScanState(ctx); err != nil {
				return nil, err
			}
			out.Body.Findings, err = s.files.Findings(ctx)
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-scan-settings", Method: http.MethodPut, Path: "/admin/scan/settings", Tags: tags,
		Summary: "Set the scan's mode and the largest file to scan"}, AdminFresh,
		func(ctx context.Context, in *scanSettingsInput) (*empty, error) {
			return &empty{}, s.files.SetScanSettings(ctx, in.Body)
		})

	register(s, huma.Operation{OperationID: "admin-finding-ignore", Method: http.MethodPost, Path: "/admin/scan/findings/{id}/ignore", Tags: tags,
		Summary: "Dismiss a finding as a false alarm"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.files.IgnoreFinding(ctx, actor(principal(ctx)), in.ID)
		})

	register(s, huma.Operation{OperationID: "admin-finding-delete", Method: http.MethodDelete, Path: "/admin/scan/findings/{id}", Tags: tags,
		Summary: "Delete a finding's file for good"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.files.DeleteFinding(ctx, actor(principal(ctx)), in.ID)
		})

	// The owner's Delete, from the file's details (findings.go).
	register(s, huma.Operation{OperationID: "files-finding-delete", Method: http.MethodDelete, Path: "/files/findings/{id}", Tags: []string{"Files"},
		Summary: "Delete one's own file with a virus finding, for good"}, Browser,
		func(ctx context.Context, in *ownFindingInput) (*empty, error) {
			return &empty{}, s.files.DeleteOwnFinding(ctx, fuser(principal(ctx)), in.Path, in.ID)
		})
}

type ownFindingInput struct {
	ID   int64  `path:"id"`
	Path string `query:"path" maxLength:"4096"`
}

// scannerDown says, for an admin's hello, whether the scanner's outage
// banner is to show.
func (s *Server) scannerDown(p *Principal) bool {
	return p.User.IsAdmin && s.scanner != nil && s.scanner.Down()
}
