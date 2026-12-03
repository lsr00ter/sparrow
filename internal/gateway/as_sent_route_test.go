package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// as-sent route: the wire a model goes out on, read from the provider and
// model, never from the request.

// asSentRelay is a provider that speaks all three APIs the profiles are
// about, over TLS, with no account.
func asSentRelay(asSent string) provider.Provider {
	return provider.Provider{
		ID:        "p1",
		Name:      "Relay",
		Key:       "provider-key",
		AsSent:    asSent,
		Chat:      "https://relay.example/v1",
		Anthropic: "https://relay.example",
		Responses: "https://relay.example/v1",
	}
}

// TestAsSentRouteOf: a route is a provider and a model, and its profile
// names the API a request goes out on. magpie's own head names none, and the
// retired values read as it.
func TestAsSentRouteOf(t *testing.T) {
	relay := asSentRelay("")
	relay.AsSentModels = map[string]string{
		"gpt-6.2-sol":     provider.AsSentCodex,
		"claude-opus-5-5": provider.AsSentClaude,
		"magpie-1":        provider.AsSentMagpie,
	}
	for _, c := range []struct {
		name    string
		p       provider.Provider
		model   string
		proto   provider.Protocol
		profile string
	}{
		{"nothing set", relay, "m1", "", ""},
		{"magpie", relay, "magpie-1", "", ""},
		{"the provider's claude", provider.Provider{AsSent: provider.AsSentClaude}, "m1", provider.Anthropic, provider.AsSentClaude},
		{"the provider's codex", provider.Provider{AsSent: provider.AsSentCodex}, "m1", provider.Responses, provider.AsSentCodex},
		{"a model's codex", relay, "gpt-6.2-sol", provider.Responses, provider.AsSentCodex},
		{"a model's claude", relay, "claude-opus-5-5", provider.Anthropic, provider.AsSentClaude},
		{"a model's magpie over the provider's", func() provider.Provider {
			p := relay
			p.AsSent = provider.AsSentCodex
			return p
		}(), "magpie-1", "", ""},
		{"retired", provider.Provider{AsSent: provider.AsSentClient}, "m1", "", ""},
		{"retired on", provider.Provider{AsSent: provider.AsSentOn}, "m1", "", ""},
	} {
		to, profile := asSentRouteOf(c.p, c.model)
		if to != c.proto || profile != c.profile {
			t.Errorf("%s: route = %q/%q, want %q/%q", c.name, profile, to, c.profile, c.proto)
		}
	}
}

// TestAsSentRouteProblem: a route that names a wire it can't speak says why,
// and one that can says nothing.
func TestAsSentRouteProblem(t *testing.T) {
	for _, c := range []struct {
		name    string
		p       provider.Provider
		model   string
		to      provider.Protocol
		profile string
		want    string
	}{
		{"a relay with both", asSentRelay(provider.AsSentClaude), "m1", provider.Anthropic, provider.AsSentClaude, ""},
		{"codex", asSentRelay(provider.AsSentCodex), "m1", provider.Responses, provider.AsSentCodex, ""},
		{"no endpoint", provider.Provider{ID: "p1", Name: "Relay", Responses: "https://relay.example/v1"}, "m1", provider.Anthropic, provider.AsSentClaude,
			"Relay sends m1 as Claude Code but has no Messages endpoint"},
		{"an account", provider.Provider{ID: "p1", Name: "Relay", Anthropic: "https://api.anthropic.com", Account: &provider.Account{}}, "m1", provider.Anthropic, provider.AsSentClaude,
			"Relay signs in with an account of its own, whose login a wire profile can't replace"},
	} {
		if got := asSentRouteProblem(c.p, c.model, c.to, c.profile); got != c.want {
			t.Errorf("%s: problem = %q, want %q", c.name, got, c.want)
		}
	}
}

