package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/deck"
	"hearth/internal/files"
	"hearth/internal/linkupload"
	"hearth/internal/notes"
	"hearth/internal/pim"
	"hearth/internal/shares"
	"hearth/internal/signals"
	"hearth/internal/teams"
	"hearth/internal/theming"
)

// Home (the page at /) is drawn in one of three layouts a person chooses
// in Appearance (theming.Effective.HomeLayout): files, overview or today.
// Each is made of sections the web app's modules register
// (web/src/home); this file is their data: everything a layout's
// sections show, read in parallel and answered at once, with the page
// itself (HomeFor, sent after the page's head) or in one request
// (GET /home, when Home opens from another screen or after a change).

// Layout is a person's Customize choice: the order they put sections in
// and the ones they hid. A section named in neither shows in its
// module's own place, so one added later appears rather than counting
// as hidden. Custom is false until they choose. One choice serves all
// three layouts: a section belongs to the layouts its module says.
type Layout struct {
	Custom bool     `json:"custom"`
	Order  []string `json:"order" maxItems:"50" doc:"Section ids, as the web app's modules name them"`
	Hidden []string `json:"hidden" maxItems:"50"`
}

type layoutOutput struct{ Body Layout }

type layoutInput struct {
	Body struct {
		Order  []string `json:"order" maxItems:"50"`
		Hidden []string `json:"hidden" maxItems:"50"`
	}
}

// The sections whose data this file reads, by the ids the web app's
// modules register them under.
const (
	secRecent     = "recent-files"
	secShared     = "shared"
	secFavourites = "favourites"
	secStorage    = "storage"
	secSharing    = "sharing"
	secActivity   = "activity"
	secDevices    = "devices"
	secEvents     = "upcoming-events"
	secTasks      = "tasks"
	secDeck       = "deck"
	secNotes      = "notes"
	secTeams      = "teams"
	// homeRecents is how many recent files a list holds; homeRow how many
	// items a short section lists before its link; homeActivity how far
	// back the feed is read to say who last touched a recent file.
	homeRecents  = 10
	homeRow      = 8
	homeActivity = 40
	// eventDays is how far ahead the events look.
	eventDays = 14
)

// homeSections is what each layout's page reads: the sections it can
// show that have data here. Mail's is not among them: it waits on mail
// servers and is asked for apart, so it never holds the page.
var homeSections = map[string][]string{
	theming.HomeFiles:    {secRecent, secShared, secFavourites, secStorage, secEvents, secTasks, secDeck, secNotes},
	theming.HomeOverview: {secStorage, secActivity, secSharing, secDevices, secEvents, secTasks, secTeams},
	theming.HomeToday:    {secEvents, secTasks, secDeck, secNotes, secRecent},
}

// RecentFile is a recent file with the newest entry of the activity feed
// about it, so its row can say who did what ("Tomás edited").
type RecentFile struct {
	FileItem
	Touch *Touch `json:"touch,omitempty"`
}

// Touch is who last did what to a file, and when.
type Touch struct {
	Actor     string    `json:"actor"`
	ActorName string    `json:"actorName"`
	Action    string    `json:"action"`
	At        time.Time `json:"at"`
}

// StorageUse is one's own storage for the meter: Limit 0 means no limit.
type StorageUse struct {
	Used  int64           `json:"used"`
	Limit int64           `json:"limit"`
	Kinds []files.KindUse `json:"kinds"`
}

// SharedOut is one share one made, as Home lists it: what, with whom,
// since when. Not the share itself: a link's address and token stay off
// the screen most often left open on a desk.
type SharedOut struct {
	ID        int64     `json:"id"`
	Type      string    `json:"type" enum:"user,group,team,link,email,remote"`
	Name      string    `json:"name"`
	IsDir     bool      `json:"isDir"`
	Path      string    `json:"path,omitempty"`
	With      string    `json:"with"`
	WithName  string    `json:"withName"`
	CreatedAt time.Time `json:"createdAt"`
}

// SharingOut is what one shares with others: how many public links and
// how many shares with people, and the newest of both.
type SharingOut struct {
	Links  int         `json:"links"`
	People int         `json:"people"`
	Newest []SharedOut `json:"newest"`
}

