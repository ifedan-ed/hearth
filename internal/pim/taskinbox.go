package pim

// The Inbox and the default task list, as Todoist has them. Every account
// has an Inbox: a calendar holding VTODO named "Inbox", so phones (iOS
// Reminders, DAVx5) show it as an ordinary list. It is made the first
// time the account's collections are listed (on the web or over CalDAV),
// never moved into from elsewhere; a list the person already called
// Inbox is taken as it is. Which list is the Inbox, and which list new
// tasks go to when none is named, are kept in task_prefs. A deleted Inbox
// is not made again by a listing (inbox_made), only when a task needs
// somewhere to go (DefaultTaskList).

import (
	"context"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/lookback"
)

// InboxName is the Inbox's name, and the name an existing list must have
// to be taken as the Inbox (case ignored).
const InboxName = "Inbox"

// inboxURI is the address segment a new Inbox gets ("inbox" itself is the
// scheduling inbox's, refused by pim_collections' check).
const inboxURI = "tasks-inbox"

// TaskSettings are a person's Tasks settings as the web shows them.
type TaskSettings struct {
	// Inbox is the Inbox's list id.
	Inbox int64 `json:"inbox"`
	// DefaultList is where a task goes when no list is named: the list
	// chosen, or the Inbox (0 chosen).
	DefaultList int64 `json:"defaultList"`
	// Chosen is the list chosen as the default (0: the Inbox).
	Chosen int64 `json:"chosen"`
}

// inboxMade says whether the account's Inbox was made once already (one
// primary-key read; listings call it on every request).
func (s *Service) inboxMade(ctx context.Context, u User) (bool, error) {
	p, err := s.q.TaskPrefs(ctx, u.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return p.InboxMade, err
}

// TaskInbox returns the account's Inbox, making it when there is none: the
// list recorded as the Inbox, else an own task list named Inbox, else a
// new one. Requests at once wait on the person's task_prefs row, so two
// never make two Inboxes.
func (s *Service) TaskInbox(ctx context.Context, u User) (Collection, error) {
	if u.Guest {
		return Collection{}, ErrForbidden
	}
	var row store.PimCollection
	made := false
	err := s.tx(ctx, func(q *store.Queries) error {
		if err := q.EnsureTaskPrefs(ctx, u.ID); err != nil {
			return err
		}
		p, err := q.LockTaskPrefs(ctx, u.ID)
		if err != nil {
			return err
		}
		if p.InboxID != nil {
			if row, err = q.GetCollection(ctx, *p.InboxID); err == nil {
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		named, err := q.OwnTaskListNamed(ctx, store.OwnTaskListNamedParams{OwnerID: u.ID, Name: InboxName})
		if err != nil {
			return err
		}
		if len(named) > 0 {
			row = named[0]
		} else {
			uri, err := freeURI(ctx, q, u.ID)
			if err != nil {
				return err
			}
			if row, err = q.CreateCollection(ctx, store.CreateCollectionParams{OwnerID: u.ID, Kind: KindCalendar, Uri: uri, Name: InboxName,
				Color: "#0f6cbd", Components: []string{CompTodo}}); err != nil {
				return err
			}
			made = true
		}
		return q.SetTaskInbox(ctx, store.SetTaskInboxParams{UserID: u.ID, InboxID: &row.ID})
	})
	if err != nil {
		return Collection{}, err
	}
	zone, err := s.zoneOf(ctx, u)
	if err != nil {
		return Collection{}, err
	}
	c := s.view(row, u.Username, AccessOwner, zone)
	if made {
		s.collectionEvent(ctx, c, "pim.collection")
	}
	return c, nil
}

// freeURI is the first of tasks-inbox, tasks-inbox-2, ... the person has
// no calendar at.
func freeURI(ctx context.Context, q *store.Queries, owner int64) (string, error) {
	for n := 1; n < 100; n++ {
		uri := inboxURI
		if n > 1 {
			uri += "-" + strconv.Itoa(n)
		}
		_, err := q.CollectionByURI(ctx, store.CollectionByURIParams{OwnerID: owner, Kind: KindCalendar, Uri: uri})
		if errors.Is(err, pgx.ErrNoRows) {
			return uri, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fault.Invalid("inbox", "No address left for an Inbox")
}

// DefaultTaskList is where a task goes when no list is named: the list
// the person chose, while they may still add tasks to it, else the Inbox
// (made again if it was deleted).
func (s *Service) DefaultTaskList(ctx context.Context, u User) (Collection, error) {
	p, err := s.q.TaskPrefs(ctx, u.ID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Collection{}, err
	}
	if p.DefaultList != nil {
		if c, err := s.Collection(ctx, u, *p.DefaultList); err == nil && usableTaskList(c) {
			return c, nil
		}
	}
	return s.TaskInbox(ctx, u)
}

// TaskListForNew is DefaultTaskList for a reader: the list a new task
// would go to as things are (the chosen one, else the Inbox), and false
// when there is none. It makes nothing, so a listing (CalDAV's calendar
// home asks on every PROPFIND) never brings back an Inbox the person
// deleted.
func (s *Service) TaskListForNew(ctx context.Context, u User) (Collection, bool, error) {
	p, err := s.q.TaskPrefs(ctx, u.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Collection{}, false, nil
	}
	if err != nil {
		return Collection{}, false, err
	}
	for _, id := range []*int64{p.DefaultList, p.InboxID} {
		if id == nil {
			continue
		}
		c, err := s.Collection(ctx, u, *id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return Collection{}, false, err
		}
		if usableTaskList(c) {
			return c, true, nil
		}
	}
	return Collection{}, false, nil
}

// usableTaskList: a list tasks can be added to.
func usableTaskList(c Collection) bool {
	return c.Kind == KindCalendar && c.Writable && c.Has(CompTodo)
}

// TaskSettingsOf reads a person's Tasks settings (making the Inbox if
// needed, as the screen shows it).
func (s *Service) TaskSettingsOf(ctx context.Context, u User) (TaskSettings, error) {
	inbox, err := s.TaskInbox(ctx, u)
	if lookback.Refused(err) {
		return TaskSettings{}, nil // a copy, and they had no tasks that night
	}
	if err != nil {
		return TaskSettings{}, err
	}
	def, err := s.DefaultTaskList(ctx, u)
	if err != nil {
		return TaskSettings{}, err
	}
	out := TaskSettings{Inbox: inbox.ID, DefaultList: def.ID}
	if def.ID != inbox.ID {
		out.Chosen = def.ID
	}
	return out, nil
}

// SetDefaultTaskList chooses the list new tasks go to when none is named
// (0: the Inbox). The list must be one the person may add tasks to.
func (s *Service) SetDefaultTaskList(ctx context.Context, u User, id int64) (TaskSettings, error) {
	var list *int64
	if id != 0 {
		c, err := s.Collection(ctx, u, id)
		if err != nil {
			return TaskSettings{}, err
		}
		if !usableTaskList(c) {
			return TaskSettings{}, fault.Invalid("not_task_list", "Tasks cannot be added to this list")
		}
		list = &id
	}
	if err := s.q.EnsureTaskPrefs(ctx, u.ID); err != nil {
		return TaskSettings{}, err
	}
	if err := s.q.SetTaskDefaultList(ctx, store.SetTaskDefaultListParams{UserID: u.ID, DefaultList: list}); err != nil {
		return TaskSettings{}, err
	}
	return s.TaskSettingsOf(ctx, u)
}
