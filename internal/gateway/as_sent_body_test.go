package gateway

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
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
	for _, kept := range []string{`"model":"claude-sonnet-4-5"`, `"max_tokens":1024`, `"system":[{"type":"text","text":"be brief"}]`, `"messages":[{"role":"user","content":"hi"}]`} {
		if !bytes.Contains(got, []byte(kept)) {
			t.Errorf("%q was dropped: %s", kept, got)
		}
	}
	want := "user_" + asSentHex(asSentRelay(provider.AsSentClaude), "claude-user", 32) +
		"_account_" + asSentUUID(asSentRelay(provider.AsSentClaude), "claude-account") +
		"_session_" + asSentUUID(asSentRelay(provider.AsSentClaude), "claude-session")
	if got := gjson.GetBytes(got, "metadata.user_id").String(); got != want {
		t.Fatalf("metadata.user_id = %q, want %q", got, want)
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
