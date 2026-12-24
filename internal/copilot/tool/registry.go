package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"hearth/internal/llm"
)

// Module is one area's tools (files, mail, calendars and the rest), as
// its package in internal/copilot/tools returns them. The module's name
// is the tools' group: what the chat's tool menu switches on and off
// together (a later step), and the label metrics and admins see.
type Module struct {
	Name  string
	Tools []*Tool
	// OnDemand, when set, keeps the module's tools out of a turn's tool
	// list until the chat needs them (Maintainer, 2026-11-25: more tools,
	// never slower). Every tool declared in a request is read by the
	// model before its first word, so a group a question does not need
	// costs every question time: the reads over the person's own data
	// stay always offered, and the many actions and outside tools
	// (sending mail, editing files, the web, the literature) wait behind
	// one small tool, load_tools, that names the groups in a line each.
	OnDemand *OnDemand
	// Reach are the person's areas (areas.go) the services this module
	// was given can reach: every one of its tools must say how it stands
	// to each (Tool.Areas), or the registry refuses to start. Set where
	// the modules are listed, from the services themselves
	// (internal/copilot/tools, All), never by hand.
	Reach []string
}

// OnDemand says how a module offered on demand is found.
type OnDemand struct {
	// Summary is the group's line in load_tools' description: what its
	// tools do, in a few words ("send, reply to, forward, move, archive
	// or mark mail"). Short: it is read with every question.
	Summary string
	// Hints are words that, in the person's question, load the group
	// from the first step (lower case, whole words: "send", "reply"), so
	// the usual ways of asking skip load_tools' extra round. A hint
	// that misses costs only that round; one that matches a question
	// that does not need the group costs only that question's tokens.
	Hints []string
}

// LoadTools is the name of the tool that loads groups offered on demand.
const LoadTools = "load_tools"

// Registry holds every tool, in the order the model is told of them.
// It is built once at start and only read afterwards, so it needs no
// lock.
type Registry struct {
	byName map[string]*Tool
	group  map[string]string
	order  []*Tool
	// onDemand are the groups offered on demand, in registration order,
	// with the words that load them; hints is one pattern per group.
	onDemand []string
	hints    map[string]*regexp.Regexp
	// wire is each tool as the model is told of it, made once: the list
	// sent with every turn stays byte-for-byte the same, so providers'
	// prompt caches keep hitting (C7).
	wire map[string]llm.Tool
	// whole are, for each tool that is nothing without one of the
	// person's areas (Areas: Whole), the settings that say the area is
	// off (PersonOff), and the area each stands for: made once, so the
	// check on every offer and call is a map lookup per area.
	whole map[string][]areaKey
}

// areaKey is one area a tool needs, with the setting that switches it
// off.
type areaKey struct{ area, setting string }

