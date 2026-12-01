package gui

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/agent"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
)

// Which of the catalog an agent's lists show, picked one model at a time
// on the Agents page (settings.HiddenModels, or settings.PickedModels for an
// agent shown only the models picked, #1337): the line under an agent's
// name counts them, and opens the list to pick in.

// modelCountJSON is how many models an agent's lists show, of those its
// visibility gives it.
type modelCountJSON struct {
	Shown  int `json:"shown"`
	Listed int `json:"listed"`
	// By is the models shown by whose they are, a connected agent's
	// expanded row's chips (OpenAI 6 · OpenRouter 24)
	By []modelGroupJSON `json:"by,omitempty"`
	// Names are the first few models shown by name, for a row that says
	// which it lists rather than how many (Claude Desktop's)
	Names []string `json:"names,omitempty"`
	// Menu is how many of them the agent's app's model menu takes at most,
	// when it takes fewer than magpie may list (agentMenus): the row says
	// when the rest are left out
	Menu int `json:"menu,omitempty"`
}

// agentMenus is how many models an agent's app's menu takes. The Codex
// app asks Codex's app-server for model/list with limit 100 and never for
// the next page (ChatGPT.app 26.930), so a model past them can't be picked
// there; the Codex CLI's /model asks for every one (#1262). Antigravity's
// backend keeps the first 32 of a gateway's catalog entries
// (gateway.AntigravityMenuMax), so the rest were missing from its menu
// while the row counted them (0xBCD18E on X); the levels of the model it
// starts on take some of them (gateway.AntigravityMenuModels). By the
// agent's own id: a WSL twin has no app.
var agentMenus = map[string]func() int{
	"codex":       func() int { return 100 },
	"antigravity": gateway.AntigravityMenuModels,
}

// agentMenu is how many models agent id's app's menu takes, 0 for every
// one (agentMenus).
func agentMenu(id string) int {
	if f := agentMenus[id]; f != nil {
		return f()
	}
	return 0
}

// countNames is how many models' names modelCount gives.
const countNames = 3

// modelGroupJSON is how many of the models shown one provider (or the
// routing groups) gives.
type modelGroupJSON struct {
	Name  string   `json:"name"`
	Icon  string   `json:"icon,omitempty"`
	Icons []string `json:"icons,omitempty"`
	N     int      `json:"n"`
}

// agentModelJSON is a model an agent may be shown, as the list draws it.
type agentModelJSON struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Group string   `json:"group"` // its provider's name, or "Routing groups"
	Icon  string   `json:"icon,omitempty"`
	Icons []string `json:"icons,omitempty"`
	// Logo is its maker's: known by the model's family, or its provider's
	// when that is the maker; "" when neither says, and for a group, which
	// has Icons
	Logo string `json:"logo,omitempty"`
	// Maker is its maker's logo as a provider's editor groups it
	// (modelMaker), which the list groups it by when asked to (elis_pina
	// on X); "" for a group and a maker magpie doesn't know
	Maker   string `json:"maker,omitempty"`
	Context int    `json:"context,omitempty"`
	// Released is the day it came out (provider.Entry.ReleaseDate), which
	// the list puts each provider's or maker's newest first by unless the
	// user dragged an order (elis_pina on X); "" for a group and an undated one
	Released string `json:"released,omitempty"`
	Hidden   bool   `json:"hidden,omitempty"`
	// InUse: the agent is set to it, so it can't be taken out
	InUse bool `json:"inUse,omitempty"`
	// Own: one of Codex's own, a ChatGPT account's, which Codex lists
	// ahead of magpie's until the user puts them in an order (#855)
	Own bool `json:"own,omitempty"`
	// Kept: the agent's visibility (magpie visible) keeps it out of its
	// lists, so it is off; ticked, the list sends it as widen, and its
	// provider or group is listed (whysugarsweet on X)
	Kept bool `json:"kept,omitempty"`
	// Off: turned off for every agent on the Gateway page
	// (provider.AgentsOff), so it is hidden and not to be ticked here; the
	// agent's own pick of it is kept for when it is turned on there
	Off bool `json:"off,omitempty"`
}

