package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth/tries"
	"hearth/internal/fault"
	"hearth/internal/scim"
)

// SCIM 2.0's protocol (RFC 7644; docs/plans/organisations.md, O10): the
// resources Users and Groups under /api/v1/scim/v2, as the directories
// that push (Microsoft Entra, Okta) speak it, with their own token as
// Bearer. internal/scim does the changes; this file reads and writes the
// protocol: the resources' JSON, the filters directories send (eq on
// userName, externalId, displayName, id), pages, PATCH's operations in
// their usual shapes (with and without a path, Entra's "True" as text,
// members by a filter), and errors in SCIM's shape.

// SCIMPath is the base address a directory is given.
const SCIMPath = Prefix + "/scim/v2"

const (
	scimUser  = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimGroup = "urn:ietf:params:scim:schemas:core:2.0:Group"
	scimList  = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimError = "urn:ietf:params:scim:api:messages:2.0:Error"
	scimPatch = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
)

// errSCIMToken answers a wrong or missing token (and provisioning off).
var errSCIMToken = fault.New(401, "unauthorized", "The directory's token is not valid")

// scimRoute is one SCIM address: served by MountSCIM and written into
// the OpenAPI document by documentSCIM from the same list, so the two
// cannot drift apart.
type scimRoute struct {
	method, path, summary string
	// status is the answer on success: 200, 201 for a resource made, 204
	// for one deleted.
	status int
	handle func(w http.ResponseWriter, r *http.Request) error
}

// scimRoutes are SCIM's addresses under SCIMPath.
func (s *Server) scimRoutes() []scimRoute {
	return []scimRoute{
		{"GET", "/ServiceProviderConfig", "What this SCIM service supports (RFC 7643, section 5)", 200, s.scimConfig},
		{"GET", "/ResourceTypes", "The resource types: User and Group", 200, s.scimResourceTypes},
		{"GET", "/Schemas", "The User and Group schemas as RFC 7643 describes them", 200, s.scimSchemas},
		{"GET", "/Users", "Accounts, a page at a time (startIndex, count; eq filters on userName, externalId, id)", 200, s.scimListUsers},
		{"POST", "/Users", "Make an account", 201, s.scimCreateUser},
		{"GET", "/Users/{id}", "One account", 200, s.scimGetUser},
		{"PUT", "/Users/{id}", "Replace an account's attributes", 200, s.scimPutUser},
		{"PATCH", "/Users/{id}", "Change an account (PatchOp: add, replace, remove; active false disables it)", 200, s.scimPatchUser},
		{"DELETE", "/Users/{id}", "Delete an account", 204, s.scimDeleteUser},
		{"GET", "/Groups", "Teams, a page at a time (eq filters on displayName, externalId, id)", 200, s.scimListGroups},
		{"POST", "/Groups", "Make a team", 201, s.scimCreateGroup},
		{"GET", "/Groups/{id}", "One team with its members", 200, s.scimGetGroup},
		{"PUT", "/Groups/{id}", "Replace a team's name and members", 200, s.scimPutGroup},
		{"PATCH", "/Groups/{id}", "Change a team (PatchOp: members added or removed, the name replaced)", 200, s.scimPatchGroup},
		{"DELETE", "/Groups/{id}", "Delete a team", 204, s.scimDeleteGroup},
	}
}

// MountSCIM serves SCIM on the mux.
func (s *Server) MountSCIM(mux Mux) {
	for _, rt := range s.scimRoutes() {
		mux.HandleFunc(rt.method+" "+SCIMPath+rt.path, func(w http.ResponseWriter, r *http.Request) {
			err := s.scimAuth(r)
			if err == nil {
				err = rt.handle(w, r)
			}
			if err != nil {
				s.scimFail(w, r, err)
			}
		})
	}
}

