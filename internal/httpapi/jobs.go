package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/jobs"
)

type jobsInput struct {
	State  string `query:"state" enum:",pending,running,done,failed" default:""`
	Q      string `query:"q" maxLength:"200" doc:"Words in the kind, the key or the error"`
	Offset int32  `query:"offset" minimum:"0" default:"0" doc:"Jobs to pass over, for a page further on"`
	Limit  int32  `query:"limit" minimum:"1" maximum:"500" default:"200"`
}

type jobsOutput struct {
	Body struct {
		Jobs []jobs.Job `json:"jobs"`
		// Total: how many jobs the list has, of the state and the words asked for.
		Total  int64            `json:"total"`
		Counts map[string]int64 `json:"counts"`
		// Lanes: background work (Photos' stages), with why its backlog
		// waits when it does.
		Lanes []jobs.LaneState `json:"lanes"`
		// Load: the server's memory and processor use, percent, as the
		// lanes see it (absent when not read).
		Load *jobLoad `json:"load,omitempty"`
	}
}

type jobLoad struct {
	Memory float64 `json:"memory"`
	CPU    float64 `json:"cpu"`
}

func (s *Server) registerJobs() {
	tags := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-jobs", Method: http.MethodGet, Path: "/admin/jobs", Tags: tags,
		Summary: "Scheduled jobs: waiting by time, then finished"}, Admin,
		func(ctx context.Context, in *jobsInput) (*jobsOutput, error) {
			list, err := s.jobs.List(ctx, in.State, in.Q, in.Offset, in.Limit)
			if err != nil {
				return nil, err
			}
			out := &jobsOutput{}
			out.Body.Jobs, out.Body.Total, out.Body.Counts = list.Jobs, list.Total, list.Counts
			if out.Body.Lanes, err = s.jobs.Lanes(ctx); err != nil {
				return nil, err
			}
			if m, c, ok := s.jobs.LoadReadings(); ok {
				out.Body.Load = &jobLoad{Memory: m, CPU: c}
			}
			return out, nil
		})
	register(s, huma.Operation{OperationID: "admin-job-retry", Method: http.MethodPost, Path: "/admin/jobs/{id}/retry", Tags: tags,
		Summary: "Run a failed job again now"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			ok, err := s.jobs.Retry(ctx, in.ID)
			if err == nil && !ok {
				err = errNotFound
			}
			return &empty{}, err
		})
	register(s, huma.Operation{OperationID: "admin-job-delete", Method: http.MethodDelete, Path: "/admin/jobs/{id}", Tags: tags,
		Summary: "Remove a job that is not running"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			ok, err := s.jobs.Delete(ctx, in.ID)
			if err == nil && !ok {
				err = errNotFound
			}
			return &empty{}, err
		})
}