// HomeDevice is one place one is signed in, as Home lists it: no network
// address (Settings, Sessions shows those and signs devices out).
type HomeDevice struct {
	ID        string    `json:"id"`
	Current   bool      `json:"current"`
	LastSeen  time.Time `json:"lastSeen"`
	UserAgent string    `json:"userAgent"`
	App       bool      `json:"app"`
}

// Started is what a new account has done already, for Home's first
// steps: each is true once and then stays out of the way.
type Started struct {
	Files  bool `json:"files" doc:"Has a file"`
	Shares bool `json:"shares" doc:"Shares something"`
	Events bool `json:"events" doc:"Has an event coming"`
	Mail   bool `json:"mail" doc:"Has a mailbox connected"`
}

// HomeData is what a Home layout's sections show, each part already cut
// to what its section holds. A part is present when its section belongs
// to the layout and is not hidden; one that failed is named in Errors
// and the others still come.
type HomeData struct {
	Layout      string              `json:"layout" enum:"files,overview,today"`
	RecentFiles []RecentFile        `json:"recentFiles,omitempty" doc:"The files changed last, with who did what"`
	Shared      []FileItem          `json:"shared,omitempty" doc:"What others share with one, newest change first"`
	Favourites  []FileItem          `json:"favourites,omitempty"`
	Storage     *StorageUse         `json:"storage,omitempty"`
	Sharing     *SharingOut         `json:"sharing,omitempty"`
	Activity    []files.Activity    `json:"activity,omitempty" doc:"The files' activity feed, newest first"`
	Devices     []HomeDevice        `json:"devices,omitempty" doc:"Where one is signed in, the last used first"`
	Events      []pim.View          `json:"events,omitempty" doc:"The next occurrences, soonest first"`
	Tasks       []pim.Task          `json:"tasks,omitempty" doc:"Open tasks, the soonest due first"`
	Cards       []deck.DueCard      `json:"cards,omitempty" doc:"Deck's upcoming cards, soonest first"`
	Notes       []notes.NotePageRef `json:"notes,omitempty" doc:"The pages changed last"`
	Teams       []teams.Team        `json:"teams,omitempty"`
	Started     Started             `json:"started"`
	// Zone is the person's Hearth time zone (Settings, Time zone), which
	// Home's dates and times are shown in as Calendar's are; "" when
	// they set none, and the device's zone is used.
	Zone string `json:"zone,omitempty" doc:"Your time zone (IANA name); empty: the device's"`
	// UploadFolder is where Home's Upload sends files and a link's file,
	// shown beside the button and changed there (layouts with Upload).
	UploadFolder *linkupload.UploadFolder `json:"uploadFolder,omitempty"`
	// Errors: section id to a message, for the parts that could not be read.
	Errors map[string]string `json:"errors,omitempty"`
}

type homeInput struct {
	Layout string `query:"layout" enum:"files,overview,today" required:"true"`
}

type homeOutput struct{ Body HomeData }

type homeRecentInput struct {
	Kind string `query:"kind" required:"true" enum:"document,pdf,picture"`
}

type homeRecentOutput struct {
	Body struct {
		Files []RecentFile `json:"files"`
	}
}

