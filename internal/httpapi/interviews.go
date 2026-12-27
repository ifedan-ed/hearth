package httpapi

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/interviews"
	"hearth/internal/sheets"
)

// Meetings' interview days (internal/interviews, which has every rule).
// /interviews is the organiser's; /interview/{token} is for whoever holds
// that person's link, signed in or not, and never reads the session.

type interviewID struct {
	ID int64 `path:"id"`
}

type interviewNew struct {
	interviews.NewDay
	Season int64 `json:"season,omitempty" doc:"The season it belongs to"`
}

type interviewPersonPath struct {
	ID     int64 `path:"id"`
	Person int64 `path:"person"`
}

type interviewRoomPath struct {
	ID   int64 `path:"id"`
	Room int64 `path:"room"`
}

type interviewDaysOutput struct {
	Body struct {
		Days []interviews.Brief `json:"days"`
	}
}

type interviewPeopleRead struct {
	Body struct {
		People []interviews.Named `json:"people"`
	}
}

type interviewLinkPath struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{32}$"`
}

type interviewItemPath struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{32}$"`
	Item  string `path:"item" pattern:"^(e[0-9]{1,18}|r[0-9]{1,18}-[0-9]{1,3})$"`
}

type interviewCallInput struct {
	Token   string `path:"token" pattern:"^[A-Za-z0-9_-]{32}$"`
	Item    string `path:"item" pattern:"^(e[0-9]{1,18}|r[0-9]{1,18}-[0-9]{1,3})$"`
	Attempt string `header:"X-Talk-Attempt" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$" doc:"A fresh identifier for this join, sent again on leave"`
	Body    struct {
		Video bool `json:"video"`
	}
}

type interviewLeaveInput struct {
	Token   string `path:"token" pattern:"^[A-Za-z0-9_-]{32}$"`
	Item    string `path:"item" pattern:"^(e[0-9]{1,18}|r[0-9]{1,18}-[0-9]{1,3})$"`
	Call    int64  `path:"call"`
	Attempt string `header:"X-Talk-Attempt" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$"`
	Cancel  bool   `header:"X-Talk-Cancel" doc:"Cancel a pending join without hanging up an established connection"`
}