// documentSCIM writes SCIM's addresses into the OpenAPI document. SCIM
// is served beside Huma (its bodies are application/scim+json in RFC
// 7643's shapes, its errors in RFC 7644's), so its operations are added
// by hand: the bodies are described as SCIM objects, with the schemas
// themselves at /scim/v2/Schemas, as directories expect.
func (s *Server) documentSCIM() {
	scimObject := &huma.Schema{Type: huma.TypeObject, AdditionalProperties: true,
		Description: "A SCIM object (RFC 7643): a User, a Group, a ListResponse or a PatchOp, with its schemas array"}
	scimErr := &huma.Schema{Type: huma.TypeObject, AdditionalProperties: true, Required: []string{"schemas", "status"},
		Description: "A SCIM error (RFC 7644, section 3.12): schemas, status as text, scimType, detail",
		Properties: map[string]*huma.Schema{
			"schemas":  {Type: huma.TypeArray, Items: &huma.Schema{Type: huma.TypeString}},
			"status":   {Type: huma.TypeString},
			"scimType": {Type: huma.TypeString},
			"detail":   {Type: huma.TypeString},
		}}
	body := func(sc *huma.Schema) map[string]*huma.MediaType {
		return map[string]*huma.MediaType{"application/scim+json": {Schema: sc}}
	}
	for _, rt := range s.scimRoutes() {
		op := &huma.Operation{
			OperationID: "scim-" + strings.ToLower(rt.method) + strings.NewReplacer("/", "-", "{", "", "}", "").Replace(strings.ToLower(rt.path)),
			Method:      rt.method, Path: strings.TrimPrefix(SCIMPath, Prefix) + rt.path,
			Tags: []string{"SCIM"}, Summary: rt.summary,
			Security:   []map[string][]string{{schemeSCIM: {}}},
			Extensions: map[string]any{"x-access": "scim-token"},
			Responses: map[string]*huma.Response{
				strconv.Itoa(rt.status): {Description: http.StatusText(rt.status)},
				"default":               {Description: "Error", Content: body(scimErr)},
			},
		}
		if rt.status != http.StatusNoContent {
			op.Responses[strconv.Itoa(rt.status)].Content = body(scimObject)
		}
		if strings.Contains(rt.path, "{id}") {
			op.Parameters = []*huma.Param{{Name: "id", In: "path", Required: true, Schema: &huma.Schema{Type: huma.TypeString}}}
		}
		if rt.method == "POST" || rt.method == "PUT" || rt.method == "PATCH" {
			op.RequestBody = &huma.RequestBody{Required: true, Content: body(scimObject)}
		}
		s.api.OpenAPI().AddOperation(op)
	}
}

// scimAuth checks the directory's token, counted as a ticket (256 random
// bits: against the network only).
func (s *Server) scimAuth(r *http.Request) error {
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return s.auth.Ticket(r.Context(), clientOf(r.Context()), tries.SCIM, errSCIMToken, func() (bool, error) {
		return s.scim.Check(r.Context(), strings.TrimSpace(tok))
	})
}

// scimFail writes an error in SCIM's shape.
func (s *Server) scimFail(w http.ResponseWriter, r *http.Request, err error) {
	status, typ, detail := http.StatusInternalServerError, "", "Something went wrong"
	if f, ok := fault.As(err); ok {
		status, detail = f.Status, f.Message
		if status == http.StatusUnprocessableEntity {
			status = http.StatusBadRequest // SCIM's word for a request it cannot take (RFC 7644 3.12)
		}
		switch f.Code {
		case "uniqueness", "mutability", "invalidValue", "invalidFilter", "invalidSyntax", "noTarget", "invalidPath":
			typ = f.Code
		}
	} else {
		s.log.ErrorContext(r.Context(), "scim: request failed", "err", err)
	}
	body := map[string]any{"schemas": []string{scimError}, "status": strconv.Itoa(status), "detail": detail}
	if typ != "" {
		body["scimType"] = typ
	}
	scimWrite(w, status, body)
}