// registerHome is Home's data and the Customize setting.
func (s *Server) registerHome() {
	tags := []string{"Home"}
	register(s, huma.Operation{OperationID: "home", Method: http.MethodGet, Path: "/home", Tags: tags,
		Summary: "What a Home layout's sections show, in one answer"}, Browser,
		func(ctx context.Context, in *homeInput) (*homeOutput, error) {
			p := principal(ctx)
			l, err := s.layout(ctx, p.User.ID)
			if err != nil {
				return nil, err
			}
			return &homeOutput{Body: s.homeData(ctx, p, in.Layout, l.Hidden)}, nil
		})

	register(s, huma.Operation{OperationID: "home-recent", Method: http.MethodGet, Path: "/home/recent", Tags: tags,
		Summary: "The newest files of one kind, changed or opened"}, Browser,
		func(ctx context.Context, in *homeRecentInput) (*homeRecentOutput, error) {
			u, out := fuser(principal(ctx)), &homeRecentOutput{}
			nodes, err := s.recentOf(ctx, u, in.Kind, homeRecents)
			if err == nil {
				out.Body.Files, err = s.touched(ctx, u, nodes)
			}
			return out, err
		})

	register(s, huma.Operation{OperationID: "me-home", Method: http.MethodGet, Path: "/me/home", Tags: tags,
		Summary: "Your Home's sections: their order and the hidden ones"}, Browser,
		func(ctx context.Context, _ *struct{}) (*layoutOutput, error) {
			l, err := s.layout(ctx, principal(ctx).User.ID)
			return &layoutOutput{Body: l}, err
		})

	register(s, huma.Operation{OperationID: "me-home-set", Method: http.MethodPut, Path: "/me/home", Tags: tags,
		Summary: "Order and hide your Home's sections"}, Browser,
		func(ctx context.Context, in *layoutInput) (*layoutOutput, error) {
			order, hidden := cleanIDs(in.Body.Order), cleanIDs(in.Body.Hidden)
			err := store.New(s.pool).PutDashboardLayout(ctx, store.PutDashboardLayoutParams{UserID: principal(ctx).User.ID, Widgets: order, Hidden: hidden})
			return &layoutOutput{Body: Layout{Custom: true, Order: order, Hidden: hidden}}, err
		})
}

// cleanIDs keeps each well-formed id once, in order.
func cleanIDs(in []string) []string {
	out := make([]string, 0, len(in))
	for _, id := range in {
		if len(id) == 0 || len(id) > 64 || slices.Contains(out, id) {
			continue
		}
		out = append(out, id)
	}
	return out
}

// layout is a person's Customize choice.
func (s *Server) layout(ctx context.Context, userID int64) (Layout, error) {
	row, err := store.New(s.pool).GetDashboardLayout(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Layout{Order: []string{}, Hidden: []string{}}, nil
	}
	return Layout{Custom: true, Order: row.Widgets, Hidden: row.Hidden}, err
}

// homeData reads a layout's sections in parallel, leaving out the ones
// the person hid. The first steps' answers come along, taken from the
// parts already read where they can be.
func (s *Server) homeData(ctx context.Context, p *Principal, layout string, hidden []string) HomeData {
	var (
		out = HomeData{Layout: layout, Zone: p.User.Timezone}
		mu  sync.Mutex
		wg  sync.WaitGroup
	)
	part := func(id string, read func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := read(); err != nil {
				mu.Lock()
				defer mu.Unlock()
				if out.Errors == nil {
					out.Errors = map[string]string{}
				}
				out.Errors[id] = toAPI(ctx, s.log, err).Error()
			}
		}()
	}
	u := fuser(p)
	// The sections of apps switched off on this server are nobody's.
	hidden = slices.Concat(hidden, s.switches.Home(ctx))
	for _, id := range homeSections[layout] {
		if slices.Contains(hidden, id) {
			continue
		}
		switch id {
		case secRecent:
			part(id, func() (err error) { out.RecentFiles, err = s.recentFiles(ctx, u); return err })
		case secShared:
			part(id, func() (err error) { out.Shared, err = s.sharedWithMe(ctx, u); return err })
		case secFavourites:
			part(id, func() (err error) { out.Favourites, err = s.favouriteItems(ctx, u); return err })
		case secStorage:
			part(id, func() (err error) { out.Storage, err = s.storageUse(ctx, p); return err })
		case secSharing:
			part(id, func() (err error) { out.Sharing, err = s.sharingOut(ctx, u); return err })
		case secActivity:
			part(id, func() (err error) { out.Activity, err = s.files.Activities(ctx, u, 0, 0, homeActivity); return err })
		case secDevices:
			part(id, func() (err error) { out.Devices, err = s.devices(ctx, p); return err })
		case secEvents:
			part(id, func() (err error) { out.Events, err = s.upcomingEvents(ctx, puser(p), time.Now()); return err })
		case secTasks:
			part(id, func() (err error) { out.Tasks, err = s.openTasks(ctx, puser(p)); return err })
		case secNotes:
			if s.notebook != nil {
				part(id, func() (err error) { out.Notes, err = s.notebook.Recent(ctx, u, homeRow); return err })
			}
		case secDeck:
			if s.deck != nil {
				part(id, func() (err error) {
					out.Cards, err = s.deck.Due(ctx, deckActor(p), time.Unix(0, 0), time.Now().AddDate(10, 0, 0), true, homeRow)
					return err
				})
			}
		case secTeams:
			part(id, func() error {
				list, err := s.teams.Mine(ctx, p.User.ID)
				out.Teams = list[:min(len(list), homeRow)]
				return err
			})
		}
	}
	var (
		started Started
		folder  *linkupload.UploadFolder
	)
	part("started", func() (err error) { started, folder, err = s.started(ctx, p, uploadsFrom[layout]); return err })
	wg.Wait()
	out.Started, out.UploadFolder = started, folder
	// What the page's own parts already show needs no second look.
	out.Started.Events = out.Started.Events || len(out.Events) > 0
	// A file of size nothing counts too; what others shared does not.
	out.Started.Files = out.Started.Files || slices.ContainsFunc(out.RecentFiles, func(f RecentFile) bool { return !f.Foreign })
	return out
}