// asSentRouteUpstream saves a provider that speaks one profile's API, and
// counts how often its vendor is asked.
func asSentRouteUpstream(t *testing.T, profile string) *int {
	t.Helper()
	noRests()
	t.Cleanup(noRests)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	t.Cleanup(up.Close)
	p := provider.Provider{ID: "fake", Name: "Fake", Key: "k", Models: []string{"m1"}, AsSent: profile}
	p.Responses = up.URL + "/v1"
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	return &calls
}

// Two turns a profiled route can't carry, and refuses rather than send on
// magpie's head or as the client wrote it: a sealed subagent task, which a
// translation would drop, and /responses/compact, whose only route is the
// relay's. Both answer before the vendor is asked, and name the wire the
// route speaks.
func TestAsSentRouteRefusesASealedTask(t *testing.T) {
	fresh(t)
	calls := asSentRouteUpstream(t, provider.AsSentCodex)
	// the lead's turn was answered by the route's provider, so the task may
	// go back to it; the wire is what can't carry it
	usage.Append(usage.Record{Time: time.Now(), Agent: "codex", Provider: "fake", Model: "m1", Status: 200, Session: "lead-1", NativeSession: "lead-1"})
	rec := codexSubTurn(New(), "fake/m1", "worker-1", "lead-1", sealedTaskFernet)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Fake sends m1 as Codex") || !strings.Contains(rec.Body.String(), "can't carry a sealed subagent task") {
		t.Errorf("a sealed task on a Codex route: %d %s", rec.Code, rec.Body)
	}
	if *calls != 0 {
		t.Errorf("the vendor was asked %d times", *calls)
	}
}

func TestAsSentRouteRefusesUnaryCompact(t *testing.T) {
	fresh(t)
	calls := asSentRouteUpstream(t, provider.AsSentCodex)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/responses/compact", strings.NewReader(`{"model":"fake/m1","input":[]}`))
	New().Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Fake sends m1 as Codex") || !strings.Contains(rec.Body.String(), "whose wire has no compaction route") {
		t.Errorf("a unary compaction on a Codex route: %d %s", rec.Code, rec.Body)
	}
	if *calls != 0 {
		t.Errorf("the vendor was asked %d times", *calls)
	}
}

// TestAsSentRouteProfile: the profile the transport reads per request is the
// one attempt put on the context, and a request that names no route — a model
// list, a balance — goes as the provider's own. An account's route is none.
func TestAsSentRouteProfile(t *testing.T) {
	claude := asSentRelay(provider.AsSentClaude)
	claude.AsSentModels = map[string]string{"gpt-6.2-sol": provider.AsSentCodex}

	if got := asSentRouteProfile(context.Background(), claude); got != provider.AsSentClaude {
		t.Errorf("no route: profile = %q, want the provider's", got)
	}
	ctx := withAsSentRoute(context.Background(), provider.AsSentCodex)
	if got := asSentRouteProfile(ctx, claude); got != provider.AsSentCodex {
		t.Errorf("a codex route on a claude provider: profile = %q, want codex", got)
	}
	// an empty route on the context is none, and reads as the provider's:
	// attempt only puts a named profile there
	if got := asSentRouteProfile(withAsSentRoute(context.Background(), ""), claude); got != provider.AsSentClaude {
		t.Errorf("an empty route: profile = %q, want the provider's", got)
	}
	account := claude
	account.Account = &provider.Account{}
	if got := asSentRouteProfile(context.Background(), account); got != "" {
		t.Errorf("an account: profile = %q, want none", got)
	}
}

