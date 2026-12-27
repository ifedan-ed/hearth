package shares

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/ocm"
	"hearth/internal/users"
)

// People on the connected servers (internal/ocm servers.go): when two
// servers list each other, the people of one are found by name in the
// other's Share with, and are then shared with like any name@server. Open
// Cloud Mesh has no such search, so this is Hearth's own: one signed POST
// to the other server's <endPoint>/people, answered only to servers on
// the list.

const (
	// peopleWait is how long a search waits for the other servers: one
	// that is away adds nobody and holds nothing up.
	peopleWait = 2 * time.Second
	// peopleLimit is how many people one server answers with, as the
	// local search does.
	peopleLimit = 10
)

// PeopleRequest is the body of POST /ocm/people.
type PeopleRequest struct {
	SenderDomain string `json:"senderDomain"`
	Query        string `json:"query"`
}

// PeopleAnswer is its answer.
type PeopleAnswer struct {
	People []PersonThere `json:"people"`
}

// PersonThere is a person as their own server names them.
type PersonThere struct {
	Username string `json:"username"`
	Name     string `json:"name"`
}

// RemotePerson is a person found on a connected server: their name, and
// the address to share with (name@server).
type RemotePerson struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// PeopleElsewhere finds people of other servers by name: those actor is in
// touch with (internal/talk invites.go), then those on the connected
// servers, asked all at once. A server that is away, or that does not list this one,
// adds nobody; so does a policy that keeps actor from sharing with other
// servers.
func (s *Service) PeopleElsewhere(ctx context.Context, actor files.User, query string) ([]RemotePerson, error) {
	out := []RemotePerson{}
	query = strings.TrimSpace(query)
	if query == "" || !s.ocm.Enabled() {
		return out, nil
	}
	sh, err := s.sharingOf(ctx, actor.ID)
	if err != nil || sh.NoFederation {
		return out, err
	}
	contacts, err := store.New(s.pool).ServerContacts(ctx, store.ServerContactsParams{UserID: actor.ID, Q: query, Lim: peopleLimit})
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, c := range contacts {
		address := strings.TrimPrefix(c.Username, "@")
		known[address] = true
		out = append(out, RemotePerson{Name: displayOr(c.DisplayName, address), Address: address})
	}
	servers, err := s.ocm.Servers(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, peopleWait)
	defer cancel()
	found := make([][]RemotePerson, len(servers))
	var wg sync.WaitGroup
	for i, srv := range servers {
		wg.Go(func() {
			var err error
			if found[i], err = s.askPeople(ctx, srv.Address, query); err != nil {
				s.log.InfoContext(ctx, "a connected server did not answer a search", "server", srv.ID, "err", err)
			}
		})
	}
	wg.Wait()
	for _, f := range found {
		for _, p := range f {
			if !known[strings.ToLower(p.Address)] {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

// TakenElsewhere says whether address, name@server typed in full, is on a
// server that takes shares, and actor may share with it.
func (s *Service) TakenElsewhere(ctx context.Context, actor files.User, address string) (bool, error) {
	id, err := ocm.ParseCloudID(address)
	if err != nil {
		return false, nil // not typed in full
	}
	sh, err := s.sharingOf(ctx, actor.ID)
	if err != nil || sh.NoFederation {
		return false, err
	}
	return s.ocm.Speaks(ctx, id.BaseURL()), nil
}

// askPeople searches one connected server.
func (s *Service) askPeople(ctx context.Context, address, query string) ([]RemotePerson, error) {
	status, data, err := s.ocm.Post(ctx, address, "/people", PeopleRequest{SenderDomain: s.ocm.Host(), Query: query})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("answered %d", status)
	}
	var answer PeopleAnswer
	if err := json.Unmarshal(data, &answer); err != nil {
		return nil, err
	}
	out := []RemotePerson{}
	for _, p := range answer.People[:min(len(answer.People), peopleLimit)] {
		id, err := ocm.ParseCloudID(p.Username + "@" + strings.TrimPrefix(address, "https://"))
		if err != nil {
			continue
		}
		out = append(out, RemotePerson{Name: displayOr(p.Name, p.Username), Address: id.String()})
	}
	return out, nil
}

// AnswerPeople answers another server's search, when it is on the list
// and signed the request. It finds whom Share with finds here
// (users.SearchPeople's rule), but guests, who take no shares from other
// servers, and people whose policy refuses them.
func (s *Service) AnswerPeople(ctx context.Context, from ocm.Request, in PeopleRequest) (PeopleAnswer, error) {
	out := PeopleAnswer{People: []PersonThere{}}
	if !s.ocm.Enabled() {
		return out, ocm.ErrNotProven
	}
	if err := s.ocm.FromConnected(ctx, from, in.SenderDomain); err != nil {
		return out, err
	}
	query := strings.TrimSpace(in.Query)
	if query == "" {
		return out, nil
	}
	// More rows than are answered with: some may be left out below.
	rows, err := store.New(s.pool).SearchPeople(ctx, store.SearchPeopleParams{Q: query, Lim: 5 * peopleLimit})
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		if len(out.People) == peopleLimit {
			break
		}
		if r.Kind == users.KindGuest {
			continue
		}
		sh, err := s.sharingOf(ctx, r.ID)
		if err != nil {
			return out, err
		}
		if !sh.NoFederation {
			out.People = append(out.People, PersonThere{Username: r.Username, Name: displayOr(r.DisplayName, r.Username)})
		}
	}
	return out, nil
}