// uploadsFrom are the layouts whose header has Upload, which shows the
// upload folder beside it.
var uploadsFrom = map[string]bool{theming.HomeFiles: true, theming.HomeOverview: true}

// started answers the first steps a new account is shown: one row's size
// and two index probes. Events are answered by the events part, which
// every layout has. With withFolder, the upload folder too: its entry
// comes in the same statement, and only a folder chosen costs a look up
// of where it is now (none for the top of one's files).
func (s *Server) started(ctx context.Context, p *Principal, withFolder bool) (Started, *linkupload.UploadFolder, error) {
	var out Started
	used, err := s.files.UsageOf(ctx, p.User.ID)
	if err != nil {
		return out, nil, err
	}
	out.Files = used > 0
	row, err := store.New(s.pool).HomeStarted(ctx, p.User.ID)
	if err != nil {
		return out, nil, err
	}
	out.Shares, out.Mail = row.Shares, row.Mail
	if !withFolder || s.links == nil {
		return out, nil, nil
	}
	f, err := s.links.FolderOf(ctx, fuser(p), row.UploadFolder)
	if err != nil {
		return out, nil, err
	}
	return out, &f, nil
}

// recentFiles are the files changed last, each with the newest thing the
// activity feed says about it. files.Recent already leaves out Notes'
// area (Notes' own section shows its pages), as it does for the apps'
// GET /files/recent.
func (s *Server) recentFiles(ctx context.Context, u files.User) ([]RecentFile, error) {
	nodes, err := s.files.Recent(ctx, u, homeRecents)
	if err != nil {
		return nil, err
	}
	return s.touched(ctx, u, nodes)
}

// recentOf are the newest files of one kind, among them the ones the
// person opened since they changed (internal/signals).
func (s *Server) recentOf(ctx context.Context, u files.User, kind string, limit int32) ([]files.Node, error) {
	used, err := s.usedFiles(ctx, u)
	if err != nil {
		return nil, err
	}
	return s.files.RecentOf(ctx, u, kind, used, limit)
}

// usedFiles are the files a person opened, edited or shared lately.
func (s *Server) usedFiles(ctx context.Context, u files.User) ([]files.Used, error) {
	lately, err := s.signals.Lately(ctx, u.ID, signals.KindFile)
	if err != nil {
		return nil, err
	}
	used := make([]files.Used, 0, len(lately))
	for ref, at := range lately {
		if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
			used = append(used, files.Used{ID: id, At: at})
		}
	}
	return used, nil
}

