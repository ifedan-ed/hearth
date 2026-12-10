package office

import (
	"context"
	"strings"

	"hearth/internal/db/store"
)

// StandbyRequest asks for what the web app needs to keep an editor ready
// for one kind of document while the person is among their files
// (docs/office-speed-capacity.md, section 7).
type StandbyRequest struct {
	// Ext is the file type the editor is kept ready for (docx, xlsx...).
	Ext string `json:"ext" maxLength:"10"`
	// Dark: the page is drawn dark now (for the person's "as Hearth" theme).
	Dark bool `json:"dark,omitempty"`
	// Phone: the engine's phone editor, as an open with Phone gets it.
	// Hearth's native apps ask for it on a phone, where one web view kept
	// ready is the app's own memory to spend; a phone's browser does not.
	Phone bool `json:"phone,omitempty"`
}

// Standby is the engine's edit page for that file type and the editor's
// settings an open of such a file would post (docs_api_config), so the
// engine's hearth-standby.html can load the application they ask for
// before any document is chosen. Nothing in it is about a file and it
// grants nothing: the open still asks for its own token.
type Standby struct {
	// Action is the engine's edit page for the file type, without a file.
	Action string `json:"action"`
	// Config is docs_api_config, as an open of such a file posts it.
	Config string `json:"config"`
	// EngineOrigin is the origin the standby page is framed from.
	EngineOrigin string `json:"engineOrigin"`
}

// StandbyFor answers a signed-in person's StandbyRequest. Only editing is
// kept ready (reading is the rarer open); the phone's editor when asked,
// with the same choice of the engine's actions as Open's.
func (s *Service) StandbyFor(ctx context.Context, person store.User, in StandbyRequest) (Standby, error) {
	set, err := s.current(ctx)
	if err != nil {
		return Standby{}, err
	}
	if err := set.ready(); err != nil {
		return Standby{}, err
	}
	if ok, err := s.mayUse(ctx, set, person.ID); err != nil || !ok {
		if err == nil {
			err = ErrNotAllowed
		}
		return Standby{}, err
	}
	ext := strings.ToLower(in.Ext)
	if !contains(set.Extensions, ext) {
		return Standby{}, ErrFileType
	}
	d, err := s.discovery(ctx, set)
	if err != nil {
		s.log.WarnContext(ctx, "office: discovery failed", "err", err)
		return Standby{}, ErrUnavailable
	}
	if !d.can(ext, "edit") {
		return Standby{}, ErrFileType
	}
	actions := []string{"edit"}
	if in.Phone {
		actions = []string{"mobileEdit", "edit"}
	}
	action, _, err := d.actionURL(ext, actions...)
	if err != nil {
		return Standby{}, err
	}
	pers, err := s.personalRow(ctx, person.ID)
	if err != nil {
		return Standby{}, err
	}
	dark := pers.Theme == "dark" || pers.Theme == "hearth" && in.Dark
	// Not the app's look: the name setting does not decide which
	// application loads, and the open's own settings replace these.
	cfg, err := s.docsAPIConfig(ctx, set, pers, &person, look{dark: dark})
	if err != nil {
		return Standby{}, err
	}
	return Standby{Action: action, Config: cfg, EngineOrigin: engineOrigin(d.public)}, nil
}