// takesCatalog reports whether an agent picks among magpie's catalog: some
// option of a field of its is a catalog entry.
func takesCatalog(fields []fieldJSON) bool {
	for _, f := range fields {
		for _, o := range f.Options {
			if o.Ref != "" {
				return true
			}
		}
	}
	return false
}

// agentFields are an agent's pickers as the Agents page draws them.
func agentFields(a *agent.Agent, vals map[string]string) []fieldJSON {
	return fieldsOf(a, vals, false)
}

// ownFields are its settings of the user's own (agent.Field.Own), which
// its Settings fold under Advanced and no picker draws.
func ownFields(a *agent.Agent, vals map[string]string) []fieldJSON {
	return fieldsOf(a, vals, true)
}

func fieldsOf(a *agent.Agent, vals map[string]string, own bool) []fieldJSON {
	out := []fieldJSON{}
	// read once an agent, for a field that offers routing groups
	unserved := sync.OnceValue(func() []provider.UnservedGroup { return provider.UnservedGroups(a.ListsFor()) })
	for i, f := range a.Fields {
		if f.Own != own {
			continue
		}
		opts := a.Picks(f, vals)
		if opts == nil {
			opts = []agent.Option{}
		}
		out = append(out, fieldJSON{Key: f.Key, Label: f.Label, Value: vals[f.Key], Options: opts,
			Unserved: unservedIn(opts, i == 0 && !own, unserved)})
	}
	return out
}

// unservedIn are the user's routing groups a field's picker shows, not to
// be picked, each with why its options lack it: for a field that offers
// routing groups, or the agent's model field (its first) when it offers
// magpie's models and not one group, as with every group of the user's
// left out. A group's value is as the field gives magpie's models
// (Codex's group/<id>, another agent's magpie/group/<id>).
func unservedIn(opts []agent.Option, first bool, unserved func() []provider.UnservedGroup) []unservedJSON {
	prefix, ok, groups := "", false, false
	for _, o := range opts {
		if o.Ref == "" || !strings.HasSuffix(o.Value, o.Ref) {
			continue
		}
		if o.Group == agent.RoutingGroups {
			groups = true
		}
		if !ok || o.Group == agent.RoutingGroups {
			prefix, ok = strings.TrimSuffix(o.Value, o.Ref), true
		}
	}
	if !ok || !groups && !first {
		return nil
	}
	var out []unservedJSON
	for _, g := range unserved() {
		if slices.ContainsFunc(opts, func(o agent.Option) bool { return o.Ref == g.Ref }) {
			continue
		}
		// one the agent's lists offer and the field doesn't: an agent that
		// can't take its members (a protocol none of them speaks)
		why := cmp.Or(g.Why, provider.WhyGroupAgentCant)
		out = append(out, unservedJSON{Value: prefix + g.Ref, Label: g.Name, Icons: g.Icons, Ref: g.Ref, Why: why,
			Pick: g.Pickable()})
	}
	return out
}

// agentModelCount is the line under an agent's name, nil for an agent that
// doesn't pick among the catalog nor has its menu from the gateway's list
// (agent.ListsModels). Its pickers list only the models shown, so
// with every one taken out they have no catalog entry left, yet the line is
// the one way to put them back (#356): it stays while any is hidden.
func agentModelCount(a *agent.Agent, fields []fieldJSON) *modelCountJSON {
	id := a.ListsFor()
	if takesCatalog(fields) || a.ListsModels {
		c := modelCount(id)
		c.Menu = agentMenu(a.ID)
		return c
	}
	if _, only := provider.PickedModels(id); !only && len(provider.HiddenModels(id)) == 0 && len(provider.AgentsOff()) == 0 {
		return nil
	}
	if c := modelCount(id); c.Shown < c.Listed {
		c.Menu = agentMenu(a.ID)
		return c
	}
	return nil
}

