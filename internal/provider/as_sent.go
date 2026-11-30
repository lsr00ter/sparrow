package provider

import "net/url"

// The wire profiles Provider.AsSent chooses between, besides the two older
// values (AsSentOn and AsSentOff, provider.go:53) and the empty one.
//
// A profile is the only source of every byte a request carries: the head,
// the body's identity fields, and the TLS hello. It is not a merge with the
// client's own — a relay that serves one agent reads any second identity in
// the same request as another client's and refuses it. Only AsSentClient
// passes the client's own bytes through, and it is opt-in.
const (
	// AsSentMagpie is magpie's own head, today's behaviour, and the default
	// for a provider added now.
	AsSentMagpie = "magpie"
	// AsSentClaude is Claude Code's head and hello, whoever sent the request.
	AsSentClaude = "claude"
	// AsSentCodex is Codex's head and hello, whoever sent the request.
	AsSentCodex = "codex"
	// AsSentClient is the client's own bytes, exactly as it wrote them.
	AsSentClient = "client"
)

// AsSentProfiles are the values a picker offers, in its order. The empty
// value (auto) is offered ahead of them; the two older values are not
// offered at all, and stay readable for a row that already holds one.
var AsSentProfiles = []string{AsSentMagpie, AsSentClaude, AsSentCodex, AsSentClient}

// TakesAsSent is whether a request to the provider may go as its client
// wrote it on the wire (AsSentClient): the provider must speak one of the two
// APIs magpie holds the client's own hello for (gateway's as_sent_tls.go)
// over TLS — Anthropic's, which Claude Code speaks, or Responses, which Codex
// does. A provider on another API, a Vertex AI provider (Claude models on
// Google's API, which signs with an account of its own) and another magpie
// (a listener, not a vendor) never do, and a plain-http endpoint has no
// hello to speak.
func (p Provider) TakesAsSent() bool {
	if p.IsVertex() || p.IsRemoteMagpie() {
		return false
	}
	return asSentReach(p.Base(Anthropic)) || asSentReach(p.Base(Responses))
}

// TakesAsSentProfile is whether this provider can carry the named profile.
// A profile it cannot carry falls back to magpie's own head, never to the
// client's: the fallback must not be the one thing the profile exists to
// keep out.
func (p Provider) TakesAsSentProfile(profile string) bool {
	switch profile {
	case AsSentMagpie, AsSentOff, "":
		// the one head every provider can wear, this one included
		return true
	}
	// an account's provider signs with a login of its own, which a profile's
	// head would discard, and already speaks its vendor's wire
	if p.Account != nil {
		return false
	}
	switch profile {
	case AsSentClaude:
		// a client's hello is spoken to a vendor, not to another magpie,
		// and a Vertex provider answers on Google's API instead
		return p.TakesAsSent() && asSentReach(p.Base(Anthropic))
	case AsSentCodex:
		return p.TakesAsSent() && asSentReach(p.Base(Responses))
	case AsSentClient, AsSentOn:
		return p.TakesAsSent()
	}
	return false
}

// AsSentOffers are the profiles this provider can carry, in AsSentProfiles'
// order. The empty value (auto) is not among them: a picker offers it first
// for every provider.
func (p Provider) AsSentOffers() []string {
	out := make([]string, 0, len(AsSentProfiles))
	for _, profile := range AsSentProfiles {
		if p.TakesAsSentProfile(profile) {
			out = append(out, profile)
		}
	}
	return out
}

// asSentReach is whether a base is a vendor magpie can speak a client's own
// hello to: TLS, and a host to speak it to.
func asSentReach(base string) bool {
	u, err := url.Parse(base)
	return err == nil && u.Scheme == "https" && u.Host != ""
}