// TestAsSentClientOf: whose wire a request asks for by being itself, and no
// client's for anything magpie doesn't hold a wire for.
func TestAsSentClientOf(t *testing.T) {
	for _, c := range []struct {
		name string
		r    *http.Request
		want string
	}{
		{"Claude Code's User-Agent", asSentAsk("claude-cli/2.1.332 (external, cli)", "", "/v1/messages"), provider.AsSentClaude},
		{"Codex's User-Agent", asSentAsk("codex_cli_rs/0.159.2 (Mac OS 26.6.0; arm64) kitty", "", "/v1/responses"), provider.AsSentCodex},
		{"Codex's originator", asSentAsk("", "codex_exec", "/v1/responses"), provider.AsSentCodex},
		{"Codex's IDE extension", asSentAsk("", "acp-extension-codex", "/v1/responses"), provider.AsSentCodex},
		{"another client", asSentAsk("pi/1.2", "pi", "/v1/messages"), ""},
	} {
		if got := asSentClientOf(c.r); got != c.want {
			t.Errorf("%s: client = %q, want %q", c.name, got, c.want)
		}
	}
}

// asSentAsk is a request as a client sends it: its User-Agent, its originator,
// and the path it speaks.
func asSentAsk(ua, originator, path string, tweak ...func(*http.Request)) *http.Request {
	r := httptest.NewRequest("POST", "https://magpie.example"+path, strings.NewReader(`{"model":"m1"}`))
	r.Header.Del("User-Agent")
	r.Header.Del("Originator")
	if ua != "" {
		r.Header.Set("User-Agent", ua)
	}
	if originator != "" {
		r.Header.Set("Originator", originator)
	}
	for _, f := range tweak {
		f(r)
	}
	return r
}

