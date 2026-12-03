package provider

import "net/url"

// The wire profiles Provider.AsSent chooses between.
//
// A named profile is a route's wire: it decides the API a model's requests go
// out on, and the head, the body's identity fields and the TLS hello every one
// of them carries, whoever sent it. A request in another API is translated
// into it. It is not a merge with the client's own — a relay that serves one
// agent reads any second identity in the same request as another client's and
// refuses it.
//
// The empty value is the client's own wire: every request goes out as the
// client that sent it wrote it — the head's lines in their order and case, the
// body's identity fields and the TLS hello — on the API that client spoke,
// where the provider can carry it (TakesAsSent). A client whose wire magpie
// doesn't hold, and a provider that can't speak it, go as magpie's build.
const (
	// AsSentMagpie is magpie's own head, built by magpie in the API the
	// client spoke, whatever that client sent.
	AsSentMagpie = "magpie"
	// AsSentClaude is Claude Code's head and hello, on Anthropic's
	// Messages API, whoever sent the request.
	AsSentClaude = "claude"
	// AsSentCodex is Codex's head and hello, on OpenAI's Responses API,
	// whoever sent the request.
	AsSentCodex = "codex"
	// AsSentClient was the client's own bytes, exactly as it wrote them.
	// It is retired and reads as the default: the client's own wire, which
	// the gateway rebuilds line for line and speaks with the client's own
	// hello, rather than its bytes, which a handler never holds.
	AsSentClient = "client"
)

// AsSentProfiles are the values a picker offers, in its order. The empty
// value (the client's own wire) is offered ahead of them; the two older values
// (AsSentOn and AsSentOff) are not offered at all, and stay readable for a row
// that already holds one.
var AsSentProfiles = []string{AsSentMagpie, AsSentClaude, AsSentCodex}

// AsSentFor is the wire profile a model goes out as: its own, when
// AsSentModels names one, and the provider's otherwise. A provider whose
// models live on different APIs (Claude on its Messages endpoint, GPT on a
// Responses one) sets each model's profile; the rest follow the provider's.
//
// The retired values read as the default: the wire of the client that sends
// the request, whichever one that is.
func (p Provider) AsSentFor(model string) string {
	profile := p.AsSent
	if own, ok := p.AsSentModels[model]; ok && own != "" {
		profile = own
	}
	switch profile {
	case AsSentClient, AsSentOn:
		return ""
	}
	return profile
}

// AsSentProtocol is the API the named profile speaks, "" for magpie's own.
// A profile and its API are one thing: Claude Code's head on a Responses
// request, or Codex's on a Messages one, is a request that contradicts
// itself, and a relay reads it as another client's.
func AsSentProtocol(profile string) Protocol {
	switch profile {
	case AsSentClaude:
		return Anthropic
	case AsSentCodex:
		return Responses
	}
	return ""
}

// HasAsSentProfile is whether any route of this provider goes out as a
// profile: its own, or a model's own.
func (p Provider) HasAsSentProfile() bool {
	if AsSentProtocol(p.AsSent) != "" {
		return true
	}
	for _, profile := range p.AsSentModels {
		if AsSentProtocol(profile) != "" {
			return true
		}
	}
	return false
}

// TakesAsSent is whether a request to the provider may go as its client
// wrote it on the wire: the provider must speak one of the two APIs magpie
// holds the client's own hello for (gateway's as_sent_tls.go) over TLS —
// Anthropic's, which Claude Code speaks, or Responses, which Codex does. A
// provider on another API, a Vertex AI provider (Claude models on Google's
// API, which signs with an account of its own) and another magpie (a
// listener, not a vendor) never do, and a plain-http endpoint has no hello to
// speak. The default route wears its client's wire only here.
func (p Provider) TakesAsSent() bool {
	if p.IsVertex() || p.IsRemoteMagpie() {
		return false
	}
	return asSentReach(p.Base(Anthropic)) || asSentReach(p.Base(Responses))
}

// SendsAsItsClient is whether a request to the provider may go as the client
// that sent it wrote it: the default profile, on a provider that can carry a
// client's wire. A provider whose own profile is named sends every request as
// that one instead, a model's own profile over it.
func (p Provider) SendsAsItsClient() bool {
	return p.AsSentFor("") == "" && p.TakesAsSent()
}

// TakesAsSentProfile is whether this provider can carry the named profile.
// A profile names its API, so carrying it means having an endpoint there: a
// profile with no endpoint is a configuration problem the gateway refuses a
// request for, never a reason to go as magpie's head instead (AsSentProblem).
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
	}
	return false
}

// AsSentProblem is why the provider's profile can't be carried, or "".
func (p Provider) AsSentProblem() string {
	switch {
	case p.AsSent == "" || p.AsSent == AsSentClient || p.AsSent == AsSentOn:
		// the default, and the values that read as it: the client's own
		// wire, where this provider can carry it, magpie's build elsewhere
		return ""
	case p.TakesAsSentProfile(p.AsSent):
		return ""
	case p.Account != nil:
		return "a signed-in account signs with its own login, which a profile's head would replace"
	case p.AsSent == AsSentClaude:
		return "Claude Code's profile needs an https Anthropic endpoint"
	case p.AsSent == AsSentCodex:
		return "Codex's profile needs an https Responses endpoint"
	}
	return "unknown wire profile " + p.AsSent
}

// asSentReach is whether a base is a vendor magpie can speak a client's own
// hello to: TLS, and a host to speak it to.
func asSentReach(base string) bool {
	u, err := url.Parse(base)
	return err == nil && u.Scheme == "https" && u.Host != ""
}
