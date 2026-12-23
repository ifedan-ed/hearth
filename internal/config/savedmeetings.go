package config

import (
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"

	"hearth/internal/conferenceapi"
)

// Meeting services an admin may set up in Administration, Meetings
// instead of in the deployment's settings (internal/meetingsettings keeps
// what they saved, the secrets sealed). Each is read by the very reader
// that reads the environment, over the saved values, so both are checked
// alike. The deployment's settings win: a service it sets up is never
// read from what was saved.

// SavedMeetingFields are the settings an admin can save per service, in
// MeetingSettings' names. Those ending in _FILE are secrets: saved as
// their contents, sealed, and never shown again.
var SavedMeetingFields = map[string][]string{
	"plugnmeet":     {"PLUGNMEET_URL", "PLUGNMEET_API_KEY_FILE", "PLUGNMEET_API_SECRET_FILE"},
	"bigbluebutton": {"BIGBLUEBUTTON_URL", "BIGBLUEBUTTON_SECRET_FILE", "BIGBLUEBUTTON_JOIN_HOSTS"},
	"jitsi":         {"JITSI_URL", "JITSI_APP_ID", "JITSI_APP_SECRET_FILE"},
	"zoom":          MeetingSettings["zoom"],
	"google_meet":   MeetingSettings["google_meet"],
	"teams":         MeetingSettings["teams"],
	"webex":         MeetingSettings["webex"],
}

// SecretField says whether a saved field is a secret.
func SecretField(name string) bool { return strings.HasSuffix(name, "_FILE") }

// savedPath is the stand-in "file" a saved secret is read from.
const savedPath = "saved:"

// readSaved reads one service from saved values (a secret's value is its
// contents) with the environment's reader, and gives what it sets.
func readSaved(public *url.URL, service string, values map[string]string) (func(*Config), error) {
	fields, ok := SavedMeetingFields[service]
	if !ok {
		return nil, errors.New("not a meeting service that can be saved")
	}
	r := &reader{
		get: func(key string) string {
			v, ok := values[key]
			if !ok || !slices.Contains(fields, key) {
				return ""
			}
			if SecretField(key) && v != "" {
				return savedPath + key
			}
			return v
		},
		readFile: func(path string) ([]byte, error) {
			if key, ok := strings.CutPrefix(path, savedPath); ok {
				return []byte(values[key]), nil
			}
			return nil, errors.New("no such saved setting")
		},
	}
	var apply func(*Config)
	switch service {
	case "plugnmeet":
		p := r.plugNmeet(public)
		apply = func(c *Config) { c.PlugNmeet = p }
	case "bigbluebutton":
		b := r.bigBlueButton(public)
		apply = func(c *Config) { c.BigBlueButton = b }
	case "jitsi":
		j := r.jitsi(public)
		apply = func(c *Config) { c.Jitsi = j }
	default:
		regs := r.conferences(public)
		apply = func(c *Config) { c.Conferences = append(c.Conferences, regs...) }
	}
	if err := r.err(); err != nil {
		return nil, err
	}
	return apply, nil
}

// CheckSavedMeeting checks values an admin is saving for a service, as
// the environment's would be checked: nil when Hearth would start with
// them. The errors name the settings, never a value.
func (c *Config) CheckSavedMeeting(service string, values map[string]string) error {
	_, err := readSaved(c.PublicURL, service, values)
	return err
}

// ApplySavedMeetings sets up, from what admins saved (service to values,
// secrets opened), each service the deployment's settings leave off. A
// saved service that no longer reads (a bad value, a changed rule) stays
// off and is named in the error; the others are applied regardless.
func (c *Config) ApplySavedMeetings(saved map[string]map[string]string) error {
	var errs []error
	for _, service := range slices.Sorted(maps.Keys(saved)) {
		if c.MeetingSources[service] == "env" {
			continue
		}
		apply, err := readSaved(c.PublicURL, service, saved[service])
		if err != nil {
			errs = append(errs, errors.New(service+": "+err.Error()))
			continue
		}
		apply(c)
		c.markMeetingSource(service, "saved")
	}
	return errors.Join(errs...)
}

func (c *Config) markMeetingSource(service, source string) {
	if c.MeetingSources == nil {
		c.MeetingSources = map[string]string{}
	}
	c.MeetingSources[service] = source
}

// markEnvMeetings records the services the environment set up.
func (c *Config) markEnvMeetings() {
	on := map[string]bool{
		"talk":          c.Talk.Enabled && c.Talk.Calls.URL != "",
		"plugnmeet":     c.PlugNmeet.URL != "",
		"bigbluebutton": c.BigBlueButton != nil,
		"jitsi":         c.Jitsi.URL != "",
	}
	for _, reg := range c.Conferences {
		on[string(reg.Provider)] = true
	}
	for service, set := range on {
		if set {
			c.markMeetingSource(service, "env")
		}
	}
}

// Registered says whether a provider's app registration is set up.
func (c *Config) Registered(p conferenceapi.Provider) bool {
	for _, reg := range c.Conferences {
		if reg.Provider == p {
			return true
		}
	}
	return false
}
