package provider

import (
	"strings"
)

// An agent's own subscription first (freefcw on X): Codex, signed in to
// ChatGPT and started by another app (Mirasim), asked for gpt-6-astra by
// its bare name. Devin and Cursor served it too, so the name was the group
// magpie found of it (auto-gpt-6-astra), which put the subscription that
// renews soonest first: Devin. With found groups off the name went to the
// first provider in the Providers order that served it, Devin again when
// it was added first.
//
// A bare model's id an agent asks for, which that agent's own subscription
// in magpie serves (a provider whose Account.Agent is the agent: Codex's
// ChatGPT accounts for Codex, Claude's for Claude Code), now goes to that
// subscription, found groups on or off. What stays as it was:
//   - a group the user made, or a found one they changed (no longer Auto),
//     named by the bare id: theirs, routed as they set it;
//   - a found group magpie set one of the agent's fields to (the gateway's
//     SetToGroup asks the agent's record): the user picked it for the agent;
//   - an id with a provider in it, or a group's ref (auto/<model>,
//     group/<id>): already where the user said;
//   - an agent with no subscription of its own in magpie, or one that
//     doesn't serve the model.
//
// A bare id several providers serve is refused by the gateway, found
// groups on or off, unless one of them is the asking agent's own
// subscription (ExactServers, FoundServers): magpie picks no vendor for a
// name that fits more than one.

// ownAgent is whether a provider is agent's own subscription: one of
// the agent's sign-ins that magpie serves. Plugins sign in as "plugin",
// never an agent's id.
func ownAgent(p Provider, agent string) bool {
	return agent != "" && agent != "plugin" && p.Account != nil && p.Account.Agent == agent
}

// IsOwn reports whether the provider pid is agent's own subscription.
func IsOwn(pid, agent string) bool {
	if agent == "" || agent == "plugin" {
		return false
	}
	p, err := findIn(sharedAll(), pid)
	return err == nil && ownAgent(*p, agent)
}

// bareModelID is id without Claude Code's [1m] mark, and whether it is a model's
// id with no provider in it and no group's ref.
func bareModelID(id string) (string, bool) {
	id = strings.TrimSuffix(strings.TrimSpace(id), "[1m]")
	if id == "" || strings.Contains(id, "/") || IsGroupRef(id) {
		return id, false
	}
	return id, true
}

// OwnRoute is where a bare model's id agent asks for goes on the agent's
// own subscription: its "provider/model". group is the found group's ref
// ("group/auto-…") the id named, which the request now goes past, "" when
// it named none (found groups off, or the group removed). ok is false when
// the id isn't bare, the user has a group of their own by it, or no
// subscription of the agent's serves it.
func OwnRoute(agent, id string) (to, group string, ok bool) {
	if agent == "" || agent == "plugin" {
		return "", "", false
	}
	if _, bare := bareModelID(id); !bare {
		return "", "", false
	}
	entries := providerEntries()
	return ownRouteIn(entries, groupsIn(entries), agent, id)
}

func ownRouteIn(entries []Entry, all []Group, agent, id string) (to, group string, ok bool) {
	id, bare := bareModelID(id)
	if !bare {
		return "", "", false
	}
	if gid, found := groupForIn(all, id); found {
		g, _ := groupOf(all, strings.TrimPrefix(gid, GroupPrefix))
		if !g.Auto {
			return "", "", false // the user's own group: routed as they set it
		}
		group = gid
	}
	own := ownEntry(entries, agent, id)
	if own == nil {
		return "", "", false
	}
	return own.ID, group, true
}

// ownEntry is the agent's own subscription's entry for the model id: by
// that id, else by the name vendors agree on (sameModel), as a found group
// merges it. nil for none.
func ownEntry(entries []Entry, agent, id string) *Entry {
	var alike *Entry
	k := sameModel(id)
	for i := range entries {
		e := &entries[i]
		if e.Group != "" || !ownAgent(*e.Provider, agent) {
			continue
		}
		if e.Model == id {
			return e
		}
		if alike == nil && sameModel(e.Model) == k {
			alike = e
		}
	}
	return alike
}
