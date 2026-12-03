package gateway

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/yetone/magpie/internal/provider"
)

// The wire a route sends on.
//
// A route is a provider and a model. A named profile (provider.AsSent, or a
// model's own in Provider.AsSentModels) is the route's wire: it names the API
// the model goes out on, and the head, body identity and TLS hello every
// request on it carries. The API the client spoke decides only how the
// request is read and how the reply is written back; it never decides what
// leaves. That is what lets a Codex, a Claude Code and an OpenAI-compatible
// client all use one model on a relay that serves one agent's wire.
//
// The default profile is the client's own wire: a route with no profile of
// its own sends each request out as the client that sent it wrote it — its
// head, its body and its hello — when the request goes out on the API that
// client spoke (asSentClientWire). On another API it goes as magpie's build,
// since a client's head there is a request that contradicts itself: the wire
// is worn where the provider serves the client's own API, never by
// translating a request onto it (as_sent_wire.go).

// asSentRouteKey is the profile the gateway put on a request it read, so a
// transport the provider asks for sends it on that route's wire.
type asSentRouteKey struct{}

// asSentRouteOf is the wire a model goes out as: the API its profile speaks,
// and the profile. Both empty for a route with no profile — one that goes as
// the client that called (asSentClientWire) or as magpie's own build.
func asSentRouteOf(p provider.Provider, model string) (provider.Protocol, string) {
	profile := p.AsSentFor(model)
	if proto := provider.AsSentProtocol(profile); proto != "" {
		return proto, profile
	}
	return "", ""
}

// asSentRouteProblem is why p can't send model on the route's wire, or "".
//
// A profile and its API are one thing, so a route that names one must have
// an endpoint there and the model must be served on it. Neither failing is
// a reason to go as magpie's head instead: the provider's row says it goes
// as Claude Code, and sending it as anything else is the one thing that row
// exists to prevent.
func asSentRouteProblem(p provider.Provider, model string, to provider.Protocol, profile string) string {
	switch {
	case to == "":
		return ""
	case p.Account != nil:
		return fmt.Sprintf("%s signs in with an account of its own, whose login a wire profile can't replace", p.Name)
	case p.Base(to) == "":
		return fmt.Sprintf("%s sends %s as %s but has no %s endpoint", p.Name, model, asSentAgentName(profile), asSentAPIName(to))
	case len(p.APIs(model)) > 0 && !slices.Contains(p.APIs(model), to):
		return fmt.Sprintf("%s doesn't serve %s on the %s API, which %s's wire is", p.Name, model, asSentAPIName(to), asSentAgentName(profile))
	}
	return ""
}

// withAsSentRoute names the wire a request goes out as.
func withAsSentRoute(ctx context.Context, profile string) context.Context {
	return context.WithValue(ctx, asSentRouteKey{}, profile)
}

// asSentWireKey is the wire a request wears when its route names none: the
// one of the client that sent it, and the provider it was chosen for. It is
// kept apart from asSentRouteKey so the paths that ask a route's profile for
// what it may carry — relay, sealing, a compaction, the search hop — still
// read the default as no profile: the client's wire is its own API's, which
// is the API it spoke.
type asSentWireKey struct{}

// asSentWire is the client's wire a default route chose, and whose it is: an
// ask magpie makes while serving the request (a search, a classifier) carries
// the request's context, and must not wear the agent's head on another
// provider's wire.
type asSentWire struct {
	provider string
	profile  string
}

// withAsSentWire names the client's wire on a request whose route has none.
func withAsSentWire(ctx context.Context, p provider.Provider, profile string) context.Context {
	return context.WithValue(ctx, asSentWireKey{}, asSentWire{provider: p.ID, profile: profile})
}

