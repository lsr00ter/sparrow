package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/provider"
)

// as-sent wire: the profile's head is the only thing on the wire, and the
// client's identity is gone from it whatever sent the request.

func TestParseHeadTemplate(t *testing.T) {
	tpl := parseHeadTemplate("POST /v1/messages HTTP/1.1\r\n" +
		"host: relay.example\r\n" +
		"user-agent: claude-cli/2.1.332 (external, sdk-cli)\r\n" +
		"x-api-key: <key>\r\n" +
		"\r\n")
	if tpl.requestLine != [3]string{"POST", "/v1/messages", "HTTP/1.1"} {
		t.Fatalf("request line = %q", tpl.requestLine)
	}
	if len(tpl.lines) != 3 {
		t.Fatalf("%d lines, want 3", len(tpl.lines))
	}
	if got := tpl.lines[1]; got != [2]string{"user-agent", "claude-cli/2.1.332 (external, sdk-cli)"} {
		t.Fatalf("user-agent line = %q", got)
	}
}

// TestHeadTemplatesAreTheClientsOwn pins the two captures the profiles are
// built from: the lines a relay reads to decide which agent is calling.
func TestHeadTemplatesAreTheClientsOwn(t *testing.T) {
	claude := claudeHeadTemplate()
	if claude.requestLine[1] != "/v1/messages?beta=true" {
		t.Fatalf("claude request line = %q", claude.requestLine)
	}
	for _, want := range [][2]string{
		{"User-Agent", "claude-cli/2.1.332 (external, sdk-cli)"},
		{"x-app", "cli"},
		{"anthropic-version", "2023-06-01"},
		{"Accept-Encoding", "gzip, deflate, br, zstd"},
	} {
		if !headHasLine(claude, want[0], want[1]) {
			t.Errorf("claude head is missing %s: %s", want[0], want[1])
		}
	}

	codex := codexHeadTemplate()
	if codex.requestLine[1] != "/v1/responses" {
		t.Fatalf("codex request line = %q", codex.requestLine)
	}
	for _, want := range [][2]string{
		{"originator", "codex_exec"},
		{"accept", "text/event-stream"},
		{"x-codex-beta-features", "remote_compaction_v2"},
	} {
		if !headHasLine(codex, want[0], want[1]) {
			t.Errorf("codex head is missing %s: %s", want[0], want[1])
		}
	}
	if len(codex.lines) != 13 {
		t.Errorf("codex head has %d lines, want 13", len(codex.lines))
	}
}

func headHasLine(tpl *headTemplate, name, value string) bool {
	for _, l := range tpl.lines {
		if l[0] == name && l[1] == value {
			return true
		}
	}
	return false
}

// clientRequest is a request from an agent that is not the profile's, with
// every identity line such an agent sends.
func clientRequest(target string) *http.Request {
	req := httptest.NewRequest("POST", target, strings.NewReader(`{"model":"m1"}`))
	req.Header = http.Header{
		"User-Agent":                  {"pi/1.2"},
		"X-Stainless-Lang":            {"python3.13"},
		"X-Stainless-Os":              {"Windows"},
		"X-Stainless-Package-Version": {"9.9.9-client"},
		"Originator":                  {"pi"},
		"Session-Id":                  {"client-session"},
		"X-Codex-Window-Id":           {"client-window:0"},
		"Authorization":               {"Bearer sk-live"},
	}
	return req
}

