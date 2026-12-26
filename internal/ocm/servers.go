package ocm

import (
	"context"
	"net/url"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Connected servers: the other Hearth servers an administrator listed
// (Administration, Security). Two servers that list each other let their
// people find each other by name (internal/shares people.go).

var (
	// ErrOff: this server talks to no others.
	ErrOff = fault.New(503, "federation_off", "Sharing with other servers is switched off")

	errAddress    = fault.Invalid("server_address", "Write the other server's address, such as cloud.example.org")
	errOwnAddress = fault.Invalid("server_own", "This is the address of this server")
	errListed     = fault.Conflict("server_listed", "This server is already on the list")
)

// ConnectedServer is another server on the administrator's list.
type ConnectedServer struct {
	ID      int64  `json:"id"`
	Address string `json:"address" doc:"https://cloud.example.org"`
}

// address is a server's in the one form it is listed and compared in: the
// scheme and the host in lower case, no slash at the end.
func (s *Service) address(text string) (string, error) {
	text = strings.TrimSpace(text)
	if !strings.Contains(text, "://") {
		text = "https://" + text
	}
	u, err := url.Parse(text)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(text, "@ ") {
		return "", errAddress
	}
	host := strings.ToLower(u.Host)
	if u.Scheme == "https" {
		host = strings.TrimSuffix(host, ":443")
	}
	out := u.Scheme + "://" + host + strings.TrimRight(u.Path, "/")
	if !s.Reachable(out) {
		return "", errAddress
	}
	return out, nil
}

// Servers is the administrator's list.
func (s *Service) Servers(ctx context.Context) ([]ConnectedServer, error) {
	rows, err := store.New(s.pool).ConnectedServers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ConnectedServer, len(rows))
	for i, r := range rows {
		out[i] = ConnectedServer{ID: r.ID, Address: r.Address}
	}
	return out, nil
}

// Connect puts another server on the list.
func (s *Service) Connect(ctx context.Context, actor audit.Actor, address string) (ConnectedServer, error) {
	if !s.enabled {
		return ConnectedServer{}, ErrOff
	}
	address, err := s.address(address)
	if err != nil {
		return ConnectedServer{}, err
	}
	if SameServer(address, s.origin) {
		return ConnectedServer{}, errOwnAddress
	}
	var row store.ConnectedServer
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if row, err = q.AddConnectedServer(ctx, address); db.NotFound(err) {
			return errListed
		} else if err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.ServerConnected, audit.Target{Type: "server", ID: row.ID, Name: row.Address}, nil)
	})
	return ConnectedServer{ID: row.ID, Address: row.Address}, err
}

// Disconnect takes a server off the list. Shares made with people there
// stay.
func (s *Service) Disconnect(ctx context.Context, actor audit.Actor, id int64) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := q.RemoveConnectedServer(ctx, id)
		if db.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.ServerDisconnected, audit.Target{Type: "server", ID: row.ID, Name: row.Address}, nil)
	})
}

// FromConnected checks that a request comes from a server on the list,
// and is signed by it. server is the one the request names itself.
func (s *Service) FromConnected(ctx context.Context, q Request, server string) error {
	address, err := s.address(server)
	if err != nil {
		return ErrNotProven
	}
	listed, err := store.New(s.pool).IsConnectedServer(ctx, address)
	if err != nil {
		return err
	}
	if !listed {
		return ErrNotProven
	}
	if signed, err := s.Proven(ctx, q, address); err != nil || !signed {
		return ErrNotProven
	}
	return nil
}