// modelCounts keeps each agent's count while provider.StampNow stays the
// same, for a minute at most, as the agents' model lists are kept
// (agent's magpieModelsFor): every poll of the Agents page counted each
// agent's list anew, ListedFor built whole for a number (0.27 GB of the
// 2.6 GB a real config allocated over 20 polls).
var modelCounts struct {
	sync.Mutex
	m map[string]keptCount
}

type keptCount struct {
	c     modelCountJSON
	stamp provider.Stamp
	at    time.Time
}

// modelCountFor is how long a count is kept while the stamp says nothing
// changed: what it can't see (another app rewriting an account's file, a
// model retired by its date) reaches the count within it.
const modelCountFor = time.Minute

func modelCount(id string) *modelCountJSON {
	modelCounts.Lock()
	k, ok := modelCounts.m[id]
	modelCounts.Unlock()
	// the stamp is read before the count is made: a change while it is
	// moves it past the one kept, and the next call counts again
	stamp := provider.StampNow()
	if !ok || k.stamp != stamp || time.Since(k.at) >= modelCountFor {
		k = keptCount{countModels(id), stamp, time.Now()}
		modelCounts.Lock()
		if modelCounts.m == nil {
			modelCounts.m = map[string]keptCount{}
		}
		modelCounts.m[id] = k
		modelCounts.Unlock()
	}
	c := k.c
	c.By, c.Names = slices.Clone(c.By), slices.Clone(c.Names)
	return &c
}

func countModels(id string) modelCountJSON {
	listed, _ := provider.ListedFor(id)
	off := provider.ModelOff(id)
	c := &modelCountJSON{Listed: len(listed)}
	at := map[string]int{}
	for _, e := range listed {
		if off(e.ID) {
			continue
		}
		c.Shown++
		if len(c.Names) < countNames {
			c.Names = append(c.Names, cmp.Or(e.Name, e.Model, e.ID))
		}
		g := modelGroupJSON{Name: e.Provider.Name, Icon: e.Provider.Icon}
		if e.Group != "" {
			g = modelGroupJSON{Name: agent.RoutingGroups, Icons: e.Icons}
		}
		i, ok := at[g.Name]
		if !ok {
			i = len(c.By)
			at[g.Name] = i
			c.By = append(c.By, g)
		}
		c.By[i].N++
	}
	return *c
}

// usedBy reports whether one of the agent's values is the entry: its id,
// with a prefix the agent's files give it (magpie/…), or, for the agent's
// own account, the vendor's model id alone.
func usedBy(a *agent.Agent, vals map[string]string, e provider.Entry) bool {
	for _, v := range vals {
		if v == "" {
			continue
		}
		if v == e.ID || strings.HasSuffix(v, "/"+e.ID) {
			return true
		}
		if acc := e.Provider.Account; e.Group == "" && acc != nil && acc.Agent == a.ListsFor() && v == e.Model {
			return true
		}
	}
	return false
}

func agentModelList(a *agent.Agent) []agentModelJSON {
	id := a.ListsFor()
	listed, kept := provider.ListedFor(id)
	off, every := provider.ModelOff(id), provider.AgentsOff()
	vals := a.Values()
	out := []agentModelJSON{}
	// the ones its visibility keeps after the rest, off, so a provider
	// added after the agent was narrowed is still in its list to tick
	n := len(listed)
	for i, e := range append(listed, kept...) {
		m := agentModelJSON{ID: e.ID, Name: e.Name, Group: e.Provider.Name, Icon: e.Provider.Icon, Context: e.Context,
			Hidden: off(e.ID), InUse: usedBy(a, vals, e), Own: id == "codex" && provider.CodexOwn(e), Off: every[e.ID]}
		if i >= n {
			m.Hidden, m.Kept = true, true
		}
		if m.Name == "" {
			m.Name = e.Model
		}
		m.Maker = modelMaker(e.Model, e.Name)
		m.Logo, m.Released = m.Maker, e.ReleaseDate()
		if e.Group != "" {
			// a group shows its providers' icons, as it does everywhere else
			m.Group, m.Icons, m.Logo, m.Maker = agent.RoutingGroups, e.Icons, "", ""
		} else if m.Logo == "" {
			if p := provider.Preset(e.Provider.Preset); p != nil && p.Kind == provider.KindVendor {
				m.Logo = e.Provider.Icon
			}
		}
		out = append(out, m)
	}
	return out
}

