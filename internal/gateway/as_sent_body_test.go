package gateway

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/provider"
)

// as-sent body: the identity fields are the profile's client's, and the
// answer is readable whatever encoding it arrived in.

func TestJSONDrop(t *testing.T) {
	for _, c := range []struct {
		name, in, key, want string
	}{
		{"last field", `{"a":1,"b":2}`, "b", `{"a":1}`},
		{"first field", `{"b":2,"a":1}`, "b", `{"a":1}`},
		{"only field", `{"b":2}`, "b", `{}`},
		{"middle field", `{"a":1,"b":2,"c":3}`, "b", `{"a":1,"c":3}`},
		{"absent", `{"a":1}`, "b", `{"a":1}`},
		{"nested object", `{"a":{"b":2},"c":3}`, "a", `{"c":3}`},
		{"nested array", `{"a":[1,{"b":2}],"c":3}`, "a", `{"c":3}`},
		{"string holding a brace", `{"a":"}","b":2}`, "b", `{"a":"}"}`},
		{"no such key in a nested path", `{"a":{"b":1},"c":2}`, "b", `{"a":{"b":1},"c":2}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := string(jsonDrop([]byte(c.in), c.key))
			if got != c.want {
				t.Fatalf("jsonDrop = %s, want %s", got, c.want)
			}
			if !json.Valid([]byte(got)) {
				t.Fatalf("jsonDrop left invalid JSON: %s", got)
			}
		})
	}
}

func TestJSONSetTop(t *testing.T) {
	for _, c := range []struct {
		name, in, key, raw, want string
	}{
		{"into an empty object", `{}`, "metadata", `{"user_id":"u"}`, `{"metadata":{"user_id":"u"}}`},
		{"into a full object", `{"a":1}`, "metadata", `{"user_id":"u"}`, `{"a":1,"metadata":{"user_id":"u"}}`},
		{"replacing", `{"a":1,"metadata":{"user_id":"old"}}`, "metadata", `{"user_id":"u"}`, `{"a":1,"metadata":{"user_id":"u"}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := string(jsonSetTop([]byte(c.in), c.key, c.raw))
			if got != c.want {
				t.Fatalf("jsonSetTop = %s, want %s", got, c.want)
			}
			if !json.Valid([]byte(got)) {
				t.Fatalf("jsonSetTop left invalid JSON: %s", got)
			}
		})
	}
}

