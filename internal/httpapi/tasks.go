package httpapi

// Tasks as the web app uses them (internal/pim does the work). Task lists
// are calendars that hold VTODO, managed through the collections API.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/pim"
)

type taskListsOutput struct {
	Body struct {
		Lists []pim.Collection `json:"lists"`
	}
}

type tasksInput struct {
	Lists string `query:"lists" maxLength:"2000" doc:"List ids, comma-separated; empty for all you see"`
}

type tasksOutput struct {
	Body struct {
		Tasks []pim.Task `json:"tasks"`
	}
}

type taskPath struct {
	List int64  `path:"list"`
	URI  string `path:"uri" maxLength:"255"`
}

type taskOutput struct{ Body pim.Task }

type taskCreateInput struct {
	Body struct {
		List int64        `json:"list"`
		Task pim.TaskEdit `json:"task"`
	}
}

type taskUpdateInput struct {
	List int64  `path:"list"`
	URI  string `path:"uri" maxLength:"255"`
	Body struct {
		ETag string       `json:"etag,omitempty" maxLength:"64" doc:"The version you edited; empty to overwrite"`
		Task pim.TaskEdit `json:"task"`
	}
}

type taskCompleteInput struct {
	List int64  `path:"list"`
	URI  string `path:"uri" maxLength:"255"`
	Body struct {
		ETag     string `json:"etag,omitempty" maxLength:"64"`
		Done     bool   `json:"done"`
		Children bool   `json:"children,omitempty" doc:"Complete its open subtasks too"`
	}
}

type taskDeleteInput struct {
	List     int64  `path:"list"`
	URI      string `path:"uri" maxLength:"255"`
	ETag     string `query:"etag" maxLength:"64"`
	Children bool   `query:"children" doc:"Delete its subtasks too (else they move up a level)"`
}

type taskMoveInput struct {
	List int64  `path:"list"`
	URI  string `path:"uri" maxLength:"255"`
	Body struct {
		To int64 `json:"to"`
	}
}

func (s *Server) registerTasks() {
	tags := []string{"Tasks"}
	register(s, huma.Operation{OperationID: "task-lists", Method: http.MethodGet, Path: "/tasks/lists", Tags: tags,
		Summary: "Calendars that hold tasks"}, Device,
		func(ctx context.Context, _ *empty) (*taskListsOutput, error) {
			list, err := s.pim.TaskLists(ctx, puser(principal(ctx)))
			out := &taskListsOutput{}
			out.Body.Lists = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "tasks", Method: http.MethodGet, Path: "/tasks", Tags: tags,
		Summary: "Tasks of your lists"}, Device,
		func(ctx context.Context, in *tasksInput) (*tasksOutput, error) {
			u := puser(principal(ctx))
			var lists []pim.Collection
			if in.Lists == "" {
				var err error
				if lists, err = s.shownTaskLists(ctx, u); err != nil {
					return nil, err
				}
			} else {
				var err error
				if lists, err = s.collectionsOf(ctx, u, in.Lists, ""); err != nil {
					return nil, err
				}
			}
			list, err := s.pim.Tasks(ctx, u, lists)
			out := &tasksOutput{}
			out.Body.Tasks = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "task-create", Method: http.MethodPost, Path: "/tasks", Tags: tags,
		Summary: "Add a task", DefaultStatus: 201}, Device,
		func(ctx context.Context, in *taskCreateInput) (*taskOutput, error) {
			u := puser(principal(ctx))
			l, err := s.pim.Collection(ctx, u, in.Body.List)
			if err != nil {
				return nil, err
			}
			t, err := s.pim.CreateTask(ctx, u, l, in.Body.Task)
			return &taskOutput{Body: t}, err
		})

	register(s, huma.Operation{OperationID: "task", Method: http.MethodGet, Path: "/tasks/{list}/{uri}", Tags: tags,
		Summary: "One task"}, Device,
		func(ctx context.Context, in *taskPath) (*taskOutput, error) {
			u := puser(principal(ctx))
			l, err := s.pim.Collection(ctx, u, in.List)
			if err != nil {
				return nil, err
			}
			t, err := s.pim.Task(ctx, u, l, in.URI)
			return &taskOutput{Body: t}, err
		})

	register(s, huma.Operation{OperationID: "task-update", Method: http.MethodPatch, Path: "/tasks/{list}/{uri}", Tags: tags,
		Summary: "Change a task (fields left out stay)"}, Device,
		func(ctx context.Context, in *taskUpdateInput) (*taskOutput, error) {
			u := puser(principal(ctx))
			l, err := s.pim.Collection(ctx, u, in.List)
			if err != nil {
				return nil, err
			}
			t, err := s.pim.UpdateTask(ctx, u, l, in.URI, in.Body.ETag, in.Body.Task)
			return &taskOutput{Body: t}, err
		})

	register(s, huma.Operation{OperationID: "task-complete", Method: http.MethodPost, Path: "/tasks/{list}/{uri}/complete", Tags: tags,
		Summary: "Complete a task or open it again (a repeating one moves to its next date)"}, Device,
		func(ctx context.Context, in *taskCompleteInput) (*tasksOutput, error) {
			u := puser(principal(ctx))
			l, err := s.pim.Collection(ctx, u, in.List)
			if err != nil {
				return nil, err
			}
			list, err := s.pim.CompleteTask(ctx, u, l, in.URI, in.Body.ETag, in.Body.Done, in.Body.Children)
			out := &tasksOutput{}
			out.Body.Tasks = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "task-delete", Method: http.MethodDelete, Path: "/tasks/{list}/{uri}", Tags: tags,
		Summary: "Delete a task"}, Device,
		func(ctx context.Context, in *taskDeleteInput) (*empty, error) {
			u := puser(principal(ctx))
			l, err := s.pim.Collection(ctx, u, in.List)
			if err != nil {
				return nil, err
			}
			return &empty{}, s.pim.DeleteTask(ctx, u, l, in.URI, in.ETag, in.Children)
		})

	register(s, huma.Operation{OperationID: "task-move", Method: http.MethodPost, Path: "/tasks/{list}/{uri}/move", Tags: tags,
		Summary: "Move a task and its subtasks to another list"}, Device,
		func(ctx context.Context, in *taskMoveInput) (*taskOutput, error) {
			u := puser(principal(ctx))
			from, err := s.pim.Collection(ctx, u, in.List)
			if err != nil {
				return nil, err
			}
			to, err := s.pim.Collection(ctx, u, in.Body.To)
			if err != nil {
				return nil, err
			}
			t, err := s.pim.MoveTask(ctx, u, from, in.URI, to)
			return &taskOutput{Body: t}, err
		})
}

// shownTaskLists are the task lists one has not hidden: what Tasks and the
// dashboard show when no list is named.
func (s *Server) shownTaskLists(ctx context.Context, u pim.User) ([]pim.Collection, error) {
	all, err := s.pim.TaskLists(ctx, u)
	if err != nil {
		return nil, err
	}
	var lists []pim.Collection
	for _, l := range all {
		if !l.Hidden {
			lists = append(lists, l)
		}
	}
	return lists, nil
}
