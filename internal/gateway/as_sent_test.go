package gateway

import (
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// as-sent gate: which profile a request goes as, and whether that is the
// client's own bytes.

// relay is a provider that speaks both of the APIs the two named profiles are
// about, over TLS, with no account.
func asSentRelay(asSent string) provider.Provider {
	return provider.Provider{
		ID:        "p1",
		Key:       "provider-key",
		AsSent:    asSent,
		Chat:      "https://relay.example/v1",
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
		{name: "auto is magpie", p: asSentRelay(""), to: provider.Anthropic, h: head, want: ""},
		{name: "magpie", p: asSentRelay(provider.AsSentMagpie), to: provider.Anthropic, h: head, want: ""},
		{name: "the older off", p: asSentRelay(provider.AsSentOff), to: provider.Anthropic, h: head, want: ""},
		{name: "client", p: asSentRelay(provider.AsSentClient), to: provider.Anthropic, h: head, want: provider.AsSentClient},
		{name: "the older on is client", p: asSentRelay(provider.AsSentOn), to: provider.Anthropic, h: head, want: provider.AsSentClient},
		{name: "claude on anthropic", p: asSentRelay(provider.AsSentClaude), to: provider.Anthropic, h: head, want: provider.AsSentClaude},
		{name: "codex on responses", p: asSentRelay(provider.AsSentCodex), to: provider.Responses, h: head, want: provider.AsSentCodex},

		// a profile the protocol is not about falls back to magpie's own,
		// never to the client's
		{name: "claude on responses", p: asSentRelay(provider.AsSentClaude), to: provider.Responses, h: head, want: ""},
		{name: "codex on anthropic", p: asSentRelay(provider.AsSentCodex), to: provider.Anthropic, h: head, want: ""},
		{name: "claude on chat", p: asSentRelay(provider.AsSentClaude), to: provider.Chat, h: head, want: ""},

		// no head to replay is not a reason to claim the client's bytes
		{name: "client without a head", p: asSentRelay(provider.AsSentClient), to: provider.Anthropic, h: nil, want: ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := asSentProfile(c.p, c.to, c.h); got != c.want {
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
			if got := asSentProfile(c.p, c.to, head); got != "" {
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
		p := asSentRelay(asSent)
		p.Account = &provider.Account{}
		if got := asSentProfile(p, provider.Anthropic, head); got != "" {
			t.Errorf("%s on an account provider = %q, want magpie's own", asSent, got)
		}
	}
}

// TestAsSentWantedIsOnlyTheClientOnItsOwnAPI pins that the byte pipe is the
// client's own profile alone -- the named ones run inside net/http -- and that
// it is used only when the client spoke the API the provider is being asked
// on. A translation carries magpie's body, never the client's.
func TestAsSentWantedIsOnlyTheClientOnItsOwnAPI(t *testing.T) {
	for _, c := range []struct {
		name   string
		asSent string
		from   provider.Protocol
		to     provider.Protocol
		want   bool
	}{
		{name: "client on the client's own API", asSent: provider.AsSentClient, from: provider.Anthropic, to: provider.Anthropic, want: true},
		{name: "client on Chat's own API", asSent: provider.AsSentClient, from: provider.Chat, to: provider.Chat, want: true},
		{name: "client on Responses' own API", asSent: provider.AsSentClient, from: provider.Responses, to: provider.Responses, want: true},
		{name: "the older on is the client", asSent: provider.AsSentOn, from: provider.Anthropic, to: provider.Anthropic, want: true},
		{name: "OpenAI client on an Anthropic provider", asSent: provider.AsSentClient, from: provider.Chat, to: provider.Anthropic},
		{name: "OpenAI client on a Responses provider", asSent: provider.AsSentClient, from: provider.Chat, to: provider.Responses},
		{name: "Anthropic client on a Chat provider", asSent: provider.AsSentClient, from: provider.Anthropic, to: provider.Chat},
		{name: "Anthropic client on a Responses provider", asSent: provider.AsSentClient, from: provider.Anthropic, to: provider.Responses},
		{name: "Responses client on a Chat provider", asSent: provider.AsSentClient, from: provider.Responses, to: provider.Chat},
		{name: "Responses client on an Anthropic provider", asSent: provider.AsSentClient, from: provider.Responses, to: provider.Anthropic},
		{name: "a client whose protocol is unknown", asSent: provider.AsSentClient, to: provider.Anthropic},
		{name: "Claude's named profile", asSent: provider.AsSentClaude, from: provider.Anthropic, to: provider.Anthropic},
		{name: "Codex's named profile", asSent: provider.AsSentCodex, from: provider.Responses, to: provider.Responses},
		{name: "magpie's own", asSent: provider.AsSentMagpie, from: provider.Anthropic, to: provider.Anthropic},
		{name: "auto", from: provider.Anthropic, to: provider.Anthropic},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := &asSentHead{method: "POST", target: "/v1/messages", version: "HTTP/1.1", from: c.from}
			if got := asSentWanted(asSentRelay(c.asSent), c.to, h); got != c.want {
				t.Fatalf("asSentWanted = %v, want %v", got, c.want)
			}
		})
	}
}

// TestAsSentTargetPath does not double the API segment both the provider's
// base and the client's path name: a provider at .../v1 asked /v1/chat/...
// goes to /v1/chat/..., not /v1/v1/chat/....
func TestAsSentTargetPath(t *testing.T) {
	for _, c := range []struct {
		name   string
		prefix string
		target string
		want   string
	}{
		{name: "the base has no path", target: "/v1/chat/completions", want: "/v1/chat/completions"},
		{name: "the client already names the base", prefix: "/v1", target: "/v1/chat/completions", want: "/v1/chat/completions"},
		{name: "the client names the base alone", prefix: "/v1", target: "/v1", want: "/v1"},
		{name: "the client's path is under the base", prefix: "/v1", target: "/chat/completions", want: "/v1/chat/completions"},
		{name: "the client's path is a longer segment", prefix: "/v1", target: "/v1beta/models", want: "/v1/v1beta/models"},
		{name: "a base of several segments", prefix: "/api/v1", target: "/v1/chat/completions", want: "/api/v1/chat/completions"},
		{name: "a prefixed base", prefix: "/anthropic/v1", target: "/v1/messages", want: "/anthropic/v1/messages"},
		{name: "the client names only the base's tail", prefix: "/api/v1", target: "/v1", want: "/api/v1"},
		{name: "a target that isn't a path", prefix: "/v1", target: "http://relay.example/v1/chat", want: "http://relay.example/v1/chat"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := asSentTargetPath(c.prefix, c.target); got != c.want {
				t.Fatalf("asSentTargetPath(%q, %q) = %q, want %q", c.prefix, c.target, got, c.want)
			}
		})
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
			{"host", "magpie.example"},
			{"user-agent", "claude-cli/2.1.332 (external, sdk-cli)"},
			{"content-type", "application/json"},
			{"anthropic-version", "2023-06-01"},
			{"x-api-key", "sk-live"},
			{"content-length", "17"},
		},
	}
	want := "POST /v1/messages HTTP/1.1\r\n" +
		"host: relay.example\r\n" +
		"user-agent: claude-cli/2.1.332 (external, sdk-cli)\r\n" +
		"content-type: application/json\r\n" +
		"anthropic-version: 2023-06-01\r\n" +
		"x-api-key: sk-live\r\n" +
		"content-length: 17\r\n" +
		"\r\n"
	if got := string(asSentHeadBytes(h, "relay.example", "/v1/messages")); got != want {
		t.Fatalf("head = %q, want %q", got, want)
	}
}

