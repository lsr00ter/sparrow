package provider

import (
	"slices"
	"strings"
	"testing"
)

// A request as its client wrote it is Anthropic's own API over TLS alone:
// another API's client hello is one magpie does not hold, and a listener
// is not a vendor.
func TestTakesAsSent(t *testing.T) {
	for _, c := range []struct {
		name string
		p    Provider
		want bool
	}{
		{"anthropic over tls", Provider{ID: "claude", Anthropic: "https://api.anthropic.com"}, true},
		{"a relay over tls", Provider{ID: "relay", Anthropic: "https://relay.example.com"}, true},
		{"a relay's messages path", Provider{ID: "relay", Anthropic: "https://relay.example.com/v1/messages"}, true},
		{"plain http", Provider{ID: "relay", Anthropic: "http://relay.example.com"}, false},
		{"no address", Provider{ID: "relay"}, false},
		{"vertex", Provider{ID: "claude", Preset: VertexPreset}, false},
		{"another magpie", Provider{ID: "there", Preset: RemoteMagpiePreset, Anthropic: "https://there.example.com"}, false},
	} {
		if got := c.p.TakesAsSent(); got != c.want {
			t.Errorf("%s: TakesAsSent=%v, want %v", c.name, got, c.want)
		}
	}
}

// A kept provider's AsSent is kept as written: a profile it has no endpoint
// for is a configuration problem the gateway refuses a request for, and
// clearing it here would send as magpie's head behind a row saying "claude",
// the one thing a profile exists to prevent (AsSentProblem). AsSentOff, the
// value that meant "never as the client", is the one that reads as unset.
func TestNormalizeKeepsAsSentAsWritten(t *testing.T) {
	for _, c := range []struct {
		name string
		p    Provider
		want string
	}{
		{"on", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentOn}, AsSentOn},
		{"off", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentOff}, ""},
		{"default", Provider{ID: "claude", Anthropic: "https://api.anthropic.com"}, ""},
		{"magpie", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentMagpie}, AsSentMagpie},
		{"magpie on plain http", Provider{ID: "relay", Anthropic: "http://relay.example.com", AsSent: AsSentMagpie}, AsSentMagpie},
		{"claude", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentClaude}, AsSentClaude},
		{"claude with no anthropic api", Provider{ID: "codex", Responses: "https://chatgpt.example.com", AsSent: AsSentClaude}, AsSentClaude},
		{"codex", Provider{ID: "codex", Responses: "https://chatgpt.example.com", AsSent: AsSentCodex}, AsSentCodex},
		{"codex with no responses api", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentCodex}, AsSentCodex},
		{"client", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentClient}, AsSentClient},
		{"a word of its own", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: "yes"}, "yes"},
		{"vertex magpie", Provider{ID: "claude", Preset: VertexPreset, AsSent: AsSentMagpie}, AsSentMagpie},
	} {
		if got := normalize(c.p).AsSent; got != c.want {
			t.Errorf("%s: AsSent=%q, want %q", c.name, got, c.want)
		}
	}
}

// A model's own profile is kept where the provider can carry it, and a
// model set to magpie's own head, or to nothing, has no entry at all.
func TestNormalizeAsSentModels(t *testing.T) {
	p := normalize(Provider{
		ID:        "relay",
		Anthropic: "https://relay.example.com",
		Responses: "https://relay.example.com/v1",
		AsSent:    AsSentCodex,
		AsSentModels: map[string]string{
			"claude-opus-5-5": AsSentClaude,
			"gpt-6.2-sol":     AsSentCodex,
			"gpt-5-mini":      AsSentMagpie,
			"plain":           "",
			"off":             AsSentOff,
			"unknown":         "yes",
		},
	})
	want := map[string]string{
		"claude-opus-5-5": AsSentClaude,
		"gpt-6.2-sol":     AsSentCodex,
		"gpt-5-mini":      AsSentMagpie,
	}
	if len(p.AsSentModels) != len(want) {
		t.Fatalf("AsSentModels = %v, want %v", p.AsSentModels, want)
	}
	for model, profile := range want {
		if p.AsSentModels[model] != profile {
			t.Errorf("%s: AsSentModels = %q, want %q", model, p.AsSentModels[model], profile)
		}
	}

	// a provider with no endpoint for a model's profile keeps the provider's
	// own: that model is refused when it is asked (AsSentProblem), not sent
	// as magpie's head instead
	if got := len(normalize(Provider{ID: "claude", Anthropic: "https://api.anthropic.com",
		AsSentModels: map[string]string{"gpt-6.2-sol": AsSentCodex}}).AsSentModels); got != 0 {
		t.Errorf("%d model profiles kept on a provider with no Responses endpoint, want 0", got)
	}
}