// TestAsSentClientWire: the default route wears the client's own wire where
// the client spoke the API that wire names and the provider can carry it, and
// magpie's build everywhere else: a client that speaks another API, a route
// that names a wire, an account, and a provider without TLS.
func TestAsSentClientWire(t *testing.T) {
	relay := asSentRelay("")
	plain := asSentRelay("")
	plain.Anthropic, plain.Responses, plain.Chat = "http://relay.example", "http://relay.example/v1", "http://relay.example/v1"
	named := asSentRelay(provider.AsSentMagpie)
	account := asSentRelay("")
	account.Account = &provider.Account{}
	for _, c := range []struct {
		name  string
		p     provider.Provider
		model string
		from  provider.Protocol
		r     *http.Request
		want  string
	}{
		{"Claude Code on Messages", relay, "m1", provider.Anthropic, asSentAsk("claude-cli/2.1.332 (external, cli)", "", "/v1/messages"), provider.AsSentClaude},
		{"Codex on Responses", relay, "m1", provider.Responses, asSentAsk("codex_cli_rs/0.159.2", "", "/v1/responses"), provider.AsSentCodex},
		{"another client", relay, "m1", provider.Anthropic, asSentAsk("pi/1.2", "pi", "/v1/messages"), ""},
		{"Claude Code on Chat", relay, "m1", provider.Chat, asSentAsk("claude-cli/2.1.332 (external, cli)", "", "/v1/chat/completions"), ""},
		{"Codex on Messages", relay, "m1", provider.Anthropic, asSentAsk("codex_cli_rs/0.159.2", "", "/v1/messages"), ""},
		{"a route that names magpie's own", named, "m1", provider.Anthropic, asSentAsk("claude-cli/2.1.332 (external, cli)", "", "/v1/messages"), ""},
		{"a model that names magpie's own", func() provider.Provider {
			p := relay
			p.AsSentModels = map[string]string{"m1": provider.AsSentMagpie}
			return p
		}(), "m1", provider.Anthropic, asSentAsk("claude-cli/2.1.332 (external, cli)", "", "/v1/messages"), ""},
		{"an account", account, "m1", provider.Anthropic, asSentAsk("claude-cli/2.1.332 (external, cli)", "", "/v1/messages"), ""},
		{"a provider without TLS", plain, "m1", provider.Anthropic, asSentAsk("claude-cli/2.1.332 (external, cli)", "", "/v1/messages"), ""},
		{"a provider with no endpoint for it", func() provider.Provider {
			p := asSentRelay("")
			p.Anthropic = ""
			return p
		}(), "m1", provider.Anthropic, asSentAsk("claude-cli/2.1.332 (external, cli)", "", "/v1/messages"), ""},
		{"a request another magpie passed on", relay, "m1", provider.Anthropic, asSentAsk("magpie/1.7.0", "", "/v1/messages", func(r *http.Request) {
			// its head is that magpie's; the agent's User-Agent is only a name
			// in a header withCaller took off (remote_magpie.go)
			c := caller{ua: "claude-cli/2.1.332 (external, cli)", relayed: true}
			*r = *r.WithContext(context.WithValue(r.Context(), callerCtx{}, c))
		}), ""},
	} {
		if got := asSentClientWire(c.p, c.model, c.from, c.r); got != c.want {
			t.Errorf("%s: wire = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestAsSentWireOf: the client's wire is read where the route names none, the
// route's own stands over it, and a request that names no route at all — a
// model list, a balance — goes as the provider's own profile.
func TestAsSentWireOf(t *testing.T) {
	claude := asSentRelay(provider.AsSentClaude)
	if got := asSentWireOf(withAsSentWire(context.Background(), claude, provider.AsSentCodex), claude); got != provider.AsSentCodex {
		t.Errorf("the client's wire on a claude route: profile = %q, want codex", got)
	}
	ctx := withAsSentRoute(context.Background(), provider.AsSentClaude)
	ctx = withAsSentWire(ctx, asSentRelay(""), provider.AsSentCodex)
	if got := asSentWireOf(ctx, asSentRelay("")); got != provider.AsSentClaude {
		t.Errorf("the route's wire over the client's: profile = %q, want claude", got)
	}
	if got := asSentWireOf(withAsSentWire(context.Background(), claude, "not a wire"), claude); got != provider.AsSentClaude {
		t.Errorf("a word that is no wire: profile = %q, want the provider's", got)
	}
	if got := asSentWireOf(context.Background(), asSentRelay("")); got != "" {
		t.Errorf("a default route with no client's wire: profile = %q, want magpie's build", got)
	}
	// an ask magpie makes while serving a request carries its context, and
	// the wire chosen for that route is not another provider's
	other := asSentRelay("")
	other.ID = "p2"
	if got := asSentWireOf(withAsSentWire(context.Background(), claude, provider.AsSentClaude), other); got != "" {
		t.Errorf("another provider's wire: profile = %q, want none", got)
	}
	account := asSentRelay("")
	account.Account = &provider.Account{}
	if got := asSentWireOf(withAsSentWire(context.Background(), account, provider.AsSentClaude), account); got != "" {
		t.Errorf("an account: profile = %q, want none", got)
	}
}

// TestAsSentRouteNames: an error names the agent whose wire the route speaks,
// not the profile's id.
func TestAsSentRouteNames(t *testing.T) {
	for profile, want := range map[string]string{
		provider.AsSentClaude: "Claude Code",
		provider.AsSentCodex:  "Codex",
		provider.AsSentMagpie: "magpie",
		"":                    "magpie",
	} {
		if got := asSentAgentName(profile); got != want {
			t.Errorf("asSentAgentName(%q) = %q, want %q", profile, got, want)
		}
	}
	for proto, want := range map[provider.Protocol]string{
		provider.Anthropic: "Messages",
		provider.Responses: "Responses",
		provider.Chat:      "Chat",
		provider.Gemini:    "Gemini",
	} {
		if got := asSentAPIName(proto); got != want {
			t.Errorf("asSentAPIName(%q) = %q, want %q", proto, got, want)
		}
	}
	// and the one refusal a person is most likely to meet reads as a
	// sentence: the model, the wire, and what is missing
	if msg := asSentRouteProblem(provider.Provider{Name: "Relay"}, "gpt-6.2-sol", provider.Responses, provider.AsSentCodex); !strings.HasPrefix(msg, "Relay sends gpt-6.2-sol as Codex but has no Responses endpoint") {
		t.Errorf("problem = %q", msg)
	}
}
