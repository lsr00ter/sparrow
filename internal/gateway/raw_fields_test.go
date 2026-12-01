package gateway

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/provider"
)

// The fields a reader does not model.

// TestUnreadFieldsSurviveTheSameAPI: a top-level member the reader never
// looked at comes back on the body built for that API, as it came.
func TestUnreadFieldsSurviveTheSameAPI(t *testing.T) {
	for _, c := range []struct {
		name  string
		proto provider.Protocol
		body  string
		kept  map[string]string
	}{
		{"chat", provider.Chat,
			`{"model":"m1","messages":[{"role":"user","content":"hi"}],"max_tokens":8,"x_vendor_flag":{"a":[1,2]},"x_probe":"on"}`,
			map[string]string{"x_vendor_flag.a.0": "1", "x_probe": "on"}},
		{"responses", provider.Responses,
			`{"model":"m1","input":[{"role":"user","content":"hi"}],"x_extension":{"deep":{"k":true}}}`,
			map[string]string{"x_extension.deep.k": "true"}},
		{"anthropic", provider.Anthropic,
			`{"model":"m1","max_tokens":8,"messages":[{"role":"user","content":"hi"}],"x_beta_param":7}`,
			map[string]string{"x_beta_param": "7"}},
		// the advised read, which parses an Anthropic body with the
		// client's cache marks, keeps them too
		{"anthropic with cache marks", provider.Anthropic,
			`{"model":"m1","max_tokens":8,"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}],"x_beta_param":7}`,
			map[string]string{"x_beta_param": "7"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			req, err := parseTranslated(c.proto, c.proto, []byte(c.body), false)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			out, err := buildFor(asSentRelay(provider.AsSentMagpie), c.proto, req, "m1")
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			if !json.Valid(out) {
				t.Fatalf("built body is not JSON: %s", out)
			}
			for path, want := range c.kept {
				if got := gjson.GetBytes(out, path).String(); got != want {
					t.Errorf("%s = %q, want %q:\n%s", path, got, want, out)
				}
			}
		})
	}
}

// TestUnreadFieldsStayOnTheirAPI: a member only Chat models has no meaning in
// an Anthropic body, and is not carried there.
func TestUnreadFieldsStayOnTheirAPI(t *testing.T) {
	body := `{"model":"m1","messages":[{"role":"user","content":"hi"}],"max_tokens":8,"x_vendor_flag":true}`
	req, err := parseTranslated(provider.Chat, provider.Anthropic, []byte(body), false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	out, err := buildFor(asSentRelay(provider.AsSentClaude), provider.Anthropic, req, "m1")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if bytes.Contains(out, []byte("x_vendor_flag")) {
		t.Fatalf("a Chat-only field was carried into an Anthropic body:\n%s", out)
	}
}

// TestUnreadFieldsDoNotOverrideTheBuild: the build is magpie's decision about
// every field it writes, even when the client sent another value, and the
// members it did not write go back in name order, so the same request builds
// the same bytes.
func TestUnreadFieldsDoNotOverrideTheBuild(t *testing.T) {
	r := &Request{
		rawAPI: provider.Chat,
		raw: map[string]json.RawMessage{
			"model": json.RawMessage(`"the-clients"`),
			"z_ext": json.RawMessage(`1`),
			"a_ext": json.RawMessage(`2`),
		},
	}
	built := keepUnreadFields(r, provider.Chat, []byte(`{"model":"the-routes"}`))
	want := `{"model":"the-routes","a_ext":2,"z_ext":1}`
	if string(built) != want {
		t.Fatalf("body = %s, want %s", built, want)
	}
	if again := keepUnreadFields(r, provider.Chat, []byte(`{"model":"the-routes"}`)); !bytes.Equal(again, built) {
		t.Fatalf("two builds of one request differ: %s and %s", built, again)
	}
}

// TestKeepRawFieldsReadsOnlyUnmodeledKeys pins what is kept at all: the keys
// a reader names are the build's, and a body that is not a JSON object keeps
// nothing.
func TestKeepRawFieldsReadsOnlyUnmodeledKeys(t *testing.T) {
	r := &Request{}
	keepRawFields(r, provider.Chat, []byte(`{"model":"m1","x_new":1,"messages":[]}`))
	if len(r.raw) != 1 || string(r.raw["x_new"]) != "1" {
		t.Fatalf("raw = %v, want only x_new", r.raw)
	}
	if r.rawAPI != provider.Chat {
		t.Fatalf("rawAPI = %q", r.rawAPI)
	}
	for _, c := range []struct {
		name  string
		proto provider.Protocol
		body  string
	}{
		{"not JSON", provider.Chat, "nope"},
		{"an array", provider.Chat, `[1,2]`},
		{"nothing unmodeled", provider.Chat, `{"model":"m1"}`},
		{"no reader", provider.Protocol("nonesuch"), `{"x":1}`},
	} {
		r := &Request{}
		keepRawFields(r, c.proto, []byte(c.body))
		if r.raw != nil {
			t.Errorf("%s: kept %v", c.name, r.raw)
		}
	}
}