// TestAsSentHeadBytesHostAndTarget: the two fields the provider owns are the
// only ones rewritten, and every client line keeps its place.
func TestAsSentHeadBytesHostAndTarget(t *testing.T) {
	for _, c := range []struct {
		name   string
		lines  [][2]string
		host   string
		target string
		want   string
	}{
		{
			name:   "the client's casing and position are kept",
			lines:  [][2]string{{"Host", "magpie.example"}, {"accept", "*/*"}},
			host:   "api.anthropic.com",
			target: "/v1/messages",
			want:   "POST /v1/messages HTTP/1.1\r\nHost: api.anthropic.com\r\naccept: */*\r\n\r\n",
		},
		{
			name:   "the target written is the one given",
			lines:  [][2]string{{"host", "magpie.example"}},
			host:   "relay.example",
			target: "/v1/v1/messages",
			want:   "POST /v1/v1/messages HTTP/1.1\r\nhost: relay.example\r\n\r\n",
		},
		{
			name:   "a head without a host gets one, last",
			lines:  [][2]string{{"accept", "*/*"}},
			host:   "relay.example",
			target: "/v1/messages",
			want:   "POST /v1/messages HTTP/1.1\r\naccept: */*\r\nHost: relay.example\r\n\r\n",
		},
		{
			name:   "a second host is dropped, not sent twice",
			lines:  [][2]string{{"host", "magpie.example"}, {"HOST", "other.example"}, {"accept", "*/*"}},
			host:   "relay.example",
			target: "/v1/messages",
			want:   "POST /v1/messages HTTP/1.1\r\nhost: relay.example\r\naccept: */*\r\n\r\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := &asSentHead{method: "POST", target: "/v1/messages", version: "HTTP/1.1", lines: c.lines}
			if got := string(asSentHeadBytes(h, c.host, c.target)); got != c.want {
				t.Fatalf("head = %q, want %q", got, c.want)
			}
		})
	}
}

// TestAsSentTarget: the pipe dials the provider's own address, and a base with
// none to dial is one no profile can speak.
func TestAsSentTarget(t *testing.T) {
	for _, c := range []struct {
		name   string
		p      provider.Provider
		to     provider.Protocol
		host   string
		port   string
		prefix string
		ok     bool
	}{
		{name: "a bare host", p: asSentRelay(""), to: provider.Anthropic, host: "relay.example", port: "443", ok: true},
		{name: "a port", p: provider.Provider{Anthropic: "https://relay.example:8443"}, to: provider.Anthropic, host: "relay.example", port: "8443", ok: true},
		{name: "a base path", p: provider.Provider{Responses: "https://relay.example/v1/"}, to: provider.Responses, host: "relay.example", port: "443", prefix: "/v1", ok: true},
		{name: "plain http", p: provider.Provider{Anthropic: "http://relay.example"}, to: provider.Anthropic},
		{name: "no base", p: provider.Provider{}, to: provider.Anthropic},
		{name: "not this protocol's base", p: provider.Provider{Responses: "https://relay.example"}, to: provider.Anthropic},
	} {
		t.Run(c.name, func(t *testing.T) {
			host, port, prefix, ok := asSentTarget(c.p, c.to)
			if host != c.host || port != c.port || prefix != c.prefix || ok != c.ok {
				t.Fatalf("asSentTarget = %q %q %q %v, want %q %q %q %v",
					host, port, prefix, ok, c.host, c.port, c.prefix, c.ok)
			}
		})
	}
}
