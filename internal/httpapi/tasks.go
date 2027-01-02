package httpapi

// Tasks as the web app uses them (internal/pim does the work). Task lists
// are calendars that hold VTODO, managed through the collections API.

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/pim"
	"hearth/internal/quickadd"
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

// AskedAgain is the key of a request that makes something, sent again with
// the same one when its answer was lost: a repeat by the same person is
// answered with what the first made, as it is now. A header, so a server
// that does not know it takes no notice.
type AskedAgain struct {
	Key string `header:"Idempotency-Key" pattern:"^[0-9a-f]{32}$" doc:"16 random bytes in hex, made by the app for this request and sent again with it, so it lands once"`
}

type taskCreateInput struct {
	AskedAgain
	Body struct {
		List int64        `json:"list,omitempty" doc:"0 or left out: your default list (the Inbox unless you chose another)"`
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

type taskSettingsOutput struct{ Body pim.TaskSettings }

type taskSettingsInput struct {
	Body struct {
		DefaultList int64 `json:"defaultList" doc:"A task list's id; 0 for the Inbox"`
	}
}

type taskSectionsInput struct {
	List int64 `path:"list"`
	Body struct {
		Sections []string `json:"sections" maxItems:"200"`
		Renamed  []struct {
			From string `json:"from" maxLength:"100"`
			To   string `json:"to" maxLength:"100"`
		} `json:"renamed,omitempty" maxItems:"200"`
	}
}

type taskMoveInput struct {
	List int64  `path:"list"`
	URI  string `path:"uri" maxLength:"255"`
	Body struct {
		To int64 `json:"to"`
	}
}

// quickInputBody is a line typed into quick add, read for its highlights or
// to make the task.
type quickInputBody struct {
	Text string `json:"text" maxLength:"1000"`
	// List is where the task goes unless the line names one (#list); 0
	// for the person's default list.
	List int64 `json:"list,omitempty"`
	// Zone is the zone the person sees times in (the browser's): "9am"
	// is nine there.
	Zone string `json:"zone" maxLength:"64"`
	// Task carries what the screen adds by itself (the open view's
	// section, a parent, the order); what the line says wins.
	Task pim.TaskEdit `json:"task,omitempty"`
}

// quickInput is a line to read.
type quickInput struct{ Body quickInputBody }

// quickAddInput is a line to make the task of.
type quickAddInput struct {
	AskedAgain
	Body quickInputBody
}

// quickRead is a line read: what it would make and where its parts are.
type quickRead struct {
	Title    string          `json:"title"`
	List     int64           `json:"list"`
	Due      string          `json:"due,omitempty" doc:"2026-12-03 for a day, else an RFC 3339 time"`
	RRule    string          `json:"rrule,omitempty"`
	Priority *int            `json:"priority,omitempty" doc:"Only when typed (p1-p4, !!!, !!, !)"`
	Section  string          `json:"section,omitempty"`
	Labels   []string        `json:"labels,omitempty"`
	Spans    []quickadd.Span `json:"spans"`
}

type quickReadOutput struct{ Body quickRead }

// readQuick reads a quick-add line for a person: #list against the lists
// they may write to, /section against the sections of the list it lands
// in, dates in the zone they gave.
func (s *Server) readQuick(ctx context.Context, u pim.User, text string, listID int64, zoneName string) (quickRead, pim.Collection, quickadd.Result, error) {
	zone := pim.LoadZone(zoneName)
	if zone == nil {
		return quickRead{}, pim.Collection{}, quickadd.Result{}, fault.Invalid("zone", "Not a time zone this server knows")
	}
	lists, err := s.pim.TaskLists(ctx, u)
	if err != nil {
		return quickRead{}, pim.Collection{}, quickadd.Result{}, err
	}
	if listID == 0 {
		// No list named: the person's default (the Inbox unless they chose another).
		d, err := s.pim.DefaultTaskList(ctx, u)
		if err != nil {
			return quickRead{}, pim.Collection{}, quickadd.Result{}, err
		}
		listID = d.ID
	}
	var target pim.Collection
	names := quickadd.Names{}
	for _, l := range lists {
		if l.ID == listID {
			target = l
		}
		if l.Writable {
			names.Lists = append(names.Lists, l.Name)
		}
	}
	if target.ID == 0 {
		return quickRead{}, pim.Collection{}, quickadd.Result{}, pim.ErrNotFound
	}
	now := time.Now().In(zone)
	names.Sections = target.Sections
	r := quickadd.Parse(text, now, names)
	if r.List != "" && !strings.EqualFold(r.List, target.Name) {
		for _, l := range lists {
			if l.Writable && l.Name == r.List {
				target = l
				break
			}
		}
		// The sections are the named list's: read once more with them.
		names.Sections = target.Sections
		r = quickadd.Parse(text, now, names)
	}
	out := quickRead{Title: r.Title, List: target.ID, RRule: r.RRule, Section: r.Section, Labels: r.Labels, Spans: r.Spans}
	if r.HasDue {
		out.Due = dueText(r)
	}
	if r.HasPriority {
		out.Priority = &r.Priority
	}
	return out, target, r, nil
}

// dueText writes a reading's due as the tasks API takes it.
func dueText(r quickadd.Result) string {
	if r.AllDay {
		return r.Due.Format("2006-01-02")
	}
	return r.Due.UTC().Format(time.RFC3339)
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
			switch in.Lists {
			case "":
				var err error
				if lists, err = s.shownTaskLists(ctx, u); err != nil {
					return nil, err
				}
			case allOfThem:
				var err error
				if lists, err = s.pim.TaskLists(ctx, u); err != nil {
					return nil, err
				}
			default:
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
			if t, made, err := s.pim.TaskAsked(ctx, u, in.Key); made || err != nil {
				return &taskOutput{Body: t}, err
			}
			var l pim.Collection
			var err error
			if in.Body.List == 0 {
				l, err = s.pim.DefaultTaskList(ctx, u)
			} else {
				l, err = s.pim.Collection(ctx, u, in.Body.List)
			}
			if err != nil {
				return nil, err
			}
			t, err := s.pim.CreateTaskAsked(ctx, u, l, in.Body.Task, in.Key)
			return &taskOutput{Body: t}, err
		})

	register(s, huma.Operation{OperationID: "task-parse", Method: http.MethodPost, Path: "/tasks/parse", Tags: tags,
		Summary: "Read a quick-add line: the task it makes and where its dates, list, section, labels and priority are"}, Device,
		func(ctx context.Context, in *quickInput) (*quickReadOutput, error) {
			out, _, _, err := s.readQuick(ctx, puser(principal(ctx)), in.Body.Text, in.Body.List, in.Body.Zone)
			return &quickReadOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "task-quick", Method: http.MethodPost, Path: "/tasks/quick", Tags: tags,
		Summary: "Add a task from a quick-add line (\"Call the bank tomorrow 9am #Errands p1\")", DefaultStatus: 201}, Device,
		func(ctx context.Context, in *quickAddInput) (*taskOutput, error) {
			u := puser(principal(ctx))
			if t, made, err := s.pim.TaskAsked(ctx, u, in.Key); made || err != nil {
				return &taskOutput{Body: t}, err
			}
			read, target, r, err := s.readQuick(ctx, u, in.Body.Text, in.Body.List, in.Body.Zone)
			if err != nil {
				return nil, err
			}
			e := in.Body.Task
			e.Summary = &read.Title
			e.Zone = in.Body.Zone
			if target.ID != in.Body.List {
				// Another list: the screen's section and parent were this one's.
				e.Section, e.Parent, e.Order = nil, nil, nil
			}
			if r.HasDue {
				due := read.Due
				e.Due = &due
			}
			if r.RRule != "" {
				e.RRule = &read.RRule
			}
			if r.HasPriority {
				e.Priority = &r.Priority
			}
			if r.Section != "" {
				e.Section = &read.Section
			}
			if len(r.Labels) > 0 {
				labels := append([]string(nil), r.Labels...)
				if e.Categories != nil {
					labels = append(*e.Categories, labels...)
				}
				e.Categories = &labels
			}
			t, err := s.pim.CreateTaskAsked(ctx, u, target, e, in.Key)
			return &taskOutput{Body: t}, err
		})

	register(s, huma.Operation{OperationID: "task-settings", Method: http.MethodGet, Path: "/tasks/settings", Tags: tags,
		Summary: "Your Inbox and the list new tasks go to (the Inbox is made if there is none)"}, Device,
		func(ctx context.Context, _ *empty) (*taskSettingsOutput, error) {
			out, err := s.pim.TaskSettingsOf(ctx, puser(principal(ctx)))
			return &taskSettingsOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "task-settings-set", Method: http.MethodPut, Path: "/tasks/settings", Tags: tags,
		Summary: "Choose the list new tasks go to when none is named (0: the Inbox)"}, Device,
		func(ctx context.Context, in *taskSettingsInput) (*taskSettingsOutput, error) {
			out, err := s.pim.SetDefaultTaskList(ctx, puser(principal(ctx)), in.Body.DefaultList)
			return &taskSettingsOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "task-sections", Method: http.MethodPut, Path: "/tasks/lists/{list}/sections", Tags: tags,
		Summary: "Set a list's sections in order; renamed ones carry their tasks, removed ones let theirs go"}, Device,
		func(ctx context.Context, in *taskSectionsInput) (*collectionOutput, error) {
			u := puser(principal(ctx))
			l, err := s.pim.Collection(ctx, u, in.List)
			if err != nil {
				return nil, err
			}
			renames := map[string]string{}
			for _, r := range in.Body.Renamed {
				renames[r.From] = r.To
			}
			c, err := s.pim.SetSections(ctx, u, l, in.Body.Sections, renames)
			return &collectionOutput{Body: c}, err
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