func (s *Server) registerInterviews() {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: []string{"Interview days"}}
	}
	me := func(ctx context.Context) int64 { return principal(ctx).User.ID }

	register(s, op("interviews", http.MethodGet, "/interviews", "Your interview days, the latest first"), Member,
		func(ctx context.Context, _ *empty) (*interviewDaysOutput, error) {
			list, err := s.interviews.List(ctx, me(ctx))
			o := &interviewDaysOutput{}
			o.Body.Days = list
			return o, err
		})
	create := op("interview-create", http.MethodPost, "/interviews", "Begin an interview day")
	create.DefaultStatus = http.StatusCreated
	register(s, create, Member, func(ctx context.Context, in *struct{ Body interviewNew }) (*body[interviews.Day], error) {
		return out(s.interviews.Create(ctx, me(ctx), in.Body.NewDay, in.Body.Season))
	})
	register(s, op("interview-get", http.MethodGet, "/interviews/{id}", "An interview day: its times, rooms, people and timetable"), Member,
		func(ctx context.Context, in *interviewID) (*body[interviews.Day], error) {
			return out(s.interviews.Get(ctx, me(ctx), in.ID))
		})
	register(s, op("interview-save", http.MethodPut, "/interviews/{id}", "Set an interview day's name and times; the timetable's times follow"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body interviews.Settings
		}) (*body[interviews.Day], error) {
			return out(s.interviews.Save(ctx, me(ctx), in.ID, in.Body))
		})
	register(s, op("interview-delete", http.MethodDelete, "/interviews/{id}", "Delete an interview day with everybody in it"), Member,
		func(ctx context.Context, in *interviewID) (*empty, error) {
			return &empty{}, s.interviews.Delete(ctx, me(ctx), principal(ctx).User.Username, in.ID)
		})
	register(s, op("interview-applicants", http.MethodPost, "/interviews/{id}/applicants", "Add applicants; one whose address is there already is left out"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body struct {
				People []interviews.Named `json:"people" minItems:"1" maxItems:"100"`
			}
		}) (*body[interviews.Day], error) {
			return out(s.interviews.AddApplicants(ctx, me(ctx), in.ID, in.Body.People))
		})
	register(s, op("interview-applicant-save", http.MethodPut, "/interviews/{id}/applicants/{person}", "Change an applicant, who they never meet, and whether they come"), Member,
		func(ctx context.Context, in *struct {
			ID     int64 `path:"id"`
			Person int64 `path:"person"`
			Body   interviews.ApplicantChange
		}) (*body[interviews.Day], error) {
			return out(s.interviews.SaveApplicant(ctx, me(ctx), in.ID, in.Person, in.Body))
		})
	register(s, op("interview-applicant-delete", http.MethodDelete, "/interviews/{id}/applicants/{person}", "Take an applicant out of the day"), Member,
		func(ctx context.Context, in *interviewPersonPath) (*body[interviews.Day], error) {
			return out(s.interviews.DeleteApplicant(ctx, me(ctx), in.ID, in.Person))
		})
	register(s, op("interview-link-new", http.MethodPost, "/interviews/{id}/people/{person}/link", "Give somebody another link; the old one opens nothing"), Member,
		func(ctx context.Context, in *interviewPersonPath) (*body[interviews.Day], error) {
			return out(s.interviews.NewLink(ctx, me(ctx), in.ID, in.Person))
		})
	register(s, op("interview-room-add", http.MethodPost, "/interviews/{id}/rooms", "Add a room with its interviewers"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body interviews.RoomChange
		}) (*body[interviews.Day], error) {
			return out(s.interviews.SaveRoom(ctx, me(ctx), in.ID, 0, in.Body))
		})
	register(s, op("interview-room-save", http.MethodPut, "/interviews/{id}/rooms/{room}", "Change a room and its interviewers"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Room int64 `path:"room" minimum:"1"`
			Body interviews.RoomChange
		}) (*body[interviews.Day], error) {
			return out(s.interviews.SaveRoom(ctx, me(ctx), in.ID, in.Room, in.Body))
		})
	register(s, op("interview-room-delete", http.MethodDelete, "/interviews/{id}/rooms/{room}", "Delete a room with its interviewers and its places"), Member,
		func(ctx context.Context, in *interviewRoomPath) (*body[interviews.Day], error) {
			return out(s.interviews.DeleteRoom(ctx, me(ctx), in.ID, in.Room))
		})
	register(s, op("interview-timetable", http.MethodPost, "/interviews/{id}/timetable", "Work the timetable out; places set by hand stay"), Member,
		func(ctx context.Context, in *interviewID) (*body[interviews.Day], error) {
			return out(s.interviews.WorkOut(ctx, me(ctx), in.ID))
		})
	register(s, op("interview-place", http.MethodPut, "/interviews/{id}/timetable", "Put an applicant (0: nobody) in a room for a round, by hand; fixed false gives the place back"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body interviews.Place
		}) (*body[interviews.Day], error) {
			return out(s.interviews.SetPlace(ctx, me(ctx), in.ID, in.Body))
		})
	register(s, op("interview-send", http.MethodPost, "/interviews/{id}/send", "Mail people their links: everybody who has not had theirs, or one person again"), Member,
		func(ctx context.Context, in *struct {
			ID     int64 `path:"id"`
			Person int64 `query:"person" doc:"Only this one, again"`
		}) (*body[interviews.Sent], error) {
			return out(s.interviews.Send(ctx, me(ctx), in.ID, in.Person))
		})
	register(s, op("interview-join", http.MethodPost, "/interviews/{id}/items/{item}/join", "The organiser's way into a call of the day: its link, which also lets in whoever they give it to"), Member,
		func(ctx context.Context, in *struct {
			ID   int64  `path:"id"`
			Item string `path:"item" maxLength:"40"`
		}) (*body[interviewJoin], error) {
			link, err := s.interviews.Join(ctx, me(ctx), in.ID, in.Item)
			return out(interviewJoin{Link: link}, err)
		})
	register(s, op("interview-now", http.MethodGet, "/interviews/{id}/now", "The day as it stands: who is in which room, who is missing, who waits, and what they wrote"), Member,
		func(ctx context.Context, in *interviewID) (*body[interviews.Overview], error) {
			return out(s.interviews.Overview(ctx, me(ctx), in.ID))
		})
	register(s, op("interview-tell", http.MethodPost, "/interviews/{id}/messages", "Write to one person, to a room with its interview going on, or to everybody"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body struct {
				Person int64  `json:"person,omitempty"`
				Room   int64  `json:"room,omitempty"`
				Text   string `json:"text" minLength:"1" maxLength:"500"`
			}
		}) (*empty, error) {
			return &empty{}, s.interviews.Tell(ctx, me(ctx), in.ID, in.Body.Person, in.Body.Room, in.Body.Text)
		})
	register(s, op("interview-room-end", http.MethodPost, "/interviews/{id}/rooms/{room}/end", "End the interview going on in a room"), Member,
		func(ctx context.Context, in *interviewRoomPath) (*body[interviews.Day], error) {
			return out(s.interviews.EndRound(ctx, me(ctx), in.ID, in.Room))
		})
	register(s, op("interview-move", http.MethodPost, "/interviews/{id}/rooms/{room}/applicant", "Bring an applicant into the interview going on in a room"), Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Room int64 `path:"room"`
			Body struct {
				Applicant int64 `json:"applicant"`
			}
		}) (*body[interviews.Day], error) {
			return out(s.interviews.Move(ctx, me(ctx), in.ID, in.Body.Applicant, in.Room))
		})
	register(s, op("interview-people-read", http.MethodPost, "/interviews/read", "Read names and addresses from a CSV, TSV or Excel file; nothing is kept"), Member,
		readInterviewPeople)

	s.registerInterviewScores(op)
	s.registerInterviewSeasons(op)

	register(s, op("interview-page", http.MethodGet, "/interview/{token}", "Your own part of an interview day, by your link"), Public,
		func(ctx context.Context, in *interviewLinkPath) (*body[interviews.Page], error) {
			return out(s.interviews.Page(ctx, in.Token))
		})
	register(s, op("interview-call", http.MethodPost, "/interview/{token}/items/{item}/call", "Come into one of your calls at its time: LiveKit's address and a token"), Public,
		func(ctx context.Context, in *interviewCallInput) (*talkJoiningOutput, error) {
			j, err := s.interviews.Call(ctx, in.Token, in.Item, in.Attempt, in.Body.Video)
			return &talkJoiningOutput{Body: j}, err
		})
	register(s, op("interview-breakouts", http.MethodGet, "/interview/{token}/items/{item}/calls/{call}/breakouts", "The breakout rooms of a common session: which is yours, and until when"), Public,
		func(ctx context.Context, in *struct {
			Token string `path:"token" pattern:"^[A-Za-z0-9_-]{32}$"`
			Item  string `path:"item" pattern:"^e[0-9]{1,18}$"`
			Call  int64  `path:"call"`
		}) (*breakoutsOutput, error) {
			b, err := s.interviews.Rooms(ctx, in.Token, in.Item, in.Call)
			return &breakoutsOutput{Body: b}, err
		})
	register(s, op("interview-breakouts-join", http.MethodPost, "/interview/{token}/items/{item}/calls/{call}/breakouts/join", "Come into your breakout room, or back from it"), Public,
		func(ctx context.Context, in *struct {
			Token string `path:"token" pattern:"^[A-Za-z0-9_-]{32}$"`
			Item  string `path:"item" pattern:"^e[0-9]{1,18}$"`
			Call  int64  `path:"call"`
			Body  breakoutsJoinBody
		}) (*talkJoiningOutput, error) {
			j, err := s.interviews.RoomJoin(ctx, in.Token, in.Item, in.Call, in.Body.Room)
			return &talkJoiningOutput{Body: j}, err
		})
	register(s, op("interview-here", http.MethodPost, "/interview/{token}/here", "Say that you have arrived"), Public,
		func(ctx context.Context, in *interviewLinkPath) (*body[interviews.Page], error) {
			return out(s.interviews.Here(ctx, in.Token))
		})
	register(s, op("interview-ask", http.MethodPost, "/interview/{token}/messages", "Write to the organiser"), Public,
		func(ctx context.Context, in *struct {
			Token string `path:"token" pattern:"^[A-Za-z0-9_-]{32}$"`
			Body  struct {
				Text string `json:"text" minLength:"1" maxLength:"500"`
			}
		}) (*empty, error) {
			return &empty{}, s.interviews.Ask(ctx, in.Token, in.Body.Text)
		})
	register(s, op("interview-finish", http.MethodPost, "/interview/{token}/items/{item}/finish", "An interviewer ends the interview going on"), Public,
		func(ctx context.Context, in *interviewItemPath) (*body[interviews.Page], error) {
			return out(s.interviews.Finish(ctx, in.Token, in.Item))
		})
	register(s, op("interview-more", http.MethodPost, "/interview/{token}/items/{item}/more", "An interviewer adds two minutes to the interview going on, out of the time between"), Public,
		func(ctx context.Context, in *interviewItemPath) (*body[interviews.Page], error) {
			return out(s.interviews.More(ctx, in.Token, in.Item))
		})
	register(s, op("interview-leave", http.MethodPost, "/interview/{token}/items/{item}/calls/{call}/leave", "Hang up in one of your calls"), Public,
		func(ctx context.Context, in *interviewLeaveInput) (*empty, error) {
			return &empty{}, s.interviews.Leave(ctx, in.Token, in.Item, in.Attempt, in.Call, in.Cancel)
		})
}