// TestClaudeHeadIsOnlyClaudes: whatever the client sent, the head is the
// template's, with the credential in the one line the template keeps for it.
func TestClaudeHeadIsOnlyClaudes(t *testing.T) {
	tr := &asSentTransport{p: asSentRelay(provider.AsSentClaude)}
	req := clientRequest("https://relay.example/v1/messages")
	body := []byte(`{"model":"m1"}`)
	head := string(tr.headFor(provider.AsSentClaude, claudeHeadTemplate(), req, body))

	// the capture carries eight X-Stainless-* lines of Claude Code's own, so
	// the guard is the client's values, and the names only the client sends --
	// not the names, which the two share.
	for _, leaked := range []string{
		"pi/1.2",       // User-Agent
		"python3.13",   // X-Stainless-Lang
		"Windows",      // X-Stainless-Os
		"9.9.9-client", // X-Stainless-Package-Version
		"Originator", "originator",
		"client-session", "client-window",
	} {
		if strings.Contains(head, leaked) {
			t.Errorf("the client's %q leaked into Claude Code's head:\n%s", leaked, head)
		}
	}
	for _, want := range []string{
		"POST /v1/messages?beta=true HTTP/1.1\r\n",
		"User-Agent: claude-cli/2.1.332 (external, sdk-cli)\r\n",
		"x-app: cli\r\n",
		"authorization: Bearer sk-live\r\n",
		"Host: relay.example\r\n",
		"Content-Length: " + strconv.Itoa(len(body)) + "\r\n",
	} {
		if !strings.Contains(head, want) {
			t.Errorf("Claude Code's head is missing %q:\n%s", want, head)
		}
	}
	if strings.Contains(head, "<key>") {
		t.Errorf("the template's placeholder key was sent:\n%s", head)
	}
}

// TestCodexHeadIsOnlyCodexs is the same guard for Codex, whose head carries
// the identifiers a relay keys a session on.
func TestCodexHeadIsOnlyCodexs(t *testing.T) {
	tr := &asSentTransport{p: asSentRelay(provider.AsSentCodex)}
	req := clientRequest("https://relay.example/v1/responses")
	req.Header.Set("X-Codex-Turn-Metadata", `{"installation_id":"11111111-1111-4111-8111-111111111111","session_id":"theirs"}`)
	body := []byte(`{"model":"m1","store":false}`)
	head := string(tr.headFor(provider.AsSentCodex, codexHeadTemplate(), req, body))

	for _, leaked := range []string{"pi/1.2", "client-session", "client-window", "11111111-1111", "theirs", "127.0.0.1", "41898"} {
		if strings.Contains(head, leaked) {
			t.Errorf("the client's %q leaked into Codex's head:\n%s", leaked, head)
		}
	}
	for _, want := range []string{
		"POST /v1/responses HTTP/1.1\r\n",
		"originator: codex_exec\r\n",
		"authorization: Bearer sk-live\r\n",
		"host: relay.example\r\n",
		"content-length: " + strconv.Itoa(len(body)) + "\r\n",
	} {
		if !strings.Contains(head, want) {
			t.Errorf("Codex's head is missing %q:\n%s", want, head)
		}
	}

	// the turn block is Codex's own shape, with magpie's ids
	meta := headValue(head, "x-codex-turn-metadata")
	if meta == "" {
		t.Fatalf("no turn metadata:\n%s", head)
	}
	if !json.Valid([]byte(meta)) {
		t.Fatalf("turn metadata is not JSON: %s", meta)
	}
	if got := gjson.Get(meta, "installation_id").String(); got != asSentUUID(tr.p, "codex-install") {
		t.Errorf("installation_id = %q, want the provider's own", got)
	}
	if got := gjson.Get(meta, "session_id").String(); got != asSentUUID(tr.p, "codex-session") {
		t.Errorf("session_id = %q, want the provider's own", got)
	}
	if got := gjson.Get(meta, "thread_id").String(); got != asSentUUID(tr.p, "codex-session") {
		t.Errorf("thread_id = %q, want the session's", got)
	}
	if got := gjson.Get(meta, "request_kind").String(); got != "turn" {
		t.Errorf("request_kind = %q", got)
	}
	if got := gjson.Get(meta, "turn_started_at_unix_ms").Int(); got <= 0 {
		t.Errorf("turn_started_at_unix_ms = %d", got)
	}

	// and the lines that name the session name the same one
	for _, name := range []string{"session-id", "thread-id", "x-client-request-id"} {
		if got := headValue(head, name); got != asSentUUID(tr.p, "codex-session") {
			t.Errorf("%s = %q, want the session's", name, got)
		}
	}
	if got := headValue(head, "x-codex-window-id"); got != asSentUUID(tr.p, "codex-session")+":0" {
		t.Errorf("x-codex-window-id = %q", got)
	}
}