// NewRegistry checks every module's tools (Validate) and holds them.
// Any problem in any tool is returned, all at once, so a missing
// permission check or a repeated name stops the server from starting
// rather than reaching a person.
func NewRegistry(mods ...Module) (*Registry, error) {
	r := &Registry{byName: map[string]*Tool{}, group: map[string]string{}, wire: map[string]llm.Tool{}, hints: map[string]*regexp.Regexp{},
		whole: map[string][]areaKey{}}
	var errs []error
	var lines []string
	for _, m := range mods {
		if m.Name == "" || !nameRe.MatchString(m.Name) {
			errs = append(errs, fmt.Errorf("module %q: a name of lower case letters", m.Name))
		}
		if d := m.OnDemand; d != nil {
			if strings.TrimSpace(d.Summary) == "" {
				errs = append(errs, fmt.Errorf("module %q: offered on demand without a summary for load_tools", m.Name))
			}
			r.onDemand = append(r.onDemand, m.Name)
			lines = append(lines, m.Name+": "+d.Summary)
			if len(d.Hints) > 0 {
				words := make([]string, len(d.Hints))
				for i, h := range d.Hints {
					words[i] = regexp.QuoteMeta(strings.ToLower(h))
				}
				r.hints[m.Name] = regexp.MustCompile(`\b(` + strings.Join(words, "|") + `)\b`)
			}
		}
		for _, t := range m.Tools {
			if err := t.Validate(); err != nil {
				errs = append(errs, err)
				continue
			}
			if _, dup := r.byName[t.Name]; dup {
				errs = append(errs, fmt.Errorf("tool %q: registered twice (modules %s and %s)", t.Name, r.group[t.Name], m.Name))
				continue
			}
			if err := checkAreas(t, m.Reach); err != nil {
				errs = append(errs, err)
				continue
			}
			// In the settings' order, so a refusal names the same switch
			// every time.
			for _, a := range AllAreas {
				if t.Areas[a] == Whole {
					r.whole[t.Name] = append(r.whole[t.Name], areaKey{area: a, setting: PersonOff(a)})
				}
			}
			r.byName[t.Name], r.group[t.Name] = t, m.Name
			r.order = append(r.order, t)
			desc := t.Description
			if t.Kind == Action {
				desc += " The person is asked to confirm before it runs."
			}
			r.wire[t.Name] = llm.Tool{Name: t.Name, Description: desc, Parameters: json.RawMessage(t.Params)}
		}
	}
	if len(r.onDemand) > 0 {
		lt := r.loader(lines)
		if _, dup := r.byName[lt.Name]; dup {
			errs = append(errs, fmt.Errorf("tool %q: the name is the registry's own", lt.Name))
		} else {
			r.byName[lt.Name], r.group[lt.Name] = lt, "copilot"
			r.order = append(r.order, lt)
			r.wire[lt.Name] = llm.Tool{Name: lt.Name, Description: lt.Description, Parameters: json.RawMessage(lt.Params)}
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return r, nil
}

// loader is load_tools: the one tool that stands for every group offered
// on demand, its description a line per group. Calling it changes
// nothing; the loop sees the call in the chat's history and offers the
// groups' tools from the next step on, for the rest of the chat
// (Wanted), so a chat's tool list only grows and providers' prompt
// caches keep their prefix.
func (r *Registry) loader(lines []string) *Tool {
	enum, _ := json.Marshal(r.onDemand)
	return &Tool{
		Name:  LoadTools,
		Title: "Load more tools",
		Description: "Load more tools into this chat when the person asks for something the tools you have cannot do. Groups: " +
			strings.Join(lines, "; ") + ".",
		Params:   `{"type":"object","properties":{"groups":{"type":"array","items":{"type":"string","enum":` + string(enum) + `}}},"required":["groups"]}`,
		Access:   Access{Area: "copilot", Check: "none of its own: it only names tools, each of which makes its own check as the person when called"},
		Parallel: true, Timeout: 5 * time.Second, MaxResult: 4000,
		Label: func(Args) string { return "Getting more tools" },
		Quiet: true,
		// Its result names tools, in Hearth's own words.
		Fixed: true,
		Run: func(_ context.Context, c *Call) (Result, error) {
			var names []string
			kept := "" // the first area that keeps a tool of these groups out
			for _, g := range c.Args.Strs("groups") {
				if !slices.Contains(r.onDemand, g) {
					return Result{}, Refuse("no group " + g + "; the groups are " + strings.Join(r.onDemand, ", "))
				}
				for _, t := range r.order {
					if r.group[t.Name] != g {
						continue
					}
					if r.usable(t, c.Settings) {
						names = append(names, t.Name)
					} else if a := r.areaOff(t.Name, c.Settings); a != "" && kept == "" {
						kept = a
					}
				}
			}
			if len(names) == 0 {
				// Nothing to load because of one of the person's switches:
				// said, so the model can tell them why and looks for no
				// other way in.
				if kept != "" {
					return Result{}, SwitchedOff(kept)
				}
				return Result{}, Refuse("none of these tools can be used on this server now")
			}
			return Result{Text: "Loaded: " + strings.Join(names, ", ") + ". Call them now.", Note: Count(len(names), "tool")}, nil
		},
	}
}

// OnDemandGroup is the group offered on demand that a tool belongs to
// ("" for a tool always offered).
func (r *Registry) OnDemandGroup(name string) string {
	if g := r.group[name]; slices.Contains(r.onDemand, g) {
		return g
	}
	return ""
}

// Wanted are the groups offered on demand that one step of a chat
// offers: those whose words are in the question being answered (Hints),
// those load_tools named earlier in the chat's branch (loads), and
// those whose tools the branch has called (used: a chat that sent a
// mail keeps the mail tools, so its tool list does not shrink between
// turns and the history never names a tool the request does not
// declare).
func (r *Registry) Wanted(question string, loads, used []string) map[string]bool {
	if len(r.onDemand) == 0 {
		return nil
	}
	want := map[string]bool{}
	q := strings.ToLower(question)
	for g, re := range r.hints {
		if re.MatchString(q) {
			want[g] = true
		}
	}
	for _, g := range loads {
		if slices.Contains(r.onDemand, g) {
			want[g] = true
		}
	}
	for _, n := range used {
		if g := r.OnDemandGroup(n); g != "" {
			want[g] = true
		}
	}
	return want
}

// Get is a registered tool by name.
func (r *Registry) Get(name string) (*Tool, bool) {
	t, ok := r.byName[name]
	return t, ok
}

// Declaration is a tool as the model is told of it (offered now or not):
// what each turn that offers it carries.
func (r *Registry) Declaration(name string) (llm.Tool, bool) {
	t, ok := r.wire[name]
	return t, ok
}

// Group is the module a tool belongs to.
func (r *Registry) Group(name string) string { return r.group[name] }

// All are every registered tool in order, offered now or not (the
// admins' limits list them all).
func (r *Registry) All() []*Tool { return slices.Clone(r.order) }

// Offered says whether a tool can be called now (registered, its Needs
// met and its admin setting, if any, filled in settings).
func (r *Registry) Offered(name string, settings map[string]string) (*Tool, bool) {
	t, ok := r.byName[name]
	if !ok || !r.usable(t, settings) {
		return nil, false
	}
	return t, true
}

// usable: a tool's service is there, its admin setting is filled, its
// module is not switched off (Off: the memory), and none of the person's
// areas it is nothing without (Areas: Whole) is switched off. It runs
// for every tool of every offer and for every call, so it asks nothing:
// map lookups only.
func (r *Registry) usable(t *Tool, settings map[string]string) bool {
	if t.Needs != nil && !t.Needs() || t.Setting != "" && settings[t.Setting] == "" || settings[Off(r.group[t.Name])] != "" || settings[OffTool(t.Name)] != "" {
		return false
	}
	return r.areaOff(t.Name, settings) == ""
}

// AreaOff is the first of the person's areas a tool is nothing without
// (Areas: Whole) that is switched off in these settings ("" when none
// is, or there is no such tool): why a tool is not offered, asked of
// the registry rather than read from a refusal's words.
func (r *Registry) AreaOff(name string, settings map[string]string) string {
	return r.areaOff(name, settings)
}

// areaOff is AreaOff for a tool known to the registry.
func (r *Registry) areaOff(name string, settings map[string]string) string {
	for _, k := range r.whole[name] {
		if settings[k.setting] != "" {
			return k.area
		}
	}
	return ""
}

// NotOffered is what the model is told when it calls a tool that cannot
// be called now: a tool kept out by one of the person's switches says
// which (so the model can tell the person, and does not look for another
// way in), anything else that there is no such tool.
func (r *Registry) NotOffered(name string, settings map[string]string) string {
	if _, ok := r.byName[name]; ok {
		if a := r.areaOff(name, settings); a != "" {
			return "Could not: " + switchedOff(a) + "."
		}
	}
	return "Could not: there is no tool " + name + "."
}

// Off is the turn's setting that keeps a module's tools from a person
// who switched it off as a whole (the memory; the index's search with
// every area off): set, the module is not
// offered, loaded or run. The person's four areas are not switched by
// module but by what each tool reaches (PersonOff, areas.go).
func Off(module string) string { return "off:" + module }

// OffTool is the turn's setting that keeps one tool from everybody: the
// app it works on is switched off on this server (internal/appswitch).
func OffTool(name string) string { return "off-tool:" + name }

// PersonOff is the turn's setting saying a person, or their
// organisation's policy, keeps the Copilot out of one of their areas
// (AreaMail, AreaFiles, AreaCalendar, AreaNotes).
func PersonOff(area string) string { return "person-off:" + area }

// Offer is what one turn offers: the tools whose Needs are met, as the
// model is told of them, and the names of the actions among them (the
// instructions name those, so the model knows what it can only propose).
type Offer struct {
	Tools   []llm.Tool
	Actions []string
}

// Offer is the tools that can be called now, in registration order:
// every module's but those offered on demand, which come only when
// loaded names their group (Wanted). With nothing loaded the list is the
// same, byte for byte, on every turn of every chat.
func (r *Registry) Offer(loaded map[string]bool, settings map[string]string) Offer {
	var o Offer
	for _, t := range r.order {
		if !r.usable(t, settings) {
			continue
		}
		if g := r.OnDemandGroup(t.Name); g != "" && !loaded[g] {
			continue
		}
		o.Tools = append(o.Tools, r.wire[t.Name])
		if t.Kind == Action {
			o.Actions = append(o.Actions, t.Name)
		}
	}
	return o
}