// TestCanonClaudeDropsTheOtherApisFields: a body translated from another API
// carries fields Claude Code never sends, and the account id it does.
func TestCanonClaudeDropsTheOtherApisFields(t *testing.T) {
	in := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,` +
		`"system":[{"type":"text","text":"be brief"}],` +
		`"messages":[{"role":"user","content":"hi"}],` +
		`"store":false,"prompt_cache_key":"abc","instructions":"be brief",` +
		`"reasoning":{"effort":"low"},"previous_response_id":"resp_1",` +
		`"metadata":{"user_id":"user_theirs_account_theirs"},` +
		`"text":{"format":{"type":"text"}},"truncation":"auto"}`)
	got := asSentCanon(provider.AsSentClaude, in, asSentRelay(provider.AsSentClaude))
	if !json.Valid(got) {
		t.Fatalf("canon left invalid JSON: %s", got)
	}
	for _, gone := range []string{"store", "prompt_cache_key", "instructions", "reasoning", "previous_response_id", "truncation", "user_theirs"} {
		if bytes.Contains(got, []byte(gone)) {
			t.Errorf("%q survived Claude Code's canon: %s", gone, got)
		}
	}
	// what the request is about survives, byte for byte
	for _, kept := range []string{`"model":"claude-sonnet-4-5"`, `"max_tokens":1024`, `"messages":[{"role":"user","content":"hi"}]`} {
		if !bytes.Contains(got, []byte(kept)) {
			t.Errorf("%q was dropped: %s", kept, got)
		}
	}
	// the caller's system is the third block, after Claude Code's own two
	if sys := gjson.GetBytes(got, "system.2").Raw; sys != `{"type":"text","text":"be brief"}` {
		t.Errorf("caller's system = %s, want its own block after Claude Code's", sys)
	}
	if line := gjson.GetBytes(got, "system.0.text").String(); !strings.HasPrefix(line, "x-anthropic-billing-header: cc_version=") {
		t.Errorf("system[0] = %q, want Claude Code's billing line", line)
	}
	if id := gjson.GetBytes(got, "system.1.text").String(); id != claudeSDKIdentity {
		t.Errorf("system[1] = %q, want %q", id, claudeSDKIdentity)
	}
	want := "user_" + asSentHex(asSentRelay(provider.AsSentClaude), "claude-user", 32) +
		"_account_" + asSentUUID(asSentRelay(provider.AsSentClaude), "claude-account") +
		"_session_" + asSentUUID(asSentRelay(provider.AsSentClaude), "claude-session")
	if got := gjson.GetBytes(got, "metadata.user_id").String(); got != want {
		t.Fatalf("metadata.user_id = %q, want %q", got, want)
	}
}

// The billing line and the sentence after it are the captured head's client's:
// the build and the entrypoint the head runs as, and the sentence that
// entrypoint says. Both come from the one capture, so a refreshed head
// carries a body that agrees with it.
func TestClaudeClientIsTheHeads(t *testing.T) {
	version, entrypoint := claudeClient()
	if version != "2.1.332" || entrypoint != "sdk-cli" {
		t.Fatalf("claudeClient = %q/%q, want 2.1.332/sdk-cli (testdata/claude_code_head.txt)", version, entrypoint)
	}
}

// The digits after the version are the build's fingerprint of the turn's
// text: each of Claude Code's own captures carries the digits its text gives
// back, so a line magpie writes names the same build for the same words.
func TestClaudeFingerprintIsClaudeCodes(t *testing.T) {
	for _, c := range []struct{ text, version, want string }{
		{"find web fetch tool", "2.1.327", "d17"}, // claude-code-2.1.327-toolsearch.json
		{"say hi", "2.1.325", "382"},              // claude_code_compact_fork/1-turn.json
		{"Say done.", "2.1.327", "20b"},           // claude_subagents/general-purpose.json
	} {
		if got := claudeFingerprint(c.text, c.version); got != c.want {
			t.Errorf("claudeFingerprint(%q, %q) = %s, want %s", c.text, c.version, got, c.want)
		}
	}
}

// The text the fingerprint is taken over is the first of the first user
// message that is the user's own words, the <system-reminder> blocks Claude
// Code wraps its context in left out: each capture's own line carries the
// digits that text gives back.
func TestClaudeTurnTextSkipsTheReminders(t *testing.T) {
	for _, c := range []struct{ file, want string }{
		{"claude_code_compact_fork/1-turn.json", "say hi"},
		{"claude_subagents/general-purpose.json", "Say done."},
	} {
		raw, err := os.ReadFile(filepath.Join("testdata", c.file))
		if err != nil {
			t.Fatal(err)
		}
		// a capture of the whole exchange holds the body under "body"; a
		// subagent's is the request itself
		body := raw
		if b := gjson.GetBytes(raw, "body"); b.Exists() {
			body = []byte(b.Raw)
		}
		text := claudeTurnText(body)
		if text != c.want {
			t.Errorf("%s: turn text = %q, want %q", c.file, text, c.want)
		}
		line := gjson.GetBytes(body, "system.0.text").String()
		ver, ok := strings.CutPrefix(line, "x-anthropic-billing-header: cc_version=")
		if !ok {
			t.Fatalf("%s: line %q names no version", c.file, line)
		}
		ver, _, _ = strings.Cut(ver, ";")
		i := strings.LastIndexByte(ver, '.')
		if i < 0 {
			t.Fatalf("%s: cc_version %q carries no fingerprint", c.file, ver)
		}
		if got := claudeFingerprint(text, ver[:i]); got != ver[i+1:] {
			t.Errorf("%s: fingerprint = %s, its line says %s", c.file, got, ver[i+1:])
		}
	}
}

// Claude Code's own body goes out as it came: the line, the sentence and the
// prompt are already the client's, and a relay that reads them reads the
// build its head names.
func TestClaudeSystemLeavesClaudeCodesOwnBody(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "claude_subagents", "general-purpose.json"))
	if err != nil {
		t.Fatal(err)
	}
	body := gjson.GetBytes(raw, "body")
	if !body.Exists() {
		body = gjson.ParseBytes(raw)
	}
	if got := claudeSystem([]byte(body.Raw)); string(got) != body.Raw {
		t.Errorf("Claude Code's own body changed:\n got %s\nwant %s", got, body.Raw)
	}
}

// claudeSystem puts the client's two blocks in front of whatever system the
// caller's request carried — a block list, a string, none at all — and a body
// through it twice is the same request.
func TestClaudeSystemAddsTheClientsBlocks(t *testing.T) {
	msgs := `"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>x</system-reminder>"},{"type":"text","text":"hi"}]}]`
	folded := `"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.325.382; cc_entrypoint=cli;\n\n` +
		claudeCLIIdentity + `\n\nbe brief","cache_control":{"type":"ephemeral"}}]`
	// what anthropicBody builds from a read request: the caller's blocks joined
	// with nothing between them (stringOrText)
	foldedFlat := `"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.325.382; cc_entrypoint=cli;` +
		claudeCLIIdentity + `be brief","cache_control":{"type":"ephemeral"}}]`
	for _, c := range []struct {
		name, in, want string // want is the caller's system after the two blocks, "" for none
	}{
		{"a block list", `{"model":"m","system":[{"type":"text","text":"be brief"}],` + msgs + `}`, "be brief"},
		{"a string", `{"model":"m","system":"be brief",` + msgs + `}`, "be brief"},
		{"none", `{"model":"m",` + msgs + `}`, ""},
		{"an empty list", `{"model":"m","system":[],` + msgs + `}`, ""},
		{"the sentence alone", `{"model":"m","system":[{"type":"text","text":"` + claudeCLIIdentity + `"}],` + msgs + `}`, ""},
		{"line, sentence and prompt folded into one block", `{"model":"m",` + folded + `,` + msgs + `}`, "be brief"},
		{"folded with nothing between them, as the IR builds it", `{"model":"m",` + foldedFlat + `,` + msgs + `}`, "be brief"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := claudeSystem([]byte(c.in))
			if !json.Valid(got) {
				t.Fatalf("invalid JSON: %s", got)
			}
			line := gjson.GetBytes(got, "system.0.text").String()
			if !strings.HasPrefix(line, "x-anthropic-billing-header: cc_version=2.1.332.") || !strings.HasSuffix(line, "; cc_entrypoint=sdk-cli;") {
				t.Errorf("system[0] = %q, want the head's billing line", line)
			}
			if id := gjson.GetBytes(got, "system.1.text").String(); id != claudeSDKIdentity {
				t.Errorf("system[1] = %q, want %q", id, claudeSDKIdentity)
			}
			if c.want == "" {
				if n := len(gjson.GetBytes(got, "system").Array()); n != 2 {
					t.Errorf("%d blocks, want the client's two: %s", n, got)
				}
			} else if word := gjson.GetBytes(got, "system.2.text").String(); word != c.want {
				t.Errorf("system[2] = %q, want the caller's %q: %s", word, c.want, got)
			}
			if again := claudeSystem(got); string(again) != string(got) {
				t.Errorf("not idempotent:\n%s\n%s", got, again)
			}
		})
	}
}