// headValue is a header's value from a written head, matched by name
// case-insensitively.
func headValue(head, name string) string {
	for _, line := range strings.Split(head, "\r\n") {
		n, v, ok := strings.Cut(line, ": ")
		if ok && strings.EqualFold(n, name) {
			return v
		}
	}
	return ""
}

// TestHeadKeepsTheTemplatesOrder: the lines go out in the order the template
// has them, not sorted.
func TestHeadKeepsTheTemplatesOrder(t *testing.T) {
	tr := &asSentTransport{p: asSentRelay(provider.AsSentClaude)}
	head := string(tr.headFor(provider.AsSentClaude, claudeHeadTemplate(), clientRequest("https://relay.example/v1/messages"), nil))
	var names []string
	for i, line := range strings.Split(head, "\r\n") {
		if i == 0 || line == "" {
			continue
		}
		n, _, _ := strings.Cut(line, ":")
		names = append(names, n)
	}
	// the capture starts with Accept and ends with Content-Length; Go's own
	// writer would have sorted both away
	if len(names) < 2 || names[0] != "Accept" {
		t.Fatalf("head does not start with Accept: %v", names)
	}
	if names[len(names)-1] != "Content-Length" {
		t.Fatalf("head does not end with Content-Length: %v", names)
	}
}