// asSentClientWireOf is the client's wire the gateway put on a default route
// for p, or "" when the route names one of its own or the wire was chosen
// for another provider.
func asSentClientWireOf(ctx context.Context, p provider.Provider) string {
	w, _ := ctx.Value(asSentWireKey{}).(asSentWire)
	if w.provider != p.ID || provider.AsSentProtocol(w.profile) == "" {
		return ""
	}
	return w.profile
}

// asSentClientOf is whose wire a request asks for by being itself: Claude
// Code's or Codex's, and "" for every other client, which wears magpie's
// build. A request another magpie passed on names its agent too
// (claudeCodeAsks reads the agent's User-Agent from the caller), but its
// head is that magpie's, so it wears no client's wire (asSentClientWire).
func asSentClientOf(r *http.Request) string {
	switch {
	case claudeCodeAsks(r):
		return provider.AsSentClaude
	case fromCodex(r.Header):
		return provider.AsSentCodex
	}
	return ""
}

// asSentClientWire is the wire the default profile puts on this request: the
// client's own, when the route names no profile of its own, the client is one
// magpie holds the wire of, the request is in that client's API, and the
// provider can carry it (provider.TakesAsSentProfile). "" leaves the request
// as magpie's build.
func asSentClientWire(p provider.Provider, model string, from provider.Protocol, r *http.Request) string {
	if p.AsSentFor(model) != "" || p.Account != nil {
		// a route that names its wire, and an account whose login would be
		// replaced by a client's head
		return ""
	}
	if callerOf(r).relayed {
		// another magpie passed the request on, so the head that reached
		// this one is that magpie's, not the client's (withCaller took the
		// client's own off): it names the agent, and has none of the
		// client's lines to send, so the request goes as magpie's build
		return ""
	}
	profile := asSentClientOf(r)
	if profile == "" || provider.AsSentProtocol(profile) != from {
		// a client's head on another API is a request that contradicts
		// itself (provider.AsSentProtocol), so a client that speaks Chat
		// goes as magpie's build whatever it is
		return ""
	}
	if !p.TakesAsSentProfile(profile) {
		return ""
	}
	return profile
}

// asSentRouteProfile is the profile a request from p goes out as: the one the
// gateway put on it, or the provider's own for a request that names no route
// — a model list, a balance, a test. A signed-in account has none: its login
// signs the request itself.
func asSentRouteProfile(ctx context.Context, p provider.Provider) string {
	profile, ok := ctx.Value(asSentRouteKey{}).(string)
	if !ok || provider.AsSentProtocol(profile) == "" {
		if p.Account != nil {
			return ""
		}
		profile = p.AsSentFor("")
	}
	if provider.AsSentProtocol(profile) == "" {
		return ""
	}
	return profile
}

// asSentWireOf is the profile every outgoing request is written in: the
// route's own profile, else the client's wire the gateway put on a default
// route, else the provider's own for a request that names no route at all. A
// route that names a profile never reads the client's wire: its own stands
// over it. An account's provider never wears one: its login signs the request
// itself.
func asSentWireOf(ctx context.Context, p provider.Provider) string {
	if p.Account != nil {
		return ""
	}
	if profile, ok := ctx.Value(asSentRouteKey{}).(string); ok && provider.AsSentProtocol(profile) != "" {
		return profile
	}
	if profile := asSentClientWireOf(ctx, p); profile != "" {
		return profile
	}
	return asSentRouteProfile(ctx, p)
}

// asSentAgentName is who a profile says the request is, in words a person
// reading an error understands.
func asSentAgentName(profile string) string {
	switch profile {
	case provider.AsSentClaude:
		return "Claude Code"
	case provider.AsSentCodex:
		return "Codex"
	}
	return "magpie"
}

// asSentAPIName is an API as the error above names it.
func asSentAPIName(proto provider.Protocol) string {
	switch proto {
	case provider.Anthropic:
		return "Messages"
	case provider.Responses:
		return "Responses"
	case provider.Chat:
		return "Chat"
	case provider.Gemini:
		return "Gemini"
	}
	return string(proto)
}
