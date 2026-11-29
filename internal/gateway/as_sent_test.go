package gateway

import (
	"net/http"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// as-sent gate: which profile a request goes as, and whether that is the
// client's own bytes.

// relay is a provider that speaks both of the APIs the two named profiles are
// about, over TLS, with no account.
func relay(asSent string) provider.Provider {
	return provider.Provider{
		ID:        "p1",
		Key:       "provider-key",
		AsSent:    asSent,
		Anthropic: "https://relay.example",
		Responses: "https://relay.example/v1",
	}
}

func TestAsSentProfile(t *testing.T) {
	head := &asSentHead{method: "POST", target: "/v1/messages", version: "HTTP/1.1"}
	for _, c := range []struct {
		name    string
		p       provider.Provider
		to      provider.Protocol
		h       *asSentHead
		want    string
		comment string
	}{
		{name: "auto is magpie", p: relay(""), to: provider.Anthropic, h: head, want: ""},
		{name: "magpie", p: relay(provider.AsSentMagpie), to: provider.Anthropic, h: head, want: ""},
		{name: "the older off", p: relay(provider.AsSentOff), to: provider.Anthropic, h: head, want: ""},
		{name: "client", p: relay(provider.AsSentClient), to: provider.Anthropic, h: head, want: provider.AsSentClient},
		{name: "the older on is client", p: relay(provider.AsSentOn), to: provider.Anthropic, h: head, want: provider.AsSentClient},
		{name: "claude on anthropic", p: relay(provider.AsSentClaude), to: provider.Anthropic, h: head, want: provider.AsSentClaude},
		{name: "codex on responses", p: relay(provider.AsSentCodex), to: provider.Responses, h: head, want: provider.AsSentCodex},

		// a profile the protocol is not about falls back to magpie's own,
		// never to the client's
		{name: "claude on responses", p: relay(provider.AsSentClaude), to: provider.Responses, h: head, want: ""},
		{name: "codex on anthropic", p: relay(provider.AsSentCodex), to: provider.Anthropic, h: head, want: ""},
		{name: "claude on chat", p: relay(provider.AsSentClaude), to: provider.Chat, h: head, want: ""},

		// no head to replay is not a reason to claim the client's bytes
		{name: "client without a head", p: relay(provider.AsSentClient), to: provider.Anthropic, h: nil, want: ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := asSentProfile(c.p, c.to, nil, c.h); got != c.want {
				t.Fatalf("asSentProfile = %q, want %q", got, c.want)
			}
		})
	}
}

// TestAsSentProfileNeedsAReach pins the fallback for a base no profile can
// speak: a plain-http relay has no hello to open with.
func TestAsSentProfileNeedsAReach(t *testing.T) {
	head := &asSentHead{method: "POST", target: "/v1/messages", version: "HTTP/1.1"}
	for _, c := range []struct {
		name string
		p    provider.Provider
		to   provider.Protocol
	}{
		{
			name: "client over plain http",
			p:    provider.Provider{ID: "p", Key: "k", AsSent: provider.AsSentClient, Anthropic: "http://relay.example"},
			to:   provider.Anthropic,
		},
		{
			name: "claude over plain http",
			p:    provider.Provider{ID: "p", Key: "k", AsSent: provider.AsSentClaude, Anthropic: "http://relay.example"},
			to:   provider.Anthropic,
		},
		{
			name: "codex without a responses base",
			p:    provider.Provider{ID: "p", Key: "k", AsSent: provider.AsSentCodex, Anthropic: "https://relay.example"},
			to:   provider.Responses,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := asSentProfile(c.p, c.to, nil, head); got != "" {
				t.Fatalf("asSentProfile = %q, want magpie's own", got)
			}
		})
	}
}

// TestAsSentProfileNeverTakesAnAccount: an account's provider signs with a
// login the profile would discard, so it never takes one.
func TestAsSentProfileNeverTakesAnAccount(t *testing.T) {
	head := &asSentHead{method: "POST", target: "/v1/messages", version: "HTTP/1.1"}
	for _, asSent := range []string{provider.AsSentClient, provider.AsSentOn, provider.AsSentClaude, provider.AsSentCodex} {
		p := relay(asSent)
		p.Account = &provider.Account{}
		if got := asSentProfile(p, provider.Anthropic, nil, head); got != "" {
			t.Errorf("%s on an account provider = %q, want magpie's own", asSent, got)
		}
	}
}

// TestAsSentWantedIsOnlyTheClient pins that the byte pipe is the client's own
// profile alone: the named ones run inside net/http.
func TestAsSentWantedIsOnlyTheClient(t *testing.T) {
	head := &asSentHead{method: "POST", target: "/v1/messages", version: "HTTP/1.1"}
	for _, c := range []struct {
		asSent string
		to     provider.Protocol
		want   bool
	}{
		{provider.AsSentClient, provider.Anthropic, true},
		{provider.AsSentOn, provider.Anthropic, true},
		{provider.AsSentClaude, provider.Anthropic, false},
		{provider.AsSentCodex, provider.Responses, false},
		{provider.AsSentMagpie, provider.Anthropic, false},
		{"", provider.Anthropic, false},
	} {
		if got := asSentWanted(relay(c.asSent), c.to, nil, head); got != c.want {
			t.Errorf("%q to %s: asSentWanted = %v, want %v", c.asSent, c.to, got, c.want)
		}
	}
}

// TestAsSentHeadBytesIsTheClientsOwn: the head written to the wire is the
// client's, line for line and in its order.
func TestAsSentHeadBytesIsTheClientsOwn(t *testing.T) {
	h := &asSentHead{
		method:  "POST",
		target:  "/v1/messages",
		version: "HTTP/1.1",
		lines: [][2]string{
			{"host", "relay.example"},
			{"user-agent", "claude-cli/2.1.332 (external, sdk-cli)"},
			{"content-type", "application/json"},
			{"anthropic-version", "2023-06-01"},
			{"x-api-key", "sk-live"},
			{"content-length", "17"},
		},
		body: []byte(`{"model":"m1"}` + "\n"),
	}
	want := "POST /v1/messages HTTP/1.1\r\n" +
		"host: relay.example\r\n" +
		"user-agent: claude-cli/2.1.332 (external, sdk-cli)\r\n" +
		"content-type: application/json\r\n" +
		"anthropic-version: 2023-06-01\r\n" +
		"x-api-key: sk-live\r\n" +
		"content-length: 17\r\n" +
		"\r\n"
	if got := string(asSentHeadBytes(h)); got != want {
		t.Fatalf("head = %q, want %q", got, want)
	}
}

var _ = http.Header{}
