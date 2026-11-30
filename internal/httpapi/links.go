package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/linkupload"
)

// Uploads from a link (internal/linkupload) and the person's upload
// folder: where Home's Upload puts files, and a link's file unless
// another folder is picked. Members only (Member: no guests, no app
// passwords); the admins' limit is Administration, Files.

type uploadFolderOutput struct{ Body linkupload.UploadFolder }

type uploadFolderInput struct {
	Body struct {
		// Path is the folder, "/" for the top of one's files.
		Path string `json:"path" maxLength:"4096"`
	}
}

type linkStartInput struct {
	Body struct {
		URL string `json:"url" maxLength:"4096"`
		// Folder is where the file goes ("/" the top of one's files).
		Folder string `json:"folder" maxLength:"4096"`
	}
}

type linkOutput struct{ Body linkupload.LinkUpload }

type linksOutput struct {
	Body struct {
		Uploads []linkupload.LinkUpload `json:"uploads"`
	}
}

type linkSettingsOutput struct{ Body linkupload.LinkSettings }

type linkSettingsInput struct{ Body linkupload.LinkSettings }

func (s *Server) registerLinks() {
	tags := []string{"Files"}
	register(s, huma.Operation{OperationID: "me-upload-folder", Method: http.MethodGet, Path: "/me/upload-folder", Tags: tags,
		Summary: "Where your uploads from Home go"}, Member,
		func(ctx context.Context, _ *struct{}) (*uploadFolderOutput, error) {
			f, err := s.links.UploadFolder(ctx, fuser(principal(ctx)))
			return &uploadFolderOutput{Body: f}, err
		})

	register(s, huma.Operation{OperationID: "me-upload-folder-set", Method: http.MethodPut, Path: "/me/upload-folder", Tags: tags,
		Summary: "Choose where your uploads from Home go"}, Member,
		func(ctx context.Context, in *uploadFolderInput) (*uploadFolderOutput, error) {
			f, err := s.links.SetUploadFolder(ctx, fuser(principal(ctx)), in.Body.Path)
			return &uploadFolderOutput{Body: f}, err
		})

	register(s, huma.Operation{OperationID: "links-start", Method: http.MethodPost, Path: "/files/links", Tags: tags, DefaultStatus: 201,
		Summary: "Download a link into a folder, in the background"}, Member,
		func(ctx context.Context, in *linkStartInput) (*linkOutput, error) {
			up, err := s.links.Start(ctx, fuser(principal(ctx)), in.Body.URL, in.Body.Folder)
			return &linkOutput{Body: up}, err
		})

	register(s, huma.Operation{OperationID: "links-list", Method: http.MethodGet, Path: "/files/links", Tags: tags,
		Summary: "Your uploads from links, newest first"}, Member,
		func(ctx context.Context, _ *struct{}) (*linksOutput, error) {
			out := &linksOutput{}
			var err error
			out.Body.Uploads, err = s.links.List(ctx, fuser(principal(ctx)))
			return out, err
		})

	register(s, huma.Operation{OperationID: "links-cancel", Method: http.MethodPost, Path: "/files/links/{id}/cancel", Tags: tags,
		Summary: "Stop an upload from a link"}, Member,
		func(ctx context.Context, in *idPath) (*linkOutput, error) {
			up, err := s.links.Cancel(ctx, fuser(principal(ctx)), in.ID)
			return &linkOutput{Body: up}, err
		})

	register(s, huma.Operation{OperationID: "admin-links", Method: http.MethodGet, Path: "/admin/files/links", Tags: tags,
		Summary: "The limits of uploads from links"}, Admin,
		func(ctx context.Context, _ *struct{}) (*linkSettingsOutput, error) {
			v, err := s.links.Settings(ctx)
			return &linkSettingsOutput{Body: v}, err
		})

	register(s, huma.Operation{OperationID: "admin-links-set", Method: http.MethodPut, Path: "/admin/files/links", Tags: tags,
		Summary: "Set the largest file downloaded from a link"}, AdminFresh,
		func(ctx context.Context, in *linkSettingsInput) (*linkSettingsOutput, error) {
			err := s.links.SetSettings(ctx, actor(principal(ctx)), in.Body)
			return &linkSettingsOutput{Body: in.Body}, err
		})
}