// leftOutJSON is a provider none of whose models an agent's list has,
// as they serve only through routing groups: set "Only through routing
// groups" (Provider.Unlisted), or kept out by groups listing alone
// (Group.Unlists). The list names it rather than leave it out without a
// word (Sec_211 on X: a provider and its copy on the Providers page, with
// 16 models each, were nowhere in Codex's list).
type leftOutJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon,omitempty"`
	// Models are its models' names
	Models []string `json:"models"`
	// Unlisted: its own "Only through routing groups"; else By are the
	// groups listing alone that keep its models out
	Unlisted bool     `json:"unlisted,omitempty"`
	By       []string `json:"by,omitempty"`
	// Via are the routing groups agents are listed, by name, its models
	// are used through, the user's own first, then those magpie found (a
	// model the same on several providers, named as the model); none when
	// no such group has them
	Via []string `json:"via"`
}

// agentLeftOut is every provider with models served only through routing
// groups, none of them in agent's list (models), in the providers' order.
func agentLeftOut(models []agentModelJSON) []leftOutJSON {
	es := provider.Unlisted()
	if len(es) == 0 {
		return []leftOutJSON{}
	}
	// the providers some model of which the list has: a provider's id
	// has no slash, so a model's "provider/model" starts with it
	shown := map[string]bool{}
	for _, m := range models {
		if pid, _, ok := strings.Cut(m.ID, "/"); ok && m.Group != agent.RoutingGroups {
			shown[pid] = true
		}
	}
	// the groups agents are listed, by the "group/<id>" MemberGroups names
	// them as: a group magpie found is listed as auto/<model> (Ref), so
	// by its entry's Group; a hidden or turned off one isn't here
	groups, _ := provider.CatalogGroups()
	names := make(map[string]provider.Entry, len(groups))
	for _, g := range groups {
		names[provider.GroupPrefix+g.Group] = g
	}
	in, by := provider.MemberGroups(), provider.GroupKept()
	named := map[string]bool{}
	out := []leftOutJSON{}
	at := map[string]int{}
	for _, e := range es {
		pid := e.Provider.ID
		if shown[pid] {
			continue
		}
		i, ok := at[pid]
		if !ok {
			i, at[pid] = len(out), len(out)
			out = append(out, leftOutJSON{ID: pid, Name: e.Provider.Name, Icon: e.Provider.Icon, Models: []string{}, Unlisted: e.Provider.Unlisted, Via: []string{}})
		}
		l := &out[i]
		l.Models = append(l.Models, cmp.Or(e.Name, e.Model))
		for _, g := range in[e.ID] {
			if ge, ok := names[g]; ok {
				if n := cmp.Or(ge.Name, ge.Group); !slices.Contains(l.Via, n) {
					l.Via = append(l.Via, n)
					named[n] = ge.Named
				}
			}
		}
		if !l.Unlisted {
			for _, n := range by[e.ID] {
				if !slices.Contains(l.By, n) {
					l.By = append(l.By, n)
				}
			}
		}
	}
	// the user's own groups before those magpie found (one a model the
	// same on several providers), which the list may name only in part
	for i := range out {
		slices.SortStableFunc(out[i].Via, func(a, b string) int {
			switch {
			case named[a] == named[b]:
				return 0
			case named[a]:
				return -1
			}
			return 1
		})
	}
	return out
}