// touched adds to each file the newest thing the activity feed says about it.
func (s *Server) touched(ctx context.Context, u files.User, nodes []files.Node) ([]RecentFile, error) {
	items, err := s.items(ctx, u, nodes)
	if err != nil {
		return nil, err
	}
	feed, err := s.files.Activities(ctx, u, 0, 0, homeActivity)
	if err != nil {
		return nil, err
	}
	out := make([]RecentFile, len(items))
	for i, it := range items {
		out[i].FileItem = it
		for _, a := range feed { // newest first
			if a.FileID == it.ID {
				out[i].Touch = &Touch{Actor: a.Actor, ActorName: a.ActorName, Action: a.Action, At: a.At}
				break
			}
		}
	}
	return out, nil
}

func (s *Server) storageUse(ctx context.Context, p *Principal) (*StorageUse, error) {
	q, err := s.files.QuotaOf(ctx, fuser(p))
	if err != nil {
		return nil, err
	}
	kinds, err := s.files.UsageByKind(ctx, p.User.ID)
	return &StorageUse{Used: q.Used, Limit: q.Limit, Kinds: kinds}, err
}

// favouriteItems are one's favourites, folders first, then by name:
// places one goes back to, whose order should not move when a file
// changes.
func (s *Server) favouriteItems(ctx context.Context, u files.User) ([]FileItem, error) {
	nodes, err := s.files.Favourites(ctx, u)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(nodes, func(a, b files.Node) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return s.items(ctx, u, nodes[:min(len(nodes), homeRow)])
}

// sharedWithMe is Home's Shared with you: what reaches one, the last
// changed first, whether or not it is in one's files yet (step S6: a new
// share waits under Files' Shared for Add to My files; such a tile has
// no path and opens Shared). Built from the share list alone: a tile
// shows nothing a listing's extras add.
func (s *Server) sharedWithMe(ctx context.Context, u files.User) ([]FileItem, error) {
	list, err := s.shares.SharedWithMe(ctx, u)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(list, func(a, b shares.Incoming) int { return b.MTime.Compare(a.MTime) })
	out := make([]FileItem, 0, min(len(list), homeRow))
	for _, in := range list[:min(len(list), homeRow)] {
		out = append(out, FileItem{Node: files.Node{ID: in.FileID, Path: in.Path, Name: in.Name, IsDir: in.IsDir, Size: in.Size,
			MTime: in.MTime, Mime: in.Mime, Owner: in.OwnerName, Mount: files.MountShare, Foreign: true, MountKind: files.MountShare},
			Tags: []files.Tag{}, Shared: "people"})
	}
	return out, nil
}

func (s *Server) sharingOut(ctx context.Context, u files.User) (*SharingOut, error) {
	list, err := s.shares.SharedByMe(ctx, u)
	if err != nil {
		return nil, err
	}
	out := &SharingOut{Newest: []SharedOut{}}
	for _, sh := range list {
		if sh.Type == "link" || sh.Type == "email" {
			out.Links++
		} else {
			out.People++
		}
	}
	slices.SortStableFunc(list, func(a, b shares.Share) int { return b.CreatedAt.Compare(a.CreatedAt) })
	for _, sh := range list[:min(len(list), homeRow)] {
		out.Newest = append(out.Newest, SharedOut{ID: sh.ID, Type: sh.Type, Name: sh.Name, IsDir: sh.IsDir, Path: sh.Path,
			With: sh.With, WithName: sh.WithName, CreatedAt: sh.CreatedAt})
	}
	return out, nil
}

// devices are one's sign-ins, the last used first.
func (s *Server) devices(ctx context.Context, p *Principal) ([]HomeDevice, error) {
	list, err := s.auth.ListSessions(ctx, p.Session)
	if err != nil {
		return nil, err
	}
	out := make([]HomeDevice, len(list))
	for i, d := range list {
		out[i] = HomeDevice{ID: d.ID, Current: d.Current, LastSeen: d.LastSeen, UserAgent: d.UserAgent, App: d.App}
	}
	slices.SortStableFunc(out, func(a, b HomeDevice) int { return b.LastSeen.Compare(a.LastSeen) })
	return out[:min(len(out), homeRow)], nil
}

// upcomingEvents are the next occurrences in one's shown calendars within
// eventDays, those not yet over, soonest first. An all-day event is its
// dates, in the person's zone: it lasts until their midnight, not UTC's.
func (s *Server) upcomingEvents(ctx context.Context, u pim.User, now time.Time) ([]pim.View, error) {
	all, err := s.pim.Collections(ctx, u, "")
	if err != nil {
		return nil, err
	}
	var shown []pim.Collection
	for _, c := range all {
		if !c.Hidden {
			shown = append(shown, c)
		}
	}
	views, err := s.pim.Views(ctx, u, shown, now.AddDate(0, 0, -1), now.AddDate(0, 0, eventDays))
	if err != nil {
		return nil, err
	}
	zone := u.Zone
	if zone == nil {
		zone = time.UTC
	}
	at := func(t time.Time, day string) time.Time {
		if d, err := time.ParseInLocation(time.DateOnly, day, zone); err == nil {
			return d
		}
		return t
	}
	views = slices.DeleteFunc(views, func(v pim.View) bool { return !at(v.End, v.EndDay).After(now) })
	slices.SortStableFunc(views, func(a, b pim.View) int { return at(a.Start, a.Day).Compare(at(b.Start, b.Day)) })
	return views[:min(len(views), homeRow)], nil
}

// openTasks are the open tasks of one's shown lists, those with a due date
// first by date ("2026-11-30" and full times compare as text), then the
// rest as they come.
func (s *Server) openTasks(ctx context.Context, u pim.User) ([]pim.Task, error) {
	lists, err := s.shownTaskLists(ctx, u)
	if err != nil {
		return nil, err
	}
	tasks, err := s.pim.Tasks(ctx, u, lists)
	if err != nil {
		return nil, err
	}
	tasks = slices.DeleteFunc(tasks, func(t pim.Task) bool { return t.Status == "COMPLETED" || t.Status == "CANCELLED" })
	due := func(t pim.Task) string {
		if t.Due == "" {
			return "9999"
		}
		return t.Due
	}
	slices.SortStableFunc(tasks, func(a, b pim.Task) int { return strings.Compare(due(a), due(b)) })
	return tasks[:min(len(tasks), homeRow)], nil
}

// HomeBoot is Home's first screen, sent with the page: nothing is asked
// for before it draws.
type HomeBoot struct {
	Custom Layout   `json:"custom"`
	Data   HomeData `json:"data"`
}

// HomeLayoutFor names the Home layout the page at / will draw for this
// request's person, "" on any other page or signed out. It needs only
// what BootFor already read, so the page's head can link that layout's
// code before its data is read.
func (s *Server) HomeLayoutFor(r *http.Request, b Boot) string {
	if !b.SignedIn || r.URL.Path != "/" || b.Theming == nil || b.User == nil || s.pool == nil {
		return ""
	}
	return b.Theming.HomeLayout
}

// HomeFor is Home's first screen for the page at /: the person's
// Customize choice and the data of the layout they get. internal/web
// calls it after the page's head has gone out, so the browser fetches
// the app while this is read. Nil when there is none to send or it
// cannot be read; the page then asks for itself, as it does when Home
// is opened from another screen.
func (s *Server) HomeFor(r *http.Request, b Boot) *HomeBoot {
	layout := s.HomeLayoutFor(r, b)
	if layout == "" {
		return nil
	}
	ctx := r.Context()
	c, err := r.Cookie(s.cookieName)
	if err != nil {
		return nil
	}
	sess, err := s.auth.Sessions().GetBrowser(ctx, c.Value)
	if err != nil || sess == nil || sess.UserID != b.User.ID {
		return nil
	}
	row, err := s.users.Row(ctx, sess.UserID)
	if err != nil || row == nil {
		return nil
	}
	l, err := s.layout(ctx, row.ID)
	if err != nil {
		s.log.WarnContext(ctx, "home layout failed", "err", err)
		return nil
	}
	return &HomeBoot{Custom: l, Data: s.homeData(ctx, &Principal{User: *row, Session: sess}, layout, l.Hidden)}
}

// HomePart names the part of the web app a Home layout is built into (a
// key of the build's manifest, internal/web): the web app's own path,
// web/src/home/<layout>/home-<layout>.ts.
func HomePart(layout string) string {
	if layout == "" {
		return ""
	}
	return "src/home/" + layout + "/home-" + layout + ".ts"
}