type interviewJoin struct {
	Link string `json:"link"`
}

// maxPeopleFile is far more than a list of names is.
const maxPeopleFile = 5 << 20

var errNotPeople = fault.Invalid("interview_file", "Not a CSV or Excel (.xlsx) file with names and email addresses")

type interviewFileInput struct {
	streamBody
}

// readInterviewPeople finds the names and addresses in a sheet: in each row
// the cell that is an address, and the name in the column its heading calls
// so, or beside it.
func readInterviewPeople(_ context.Context, in *interviewFileInput) (*interviewPeopleRead, error) {
	tooLarge := fault.New(413, "too_large", "The file is larger than 5 MB")
	br := bufio.NewReader(&capped{r: in.body, left: maxPeopleFile, tooLarge: tooLarge})
	head, _ := br.Peek(4)
	var rows sheets.Reader
	if sheets.IsWorkbook(head) {
		tmp, size, err := spool(br, maxPeopleFile, tooLarge)
		if err != nil {
			return nil, err
		}
		defer func() { tmp.Close(); os.Remove(tmp.Name()) }()
		wb, err := sheets.OpenWorkbook(tmp, size)
		if err != nil {
			return nil, errNotPeople
		}
		defer wb.Close()
		rows = wb
	} else {
		d, err := sheets.NewDelimited(br)
		if err != nil {
			return nil, errNotPeople
		}
		rows = d
	}
	o := &interviewPeopleRead{}
	o.Body.People = []interviews.Named{}
	first, last := -1, -1
	for n := 0; len(o.Body.People) < 500; n++ {
		row, err := rows.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if f, ok := fault.As(err); ok {
				return nil, f
			}
			return nil, errNotPeople
		}
		cells := make([]string, len(row.Cells))
		address := ""
		for i, c := range row.Cells {
			cells[i] = strings.TrimSpace(c.Text)
			if address == "" && strings.Contains(cells[i], "@") {
				address = cells[i]
			}
		}
		if n == 0 && address == "" {
			first, last = nameColumns(cells)
			continue
		}
		at := func(i int) string {
			if i >= 0 && i < len(cells) {
				return cells[i]
			}
			return ""
		}
		name := strings.TrimSpace(at(first) + " " + at(last))
		if name == "" {
			for _, c := range cells {
				if c != "" && c != address {
					name = c
					break
				}
			}
		}
		if name != "" {
			o.Body.People = append(o.Body.People, interviews.Named{Name: name, Email: address})
		}
	}
	if len(o.Body.People) == 0 {
		return nil, errNotPeople
	}
	return o, nil
}

// nameColumns finds the name in a sheet's headings: one column, or a first
// and a last name; -1 for none.
func nameColumns(cells []string) (first, last int) {
	first, last = -1, -1
	whole := -1
	for i, c := range cells {
		switch h := strings.ToLower(strings.NewReplacer("_", " ", "-", " ").Replace(c)); {
		case strings.Contains(h, "last name") || strings.Contains(h, "surname") || strings.Contains(h, "family name"):
			last = i
		case strings.Contains(h, "first name") || strings.Contains(h, "given name"):
			first = i
		case whole < 0 && strings.Contains(h, "name"):
			whole = i
		}
	}
	if first < 0 && last < 0 {
		first = whole
	}
	return first, last
}
