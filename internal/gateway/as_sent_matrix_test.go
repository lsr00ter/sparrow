package gateway

import (
	"bytes"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/provider"
)

// One route, one wire.
//
// A wire profile belongs to a route (provider.AsSent): the API a client spoke
// decides how its request is read and how the reply is written back, and
// nothing else. These are one turn in each of the APIs magpie accepts — Chat,
// which FlowDown and the OpenAI-compatible clients speak; Responses, which
// Codex does; Messages, which Claude Code does — and on a profiled route all
// three build one body, on the route's API, carrying the route's identity.

var asSentTurn = map[provider.Protocol]string{
	provider.Chat: `{"model":"m1","messages":[{"role":"user","content":"hi"}],"max_tokens":16,"temperature":0.2,"stream":false,` +
		`"tools":[{"type":"function","function":{"name":"get_time","description":"the time","parameters":{"type":"object","properties":{"tz":{"type":"string"}},"required":["tz"]}}}]}`,
	provider.Responses: `{"model":"m1","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"max_output_tokens":16,"temperature":0.2,"stream":false,` +
		`"tools":[{"type":"function","name":"get_time","description":"the time","parameters":{"type":"object","properties":{"tz":{"type":"string"}},"required":["tz"]}}]}`,
	provider.Anthropic: `{"model":"m1","max_tokens":16,"temperature":0.2,"stream":false,"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],` +
		`"tools":[{"name":"get_time","description":"the time","input_schema":{"type":"object","properties":{"tz":{"type":"string"}},"required":["tz"]}}]}`,
}

func TestEveryClientAPIBuildsTheRoutesBody(t *testing.T) {
	for _, profile := range []string{provider.AsSentClaude, provider.AsSentCodex} {
		p := asSentRelay(profile)
		to := provider.AsSentProtocol(profile)
		var want []byte
		var first provider.Protocol
		for _, from := range []provider.Protocol{provider.Chat, provider.Responses, provider.Anthropic} {
			req, err := parseTranslated(from, to, []byte(asSentTurn[from]), false)
			if err != nil {
				t.Fatalf("%s: parse as %s: %v", profile, from, err)
			}
			body, err := buildFor(p, to, req, "m1")
			if err != nil {
				t.Fatalf("%s: build %s: %v", profile, to, err)
			}
			body = asSentCanon(profile, body, p)
			if want == nil {
				want, first = body, from
				continue
			}
			if !bytes.Equal(body, want) {
				t.Errorf("a %s client's turn built a different %s body than a %s client's:\n%s\n%s", from, to, first, body, want)
			}
		}

		// the body is the route's API, whichever API the client spoke
		switch to {
		case provider.Responses:
			if !gjson.GetBytes(want, "input").Exists() || gjson.GetBytes(want, "messages").Exists() {
				t.Errorf("a Responses route built a body that is not Responses':\n%s", want)
			}
		case provider.Anthropic:
			if !gjson.GetBytes(want, "messages").Exists() || gjson.GetBytes(want, "input").Exists() {
				t.Errorf("a Messages route built a body that is not Messages':\n%s", want)
			}
			if got := gjson.GetBytes(want, "metadata.user_id").String(); got == "" {
				t.Errorf("a Claude Code route built a body with no session identity:\n%s", want)
			}
		}
		if got := gjson.GetBytes(want, "model").String(); got != "m1" {
			t.Errorf("%s route: model = %q, want m1", to, got)
		}
	}
}

// TestCanonIsIdempotent: a body the profile's client would write, canon'd
// again, is the same body — the transport canon's every request, and a retry
// canon's the build again.
func TestCanonIsIdempotent(t *testing.T) {
	for _, c := range []struct {
		profile string
		body    string
	}{
		{provider.AsSentClaude, `{"model":"m1","max_tokens":8,"messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"user_theirs"}}`},
		{provider.AsSentCodex, `{"model":"m1","input":[{"role":"user","content":"hi"}],"store":false}`},
	} {
		p := asSentRelay(c.profile)
		once := asSentCanon(c.profile, []byte(c.body), p)
		twice := asSentCanon(c.profile, once, p)
		if !bytes.Equal(once, twice) {
			t.Errorf("%s: canon is not idempotent:\n%s\n%s", c.profile, once, twice)
		}
	}
}
