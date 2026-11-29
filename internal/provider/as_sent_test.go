package provider

import (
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

// A kept provider carries AsSent only where it can go, and only as one of
// its words: a hand-edited providers.json, a profile the provider's API
// cannot wear, or one whose address moved to plain http sends as magpie
// builds it rather than failing to send.
func TestNormalizeDropsAsSentItCannotSend(t *testing.T) {
	for _, c := range []struct {
		name string
		p    Provider
		want string
	}{
		{"on", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentOn}, AsSentOn},
		{"off", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentOff}, AsSentOff},
		{"default", Provider{ID: "claude", Anthropic: "https://api.anthropic.com"}, ""},
		{"magpie", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentMagpie}, AsSentMagpie},
		{"magpie on plain http", Provider{ID: "relay", Anthropic: "http://relay.example.com", AsSent: AsSentMagpie}, AsSentMagpie},
		{"claude", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentClaude}, AsSentClaude},
		{"claude with no anthropic api", Provider{ID: "codex", Responses: "https://chatgpt.example.com", AsSent: AsSentClaude}, ""},
		{"codex", Provider{ID: "codex", Responses: "https://chatgpt.example.com", AsSent: AsSentCodex}, AsSentCodex},
		{"codex with no responses api", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentCodex}, ""},
		{"client", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: AsSentClient}, AsSentClient},
		{"a word of its own", Provider{ID: "claude", Anthropic: "https://api.anthropic.com", AsSent: "yes"}, ""},
		{"plain http", Provider{ID: "relay", Anthropic: "http://relay.example.com", AsSent: AsSentOn}, ""},
		{"client on plain http", Provider{ID: "relay", Anthropic: "http://relay.example.com", AsSent: AsSentClient}, ""},
		{"vertex", Provider{ID: "claude", Preset: VertexPreset, AsSent: AsSentOn}, ""},
		{"vertex magpie", Provider{ID: "claude", Preset: VertexPreset, AsSent: AsSentMagpie}, AsSentMagpie},
		{"another magpie", Provider{ID: "there", Preset: RemoteMagpiePreset, AsSent: AsSentOn}, ""},
	} {
		if got := normalize(c.p).AsSent; got != c.want {
			t.Errorf("%s: AsSent=%q, want %q", c.name, got, c.want)
		}
	}
}

// A picker is offered the profiles a provider can carry, and magpie's own
// always: it is the one head every provider can wear.
func TestAsSentOffers(t *testing.T) {
	for _, c := range []struct {
		name string
		p    Provider
		want []string
	}{
		{"anthropic over tls", Provider{ID: "claude", Anthropic: "https://api.anthropic.com"}, []string{AsSentMagpie, AsSentClaude, AsSentClient}},
		{"responses over tls", Provider{ID: "codex", Responses: "https://chatgpt.example.com"}, []string{AsSentMagpie, AsSentCodex, AsSentClient}},
		{"both", Provider{ID: "relay", Anthropic: "https://relay.example.com", Responses: "https://relay.example.com"}, []string{AsSentMagpie, AsSentClaude, AsSentCodex, AsSentClient}},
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