// A picker is offered the profiles a provider can carry, and magpie's own
// always: it is the one head every provider can wear. The client's own bytes
// are retired and offered to nobody.
func TestAsSentOffers(t *testing.T) {
	for _, c := range []struct {
		name string
		p    Provider
		want []string
	}{
		{"anthropic over tls", Provider{ID: "claude", Anthropic: "https://api.anthropic.com"}, []string{AsSentMagpie, AsSentClaude}},
		{"responses over tls", Provider{ID: "codex", Responses: "https://chatgpt.example.com"}, []string{AsSentMagpie, AsSentCodex}},
		{"both", Provider{ID: "relay", Anthropic: "https://relay.example.com", Responses: "https://relay.example.com"}, []string{AsSentMagpie, AsSentClaude, AsSentCodex}},
		{"plain http", Provider{ID: "relay", Anthropic: "http://relay.example.com"}, []string{AsSentMagpie}},
		{"no address", Provider{ID: "relay"}, []string{AsSentMagpie}},
		{"vertex", Provider{ID: "claude", Preset: VertexPreset}, []string{AsSentMagpie}},
		{"an account", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", Account: &Account{}}, []string{AsSentMagpie}},
		{"another magpie", Provider{ID: "there", Preset: RemoteMagpiePreset, Anthropic: "https://there.example.com"}, []string{AsSentMagpie}},
	} {
		if got := strings.Join(c.p.AsSentOffers(), ","); got != strings.Join(c.want, ",") {
			t.Errorf("%s: AsSentOffers=%q, want %q", c.name, got, strings.Join(c.want, ","))
		}
	}
}

// A profile names the API it goes out on, and a model's own profile is read
// over the provider's.
func TestAsSentForAndProtocol(t *testing.T) {
	relay := Provider{ID: "relay", Anthropic: "https://relay.example.com", Responses: "https://relay.example.com/v1",
		AsSent: AsSentClaude, AsSentModels: map[string]string{
			"gpt-6.2-sol": AsSentCodex,
			"magpie-1":    AsSentMagpie,
		}}
	for _, c := range []struct {
		model   string
		profile string
		proto   Protocol
	}{
		{"claude-opus-5-5", AsSentClaude, Anthropic},
		{"gpt-6.2-sol", AsSentCodex, Responses},
		{"magpie-1", AsSentMagpie, ""},
		{"unlisted", AsSentClaude, Anthropic},
	} {
		if got := relay.AsSentFor(c.model); got != c.profile {
			t.Errorf("%s: AsSentFor = %q, want %q", c.model, got, c.profile)
		}
		if got := AsSentProtocol(relay.AsSentFor(c.model)); got != c.proto {
			t.Errorf("%s: protocol = %q, want %q", c.model, got, c.proto)
		}
	}

	// the retired values read as magpie's own head, since a request's wire is
	// its route's now, not its client's
	for _, old := range []string{AsSentClient, AsSentOn} {
		if got := (Provider{AsSent: old}).AsSentFor("m"); got != "" {
			t.Errorf("AsSentFor(%q) = %q, want magpie's own", old, got)
		}
	}
}

// AsSentProblem names why a held profile can't be carried, and says nothing
// for one that can.
func TestAsSentProblem(t *testing.T) {
	for _, c := range []struct {
		name string
		p    Provider
		want string
	}{
		{"none", Provider{ID: "relay", Anthropic: "https://relay.example.com"}, ""},
		{"magpie", Provider{ID: "relay", Anthropic: "https://relay.example.com", AsSent: AsSentMagpie}, ""},
		{"claude", Provider{ID: "relay", Anthropic: "https://relay.example.com", AsSent: AsSentClaude}, ""},
		{"codex", Provider{ID: "relay", Responses: "https://relay.example.com", AsSent: AsSentCodex}, ""},
		{"claude with no endpoint", Provider{ID: "relay", Responses: "https://relay.example.com", AsSent: AsSentClaude}, "Claude Code's profile needs an https Anthropic endpoint"},
		{"codex with no endpoint", Provider{ID: "relay", Anthropic: "https://relay.example.com", AsSent: AsSentCodex}, "Codex's profile needs an https Responses endpoint"},
		{"an account", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentClaude, Account: &Account{}}, "a signed-in account signs with its own login, which a profile's head would replace"},
		{"retired client", Provider{ID: "relay", Anthropic: "https://relay.example.com", AsSent: AsSentClient}, "the client's own bytes are retired: a request goes as its route's wire"},
		{"retired on", Provider{ID: "relay", Anthropic: "https://relay.example.com", AsSent: AsSentOn}, "the client's own bytes are retired: a request goes as its route's wire"},
		{"a word of its own", Provider{ID: "relay", Anthropic: "https://relay.example.com", AsSent: "yes"}, "unknown wire profile yes"},
	} {
		if got := c.p.AsSentProblem(); got != c.want {
			t.Errorf("%s: AsSentProblem = %q, want %q", c.name, got, c.want)
		}
	}
}

// HasAsSentProfile is whether any route of the provider goes out as a named
// profile, its own or a model's: the transport is worth installing for those
// alone.
func TestHasAsSentProfile(t *testing.T) {
	for _, c := range []struct {
		name string
		p    Provider
		want bool
	}{
		{"none", Provider{}, false},
		{"magpie", Provider{AsSent: AsSentMagpie}, false},
		{"retired", Provider{AsSent: AsSentClient}, false},
		{"claude", Provider{AsSent: AsSentClaude}, true},
		{"codex", Provider{AsSent: AsSentCodex}, true},
		{"a model's", Provider{AsSentModels: map[string]string{"m": AsSentCodex}}, true},
		{"a model's magpie", Provider{AsSentModels: map[string]string{"m": AsSentMagpie}}, false},
	} {
		if got := c.p.HasAsSentProfile(); got != c.want {
			t.Errorf("%s: HasAsSentProfile = %v, want %v", c.name, got, c.want)
		}
	}
	if !slices.Equal(AsSentProfiles, []string{AsSentMagpie, AsSentClaude, AsSentCodex}) {
		t.Errorf("AsSentProfiles = %v", AsSentProfiles)
	}
}