// TestClaudeTargetAsksForBeta: Claude Code asks Messages with ?beta=true, and
// a relay that serves it alone reads the bare path as an SDK's request.
func TestClaudeTargetAsksForBeta(t *testing.T) {
	tr := &asSentTransport{}
	tpl := claudeHeadTemplate()
	for _, c := range []struct{ in, want string }{
		{"https://relay.example/v1/messages", "/v1/messages?beta=true"},
		{"https://relay.example/v1/messages?beta=true", "/v1/messages?beta=true"},
		{"https://relay.example/v1/messages?stream=true", "/v1/messages?stream=true"},
		{"https://relay.example/v1/messages/count_tokens", "/v1/messages/count_tokens"},
	} {
		req := httptest.NewRequest("POST", c.in, nil)
		if got := tr.targetFor(provider.AsSentClaude, tpl, req); got != c.want {
			t.Errorf("%s: target = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestTemplateForOnlyTheProfilesBase: a request to a base the profile is not
// about goes as magpie sends it.
func TestTemplateForOnlyTheProfilesBase(t *testing.T) {
	p := asSentRelay(provider.AsSentClaude)
	claude := &asSentTransport{p: p}
	if _, ok := claude.templateFor(provider.AsSentClaude, httptest.NewRequest("POST", "https://relay.example/v1/messages", nil)); !ok {
		t.Error("a Messages request did not take Claude Code's head")
	}
	if _, ok := claude.templateFor(provider.AsSentClaude, httptest.NewRequest("GET", "https://relay.example/v1/models", nil)); !ok {
		t.Error("the model list did not take Claude Code's head")
	}
	if _, ok := claude.templateFor(provider.AsSentClaude, httptest.NewRequest("POST", "https://other.example/v1/messages", nil)); ok {
		t.Error("another host took Claude Code's head")
	}

	codex := &asSentTransport{p: asSentRelay(provider.AsSentCodex)}
	if _, ok := codex.templateFor(provider.AsSentCodex, httptest.NewRequest("POST", "https://relay.example/v1/responses", nil)); !ok {
		t.Error("a Responses request did not take Codex's head")
	}
	if _, ok := codex.templateFor(provider.AsSentCodex, httptest.NewRequest("POST", "https://relay.example/v1/chat/completions", nil)); ok {
		t.Error("a chat request took Codex's head")
	}
}

// TestAsSentUnder pins the base test, including the case a prefix test gets
// wrong: relay.example is not under relay.example.evil.
func TestAsSentUnder(t *testing.T) {
	for _, c := range []struct {
		url, base string
		want      bool
	}{
		{"https://relay.example/v1/messages", "https://relay.example", true},
		{"https://relay.example/v1/messages", "https://relay.example/", true},
		{"https://relay.example", "https://relay.example", true},
		{"https://relay.example/v1", "https://relay.example/v1", true},
		{"https://relay.example/v1/x", "https://relay.example/v1", true},
		{"https://relay.example.evil/v1", "https://relay.example", false},
		{"https://relay.example/other", "https://relay.example/v1", false},
		{"https://relay.example/v1", "", false},
	} {
		if got := asSentUnder(c.url, c.base); got != c.want {
			t.Errorf("asSentUnder(%q, %q) = %v, want %v", c.url, c.base, got, c.want)
		}
	}
}

// TestNewAsSentTransportOnlyForTheNamedProfiles: magpie's own head, a
// retired value and auto all leave the transport alone, and a model's own
// profile installs it just as the provider's does.
func TestNewAsSentTransportOnlyForTheNamedProfiles(t *testing.T) {
	for _, c := range []struct {
		asSent string
		models map[string]string
		want   bool
	}{
		{asSent: provider.AsSentClaude, want: true},
		{asSent: provider.AsSentCodex, want: true},
		{asSent: provider.AsSentMagpie, want: false},
		{asSent: provider.AsSentClient, want: false},
		{asSent: provider.AsSentOn, want: false},
		{asSent: provider.AsSentOff, want: false},
		{asSent: "", want: false},
		{asSent: "", models: map[string]string{"m": provider.AsSentCodex}, want: true},
		{asSent: "", models: map[string]string{"m": provider.AsSentMagpie}, want: false},
	} {
		p := asSentRelay(c.asSent)
		p.AsSentModels = c.models
		if got := newAsSentTransport(p, nil) != nil; got != c.want {
			t.Errorf("%q %v: transport = %v, want %v", c.asSent, c.models, got, c.want)
		}
	}
}

// TestRoundTripLeavesOtherRequestsAlone: a request the profile is not about
// goes through the transport underneath, untouched.
func TestRoundTripLeavesOtherRequestsAlone(t *testing.T) {
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(strings.NewReader("ok")),
			Header:     make(http.Header),
			Request:    req,
		}, nil
	})
	tr := &asSentTransport{p: asSentRelay(provider.AsSentClaude), base: base}
	req := clientRequest("https://other.example/v1/chat/completions")
	res, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if got := req.Header.Get("User-Agent"); got != "pi/1.2" {
		t.Fatalf("the request was rewritten on its way to another host: %q", got)
	}
}

// TestAsSentIdentifiersAreStablePerProvider: the same provider presents the
// same client every turn, and two providers never present the same one.
func TestAsSentIdentifiersAreStablePerProvider(t *testing.T) {
	a := asSentRelay(provider.AsSentCodex)
	b := asSentRelay(provider.AsSentCodex)
	b.ID = "p2"

	if asSentUUID(a, "codex-session") != asSentUUID(a, "codex-session") {
		t.Error("the session id is not stable")
	}
	if asSentUUID(a, "codex-session") == asSentUUID(b, "codex-session") {
		t.Error("two providers present the same session id")
	}
	if asSentUUID(a, "codex-session") == asSentUUID(a, "codex-install") {
		t.Error("two purposes present the same id")
	}
	if got := len(asSentHex(a, "claude-user", 32)); got != 64 {
		t.Errorf("claude user hash is %d hex characters, want 64", got)
	}

	b.ID, b.Key = a.ID, "another-key"
	if asSentUUID(a, "codex-session") == asSentUUID(b, "codex-session") {
		t.Error("the ids do not depend on the key")
	}
}