func scimWrite(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/scim+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

var (
	errSCIMFilter = fault.Invalid("invalidFilter", "Only eq filters on userName, externalId, displayName or id are supported")
	errSCIMSyntax = fault.Invalid("invalidSyntax", "Not a SCIM request")
	errSCIMPath   = fault.Invalid("invalidPath", "Not a path Hearth knows")
)

// filterRe reads the filters directories send: attr eq "value".
var filterRe = regexp.MustCompile(`(?i)^\s*([a-zA-Z.]+)\s+eq\s+"((?:[^"\\]|\\.)*)"\s*$`)

// scimFilter is a list's filter: which attribute and value ("" for none).
func scimFilter(r *http.Request) (attr, value string, err error) {
	f := r.URL.Query().Get("filter")
	if f == "" {
		return "", "", nil
	}
	m := filterRe.FindStringSubmatch(f)
	if m == nil {
		return "", "", errSCIMFilter
	}
	v, uerr := strconv.Unquote(`"` + m[2] + `"`)
	if uerr != nil {
		v = m[2]
	}
	return strings.ToLower(m[1]), v, nil
}

// scimPage is a list's startIndex (1-based) and count (at most 200).
func scimPage(r *http.Request) (int, int) {
	start, _ := strconv.Atoi(r.URL.Query().Get("startIndex"))
	count, err := strconv.Atoi(r.URL.Query().Get("count"))
	if start < 1 {
		start = 1
	}
	if err != nil || count > 200 {
		count = 100
	}
	return start, max(count, 0)
}

func (s *Server) scimLocation(kind string, id int64) string {
	return s.cfg.Origin() + SCIMPath + "/" + kind + "/" + strconv.FormatInt(id, 10)
}

func (s *Server) userJSON(u scim.User) map[string]any {
	groups := []map[string]any{}
	for _, g := range u.Groups {
		groups = append(groups, map[string]any{"value": strconv.FormatInt(g.ID, 10), "display": g.Name})
	}
	out := map[string]any{"schemas": []string{scimUser}, "id": strconv.FormatInt(u.ID, 10), "userName": u.UserName,
		"displayName": u.DisplayName, "name": map[string]any{"formatted": u.DisplayName}, "active": u.Active, "groups": groups,
		"meta": map[string]any{"resourceType": "User", "location": s.scimLocation("Users", u.ID)}}
	if u.ExternalID != "" {
		out["externalId"] = u.ExternalID
	}
	if u.Email != "" {
		out["emails"] = []map[string]any{{"value": u.Email, "type": "work", "primary": true}}
	}
	return out
}

func (s *Server) groupJSON(g scim.Group) map[string]any {
	members := []map[string]any{}
	for _, m := range g.Members {
		members = append(members, map[string]any{"value": strconv.FormatInt(m.ID, 10), "display": m.Username,
			"$ref": s.scimLocation("Users", m.ID)})
	}
	out := map[string]any{"schemas": []string{scimGroup}, "id": strconv.FormatInt(g.ID, 10), "displayName": g.DisplayName,
		"members": members, "meta": map[string]any{"resourceType": "Group", "location": s.scimLocation("Groups", g.ID)}}
	if g.ExternalID != "" {
		out["externalId"] = g.ExternalID
	}
	return out
}

func scimListOf(items []map[string]any, total int64, start int) map[string]any {
	return map[string]any{"schemas": []string{scimList}, "totalResults": total, "startIndex": start, "itemsPerPage": len(items), "Resources": items}
}

// scimBody reads a request's JSON (at most 1 MB).
func scimBody(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || json.Unmarshal(b, v) != nil {
		return errSCIMSyntax
	}
	return nil
}

// ------------------------------------------------------------- Users --

func (s *Server) scimListUsers(w http.ResponseWriter, r *http.Request) error {
	attr, v, err := scimFilter(r)
	if err != nil {
		return err
	}
	start, count := scimPage(r)
	var list []scim.User
	var total int64
	switch attr {
	case "":
		list, total, err = s.scim.ListUsers(r.Context(), "", "", start, count)
	case "username", "externalid":
		// An empty value is nobody's (to ListUsers it means no filter).
		if v != "" && attr == "username" {
			list, total, err = s.scim.ListUsers(r.Context(), v, "", start, count)
		} else if v != "" {
			list, total, err = s.scim.ListUsers(r.Context(), "", v, start, count)
		}
	case "id":
		id, perr := scim.ParseID(v)
		if perr == nil {
			var u scim.User
			if u, err = s.scim.GetUser(r.Context(), id); err == nil {
				list, total = []scim.User{u}, 1
			} else if errors.Is(err, scim.ErrNotFound) {
				err = nil
			}
		}
	default:
		return errSCIMFilter
	}
	if err != nil {
		return err
	}
	items := []map[string]any{}
	for _, u := range list {
		items = append(items, s.userJSON(u))
	}
	scimWrite(w, http.StatusOK, scimListOf(items, total, start))
	return nil
}

func (s *Server) scimGetUser(w http.ResponseWriter, r *http.Request) error {
	id, err := scim.ParseID(r.PathValue("id"))
	if err != nil {
		return err
	}
	u, err := s.scim.GetUser(r.Context(), id)
	if err != nil {
		return err
	}
	scimWrite(w, http.StatusOK, s.userJSON(u))
	return nil
}

// scimUserIn is a User resource as a directory sends it.
type scimUserIn struct {
	UserName    *string `json:"userName"`
	ExternalID  *string `json:"externalId"`
	DisplayName *string `json:"displayName"`
	Active      any     `json:"active"`
	Name        *struct {
		Formatted  string `json:"formatted"`
		GivenName  string `json:"givenName"`
		FamilyName string `json:"familyName"`
	} `json:"name"`
	Emails []scimEmail `json:"emails"`
}

type scimEmail struct {
	Value   string `json:"value"`
	Primary any    `json:"primary"`
}

// primaryEmail is the primary address of a list, else its first; nil for
// an empty one.
func primaryEmail(list []scimEmail) *string {
	var out *string
	for i, e := range list {
		if p, _ := scimBool(e.Primary); p || i == 0 {
			out = &e.Value
		}
	}
	return out
}

// change makes the resource a change: the display name from
// displayName, else the name's formatted or given and family names; the
// primary address, else the first.
func (in scimUserIn) change() (scim.UserChange, error) {
	c := scim.UserChange{UserName: in.UserName, ExternalID: in.ExternalID, DisplayName: in.DisplayName}
	if c.DisplayName == nil && in.Name != nil {
		n := strings.TrimSpace(in.Name.Formatted)
		if n == "" {
			n = strings.TrimSpace(in.Name.GivenName + " " + in.Name.FamilyName)
		}
		if n != "" {
			c.DisplayName = &n
		}
	}
	c.Email = primaryEmail(in.Emails)
	if in.Active != nil {
		a, ok := scimBool(in.Active)
		if !ok {
			return c, scim.ErrInvalid
		}
		c.Active = &a
	}
	return c, nil
}

// scimBool reads a boolean as directories send it: true, or Entra's
// "True" as text.
func scimBool(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		switch strings.ToLower(x) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

func (s *Server) scimCreateUser(w http.ResponseWriter, r *http.Request) error {
	var in scimUserIn
	if err := scimBody(r, &in); err != nil {
		return err
	}
	c, err := in.change()
	if err != nil {
		return err
	}
	u, err := s.scim.CreateUser(r.Context(), c)
	if err != nil {
		return err
	}
	w.Header().Set("Location", s.scimLocation("Users", u.ID))
	scimWrite(w, http.StatusCreated, s.userJSON(u))
	return nil
}

func (s *Server) scimPutUser(w http.ResponseWriter, r *http.Request) error {
	id, err := scim.ParseID(r.PathValue("id"))
	if err != nil {
		return err
	}
	var in scimUserIn
	if err := scimBody(r, &in); err != nil {
		return err
	}
	c, err := in.change()
	if err != nil {
		return err
	}
	u, err := s.scim.UpdateUser(r.Context(), id, c)
	if err != nil {
		return err
	}
	scimWrite(w, http.StatusOK, s.userJSON(u))
	return nil
}

// scimPatchIn is a PATCH request.
type scimPatchIn struct {
	Operations []struct {
		Op    string          `json:"op"`
		Path  string          `json:"path"`
		Value json.RawMessage `json:"value"`
	} `json:"Operations"`
}

func (s *Server) scimPatchUser(w http.ResponseWriter, r *http.Request) error {
	id, err := scim.ParseID(r.PathValue("id"))
	if err != nil {
		return err
	}
	var in scimPatchIn
	if err := scimBody(r, &in); err != nil {
		return err
	}
	var c scim.UserChange
	var given, family *string
	for _, op := range in.Operations {
		kind := strings.ToLower(op.Op)
		if kind != "add" && kind != "replace" && kind != "remove" {
			return errSCIMSyntax
		}
		if op.Path == "" {
			// A value object of attributes (Entra sends "name.givenName"
			// as keys too).
			var obj map[string]json.RawMessage
			if json.Unmarshal(op.Value, &obj) != nil {
				return errSCIMSyntax
			}
			for k, v := range obj {
				if err := userAttr(&c, &given, &family, k, v, kind == "remove"); err != nil {
					return err
				}
			}
			continue
		}
		if err := userAttr(&c, &given, &family, op.Path, op.Value, kind == "remove"); err != nil {
			return err
		}
	}
	if c.DisplayName == nil && (given != nil || family != nil) {
		u, err := s.scim.GetUser(r.Context(), id)
		if err != nil {
			return err
		}
		parts := strings.SplitN(u.DisplayName, " ", 2)
		g, f := parts[0], ""
		if len(parts) == 2 {
			f = parts[1]
		}
		if given != nil {
			g = *given
		}
		if family != nil {
			f = *family
		}
		n := strings.TrimSpace(g + " " + f)
		c.DisplayName = &n
	}
	u, err := s.scim.UpdateUser(r.Context(), id, c)
	if err != nil {
		return err
	}
	scimWrite(w, http.StatusOK, s.userJSON(u))
	return nil
}

// emailPath is an address's path as directories write it: emails,
// emails.value, or emails[type eq "work"].value.
var emailPath = regexp.MustCompile(`(?i)^emails(\[[^\]]*\])?(\.value)?$`)

// userAttr applies one attribute of a PATCH to a change.
func userAttr(c *scim.UserChange, given, family **string, path string, raw json.RawMessage, remove bool) error {
	text := func() (*string, error) {
		if remove {
			e := ""
			return &e, nil
		}
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, scim.ErrInvalid
		}
		return &s, nil
	}
	var err error
	switch p := strings.ToLower(path); {
	case p == "active":
		var v any
		if json.Unmarshal(raw, &v) != nil {
			return scim.ErrInvalid
		}
		a, ok := scimBool(v)
		if !ok {
			return scim.ErrInvalid
		}
		c.Active = &a
	case p == "username":
		c.UserName, err = text()
	case p == "externalid":
		c.ExternalID, err = text()
	case p == "displayname", p == "name.formatted":
		c.DisplayName, err = text()
	case p == "name.givenname":
		*given, err = text()
	case p == "name.familyname":
		*family, err = text()
	case p == "name" && !remove:
		// The whole name: its parts, as if each were named.
		var n struct {
			Formatted  *string `json:"formatted"`
			GivenName  *string `json:"givenName"`
			FamilyName *string `json:"familyName"`
		}
		if json.Unmarshal(raw, &n) != nil {
			return scim.ErrInvalid
		}
		if n.Formatted != nil && *n.Formatted != "" && c.DisplayName == nil {
			c.DisplayName = n.Formatted
		}
		if n.GivenName != nil {
			*given = n.GivenName
		}
		if n.FamilyName != nil {
			*family = n.FamilyName
		}
	case emailPath.MatchString(p):
		var list []scimEmail
		if !remove && json.Unmarshal(raw, &list) == nil && len(list) > 0 {
			c.Email = primaryEmail(list)
			return nil
		}
		c.Email, err = text()
	default:
		// Attributes Hearth does not keep (a title, a phone, the
		// enterprise extension's) are accepted and left out, as SCIM
		// lets a service provider do.
	}
	return err
}

func (s *Server) scimDeleteUser(w http.ResponseWriter, r *http.Request) error {
	id, err := scim.ParseID(r.PathValue("id"))
	if err != nil {
		return err
	}
	if err := s.scim.DeleteUser(r.Context(), id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ------------------------------------------------------------ Groups --

func (s *Server) scimListGroups(w http.ResponseWriter, r *http.Request) error {
	attr, v, err := scimFilter(r)
	if err != nil {
		return err
	}
	start, count := scimPage(r)
	var list []scim.Group
	var total int64
	switch attr {
	case "":
		list, total, err = s.scim.ListGroups(r.Context(), "", "", start, count)
	case "displayname", "externalid":
		if v != "" && attr == "displayname" {
			list, total, err = s.scim.ListGroups(r.Context(), v, "", start, count)
		} else if v != "" {
			list, total, err = s.scim.ListGroups(r.Context(), "", v, start, count)
		}
	case "id":
		if id, perr := scim.ParseID(v); perr == nil {
			var g scim.Group
			if g, err = s.scim.GetGroup(r.Context(), id); err == nil {
				list, total = []scim.Group{g}, 1
			} else if errors.Is(err, scim.ErrNotFound) {
				err = nil
			}
		}
	default:
		return errSCIMFilter
	}
	if err != nil {
		return err
	}
	items := []map[string]any{}
	for _, g := range list {
		items = append(items, s.groupJSON(g))
	}
	scimWrite(w, http.StatusOK, scimListOf(items, total, start))
	return nil
}

func (s *Server) scimGetGroup(w http.ResponseWriter, r *http.Request) error {
	id, err := scim.ParseID(r.PathValue("id"))
	if err != nil {
		return err
	}
	g, err := s.scim.GetGroup(r.Context(), id)
	if err != nil {
		return err
	}
	scimWrite(w, http.StatusOK, s.groupJSON(g))
	return nil
}

// scimGroupIn is a Group resource as a directory sends it.
// Members are named by Hearth's account ids (the Users' id).
type scimGroupIn struct {
	DisplayName string       `json:"displayName"`
	ExternalID  *string      `json:"externalId"`
	Members     []scimMember `json:"members"`
}

type scimMember struct {
	Value string `json:"value"`
}

// memberIDs are members' account ids; one that is not a number is
// refused.
func memberIDs(ms []scimMember) ([]int64, error) {
	out := []int64{}
	for _, m := range ms {
		id, err := scim.ParseID(m.Value)
		if err != nil {
			return nil, scim.ErrInvalid
		}
		out = append(out, id)
	}
	return out, nil
}

func (s *Server) scimCreateGroup(w http.ResponseWriter, r *http.Request) error {
	var in scimGroupIn
	if err := scimBody(r, &in); err != nil {
		return err
	}
	ids, err := memberIDs(in.Members)
	if err != nil {
		return err
	}
	ext := ""
	if in.ExternalID != nil {
		ext = *in.ExternalID
	}
	g, err := s.scim.CreateGroup(r.Context(), in.DisplayName, ext, ids)
	if err != nil {
		return err
	}
	w.Header().Set("Location", s.scimLocation("Groups", g.ID))
	scimWrite(w, http.StatusCreated, s.groupJSON(g))
	return nil
}

func (s *Server) scimPutGroup(w http.ResponseWriter, r *http.Request) error {
	id, err := scim.ParseID(r.PathValue("id"))
	if err != nil {
		return err
	}
	var in scimGroupIn
	if err := scimBody(r, &in); err != nil {
		return err
	}
	ids, err := memberIDs(in.Members)
	if err != nil {
		return err
	}
	if err := s.scim.RenameGroup(r.Context(), id, in.DisplayName, in.ExternalID); err != nil {
		return err
	}
	if err := s.scim.SetMembers(r.Context(), id, ids); err != nil {
		return err
	}
	return s.scimGetGroupAfter(w, r.Context(), id)
}

func (s *Server) scimGetGroupAfter(w http.ResponseWriter, ctx context.Context, id int64) error {
	g, err := s.scim.GetGroup(ctx, id)
	if err != nil {
		return err
	}
	scimWrite(w, http.StatusOK, s.groupJSON(g))
	return nil
}

// memberFilter is a member named in a path: members[value eq "12"].
var memberFilter = regexp.MustCompile(`(?i)^members\[\s*value\s+eq\s+"([^"]*)"\s*\]$`)

func (s *Server) scimPatchGroup(w http.ResponseWriter, r *http.Request) error {
	id, err := scim.ParseID(r.PathValue("id"))
	if err != nil {
		return err
	}
	if _, err := s.scim.GetGroup(r.Context(), id); err != nil {
		return err
	}
	var in scimPatchIn
	if err := scimBody(r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	for _, op := range in.Operations {
		kind := strings.ToLower(op.Op)
		if kind != "add" && kind != "replace" && kind != "remove" {
			return errSCIMSyntax
		}
		path := strings.ToLower(op.Path)
		var members []scimMember
		switch {
		case path == "" && kind != "remove":
			var obj scimGroupIn
			if json.Unmarshal(op.Value, &obj) != nil {
				return errSCIMSyntax
			}
			if err := s.scim.RenameGroup(ctx, id, obj.DisplayName, obj.ExternalID); err != nil {
				return err
			}
			if obj.Members != nil {
				ids, err := memberIDs(obj.Members)
				if err != nil {
					return err
				}
				if kind == "replace" {
					err = s.scim.SetMembers(ctx, id, ids)
				} else {
					err = s.scim.Members(ctx, id, ids, nil)
				}
				if err != nil {
					return err
				}
			}
		case path == "displayname" && kind != "remove":
			var name string
			if json.Unmarshal(op.Value, &name) != nil {
				return scim.ErrInvalid
			}
			if err := s.scim.RenameGroup(ctx, id, name, nil); err != nil {
				return err
			}
		case path == "externalid":
			ext := ""
			if kind != "remove" && json.Unmarshal(op.Value, &ext) != nil {
				return scim.ErrInvalid
			}
			if err := s.scim.RenameGroup(ctx, id, "", &ext); err != nil {
				return err
			}
		case path == "members":
			if len(op.Value) > 0 && json.Unmarshal(op.Value, &members) != nil {
				return scim.ErrInvalid
			}
			ids, err := memberIDs(members)
			if err != nil {
				return err
			}
			switch kind {
			case "add":
				err = s.scim.Members(ctx, id, ids, nil)
			case "remove":
				if len(op.Value) == 0 {
					err = s.scim.SetMembers(ctx, id, nil) // no value: every member goes
				} else {
					err = s.scim.Members(ctx, id, nil, ids)
				}
			default:
				err = s.scim.SetMembers(ctx, id, ids)
			}
			if err != nil {
				return err
			}
		case memberFilter.MatchString(op.Path) && kind == "remove":
			uid, err := scim.ParseID(memberFilter.FindStringSubmatch(op.Path)[1])
			if err != nil {
				return scim.ErrInvalid
			}
			if err := s.scim.Members(ctx, id, nil, []int64{uid}); err != nil {
				return err
			}
		default:
			return errSCIMPath
		}
	}
	return s.scimGetGroupAfter(w, ctx, id)
}

func (s *Server) scimDeleteGroup(w http.ResponseWriter, r *http.Request) error {
	id, err := scim.ParseID(r.PathValue("id"))
	if err != nil {
		return err
	}
	if err := s.scim.DeleteGroup(r.Context(), id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ------------------------------------------------------- discovery --

func (s *Server) scimConfig(w http.ResponseWriter, _ *http.Request) error {
	no := map[string]any{"supported": false}
	scimWrite(w, http.StatusOK, map[string]any{
		"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
		"patch":   map[string]any{"supported": true}, "bulk": map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter": map[string]any{"supported": true, "maxResults": 200}, "changePassword": no, "sort": no, "etag": no,
		"authenticationSchemes": []map[string]any{{"type": "oauthbearertoken", "name": "Bearer token", "description": "The token made in Administration, Sign-in"}},
	})
	return nil
}

func (s *Server) scimResourceTypes(w http.ResponseWriter, _ *http.Request) error {
	rt := func(name, schema string) map[string]any {
		return map[string]any{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"}, "id": name, "name": name,
			"endpoint": "/" + name + "s", "schema": schema}
	}
	items := []map[string]any{rt("User", scimUser), rt("Group", scimGroup)}
	scimWrite(w, http.StatusOK, scimListOf(items, int64(len(items)), 1))
	return nil
}

func (s *Server) scimSchemas(w http.ResponseWriter, _ *http.Request) error {
	sc := func(id, name string) map[string]any {
		return map[string]any{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:Schema"}, "id": id, "name": name}
	}
	items := []map[string]any{sc(scimUser, "User"), sc(scimGroup, "Group")}
	scimWrite(w, http.StatusOK, scimListOf(items, int64(len(items)), 1))
	return nil
}
