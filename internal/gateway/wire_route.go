package gateway

import (
	"context"
	"fmt"
	"slices"

	"github.com/yetone/magpie/internal/provider"
)

// The wire a route sends on.
//
// A route is a provider and a model, and its wire is decided there: a
// profile (provider.AsSent, or a model's own in Provider.AsSentModels) names
// the API the model goes out on, and the head, body identity and TLS hello
// every request on it carries. The API the client spoke decides only how the
// request is read and how the reply is written back; it never decides what
// leaves. That is what lets a Codex, a Claude Code and an OpenAI-compatible
// client all use one model on a relay that serves one agent's wire.

// asSentRouteKey is the profile the gateway put on a request it read, so a
// transport the provider asks for sends it on that route's wire.
type asSentRouteKey struct{}

// asSentRouteOf is the wire a model goes out as: the API its profile speaks,
// and the profile. Both empty for a route that goes as magpie's own head.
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
