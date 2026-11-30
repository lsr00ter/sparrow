package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// bareAsk asks for model by that id, as MOMO's client did, and says
// which provider the reply named and what it said.
func bareAsk(t *testing.T, s *Server, model, say string) (code int, from, body string) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"`+model+`","messages":[{"role":"user","content":"`+say+`"}]}`))
	s.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Header().Get(providerHeader), rec.Body.String()
}

// A bare model id two providers serve (MOMO on Discord: glm-5.3 under
// opencode-go and a6api) goes to neither of them, found groups on or off:
// magpie routes by the model the client names, and the bare id names more
// than one. Each spelling of it — the vendors' own, another's case, a
// slug — is refused with the provider/model ids to ask for instead. Named
// by its provider, it goes.
func TestBareModelOnTwoProvidersRefused(t *testing.T) {
	for _, auto := range []bool{true, false} {
		t.Run(map[bool]string{true: "found groups", false: "no found groups"}[auto], func(t *testing.T) {
			fresh(t)
			provider.SetAutoGroups(auto)
			t.Cleanup(func() { provider.SetAutoGroups(true) })
			goUp, a6 := &keyed{fail: map[string]int{}}, &keyed{fail: map[string]int{}}
			serveOn(t, "opencode-go", "kg", []string{"glm-5.3"}, goUp)
			serveOn(t, "a6api", "ka", []string{"glm-5.3"}, a6)
			s := New()
			for _, id := range []string{"glm-5.3", "GLM-5.3", "glm-5-3"} {
				code, _, body := bareAsk(t, s, id, "a")
				if code != http.StatusBadRequest || !strings.Contains(body, "opencode-go/glm-5.3") || !strings.Contains(body, "a6api/glm-5.3") {
					t.Fatalf("%s: %d %s", id, code, body)
				}
			}
			if len(goUp.tried) != 0 || len(a6.tried) != 0 {
				t.Fatalf("a provider was asked anyway: %v %v", goUp.tried, a6.tried)
			}
			if code, from, body := bareAsk(t, s, "a6api/glm-5.3", "b"); code != http.StatusOK || from != "a6api" || !strings.Contains(body, "from ka") {
				t.Fatalf("named: %d %q %s", code, from, body)
			}
		})
	}
}
