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