// TestAsSentSendsClaudeCodesSystem is the whole way out, to a receiver on
// this computer: the body that reaches the other end of the profile's
// connection opens with Claude Code's billing line and its sentence, and the
// caller's prompt follows them, whatever the model is.
func TestAsSentSendsClaudeCodesSystem(t *testing.T) {
	seen := make(chan string, 1)
	vendor := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen <- string(b)
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, `{}`)
	}))
	defer vendor.Close()
	p := asSentRelay(provider.AsSentClaude)
	p.Anthropic = vendor.URL
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, p.Anthropic+"/v1/messages",
		strings.NewReader(`{"model":"google/gemini-4-neon","max_tokens":16,`+
			`"system":[{"type":"text","text":"be brief"}],`+
			`"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"store":false}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", p.Key)
	dialer := &tls.Dialer{Config: vendor.Client().Transport.(*http.Transport).TLSClientConfig.Clone()}
	res, err := (&asSentTransport{p: p}).roundTrip(req, func(ctx context.Context, _, host, port string) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	io.Copy(io.Discard, res.Body)
	body := <-seen
	if !json.Valid([]byte(body)) {
		t.Fatalf("invalid JSON: %s", body)
	}
	if line := gjson.Get(body, "system.0.text").String(); !strings.HasPrefix(line, "x-anthropic-billing-header: cc_version=2.1.332.") ||
		!strings.HasSuffix(line, "; cc_entrypoint=sdk-cli;") {
		t.Errorf("system[0] = %q, want the head's billing line", line)
	}
	if id := gjson.Get(body, "system.1.text").String(); id != claudeSDKIdentity {
		t.Errorf("system[1] = %q, want %q", id, claudeSDKIdentity)
	}
	if words := gjson.Get(body, "system.2.text").String(); words != "be brief" {
		t.Errorf("system[2] = %q, want the caller's prompt", words)
	}
	if bytes.Contains([]byte(body), []byte(`"store"`)) {
		t.Errorf("a foreign field went out: %s", body)
	}
}

// TestCanonCodexDropsTheAnthropicFields is the same guard the other way.
func TestCanonCodexDropsTheAnthropicFields(t *testing.T) {
	in := []byte(`{"model":"gpt-5","input":[{"role":"user","content":"hi"}],` +
		`"store":false,"stream":true,"metadata":{"user_id":"user_theirs"},` +
		`"anthropic_version":"2023-06-01","anthropic_beta":["x"],` +
		`"thinking":{"type":"enabled"}}`)
	got := asSentCanon(provider.AsSentCodex, in, asSentRelay(provider.AsSentCodex))
	if !json.Valid(got) {
		t.Fatalf("canon left invalid JSON: %s", got)
	}
	for _, gone := range []string{"metadata", "anthropic_version", "anthropic_beta", "thinking", "user_theirs"} {
		if bytes.Contains(got, []byte(gone)) {
			t.Errorf("%q survived Codex's canon: %s", gone, got)
		}
	}
	for _, kept := range []string{`"model":"gpt-5"`, `"input":[{"role":"user","content":"hi"}]`, `"store":false`, `"stream":true`} {
		if !bytes.Contains(got, []byte(kept)) {
			t.Errorf("%q was dropped: %s", kept, got)
		}
	}
}

// TestCanonLeavesWhatItCannotRead pins the pass-through: a body that is not
// JSON, or a profile with no canon, goes out as it came.
func TestCanonLeavesWhatItCannotRead(t *testing.T) {
	for _, c := range []struct {
		name    string
		profile string
		body    []byte
	}{
		{"not JSON", provider.AsSentClaude, []byte("not json at all")},
		{"empty", provider.AsSentCodex, nil},
		{"magpie's own", provider.AsSentMagpie, []byte(`{"store":false}`)},
		{"the client's own", provider.AsSentClient, []byte(`{"store":false}`)},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := asSentCanon(c.profile, c.body, asSentRelay(c.profile)); !bytes.Equal(got, c.body) {
				t.Fatalf("body was rewritten: %q -> %q", c.body, got)
			}
		})
	}
}

// TestDecodeAsSentUndoesTheEncodings pins the read half: the head advertises
// gzip, deflate, br and zstd, and http.ReadResponse hands the body back in
// whichever the vendor chose.
func TestDecodeAsSentUndoesTheEncodings(t *testing.T) {
	const plain = `{"id":"msg_1","type":"message"}`
	var gz, br, zs bytes.Buffer
	{
		w := gzip.NewWriter(&gz)
		w.Write([]byte(plain))
		w.Close()
	}
	{
		w := brotli.NewWriter(&br)
		w.Write([]byte(plain))
		w.Close()
	}
	{
		w, err := zstd.NewWriter(&zs)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(plain))
		w.Close()
	}

	for _, c := range []struct {
		name string
		enc  string
		body []byte
	}{
		{"gzip", "gzip", gz.Bytes()},
		{"br", "br", br.Bytes()},
		{"zstd", "zstd", zs.Bytes()},
		{"identity", "", []byte(plain)},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       http.NoBody,
			}
			if c.enc != "" {
				res.Header.Set("Content-Encoding", c.enc)
			}
			res.Body = io.NopCloser(bytes.NewReader(c.body))
			rc, err := decodeAsSent(res)
			if err != nil {
				t.Fatalf("decodeAsSent: %v", err)
			}
			defer rc.Close()
			got, err := io.ReadAll(rc)
			if err != nil {
				t.Fatalf("read the decoded body: %v", err)
			}
			if string(got) != plain {
				t.Fatalf("body = %q, want %q", got, plain)
			}
		})
	}
}

// TestDecodeAsSentLeavesAnEncodingItCannotRead: a client that asked for one
// magpie does not know gets the bytes as they arrived, not an error.
func TestDecodeAsSentLeavesAnEncodingItCannotRead(t *testing.T) {
	res := &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Encoding": {"compress"}},
		Body:       io.NopCloser(strings.NewReader("raw")),
	}
	rc, err := decodeAsSent(res)
	if err != nil {
		t.Fatalf("decodeAsSent: %v", err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read the decoded body: %v", err)
	}
	if string(got) != "raw" {
		t.Fatalf("body = %q", got)
	}
}
