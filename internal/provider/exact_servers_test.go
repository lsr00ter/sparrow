package provider

import (
	"slices"
	"testing"

	"github.com/yetone/magpie/internal/catalog"
)

// A bare model id several providers serve is not routed to the first of
// them: ExactServers names each provider/model that serves it, so the
// gateway can refuse it and say which. An id magpie wrote itself
// (provider/model), a group's id, and a bare id one provider serves have
// nothing to choose and answer nil.
func TestExactServers(t *testing.T) {
	azureHome(t)
	add := func(id string, models ...string) {
		t.Helper()
		p := Provider{ID: id, Name: id, Key: "sk-x", Chat: "https://" + id + ".example.invalid/v1"}
		if err := Save(p); err != nil {
			t.Fatal(err)
		}
		var ms []catalog.Model
		for _, m := range models {
			ms = append(ms, catalog.Model{ID: m})
		}
		if err := catalog.SaveLive(id, p.Chat, ms); err != nil {
			t.Fatal(err)
		}
	}
	add("alpha", "glm-5.3", "solo")
	add("beta", "glm-5.3", "z-ai/glm-5.3")
	add("gamma", "z-ai/glm-5.3")
	if got := ExactServers("glm-5.3"); !slices.Equal(got, []string{"alpha/glm-5.3", "beta/glm-5.3"}) {
		t.Errorf("glm-5.3: %v", got)
	}
	// a vendor's own id may hold a slash: "z-ai" is no provider here, so it
	// spreads as a bare id does rather than resolving through a prefix
	if got := ExactServers("z-ai/glm-5.3"); !slices.Equal(got, []string{"beta/z-ai/glm-5.3", "gamma/z-ai/glm-5.3"}) {
		t.Errorf("z-ai/glm-5.3: %v", got)
	}
	// one provider serves it: nothing to choose
	if got := ExactServers("solo"); got != nil {
		t.Errorf("solo: %v", got)
	}
	// an id magpie wrote itself already names its provider
	if got := ExactServers("alpha/glm-5.3"); got != nil {
		t.Errorf("alpha/glm-5.3: %v", got)
	}
	// a group is resolved by the group, never refused as a spread
	if got := ExactServers("group/mine"); got != nil {
		t.Errorf("group/mine: %v", got)
	}
	// Claude Code's 1M mark is read off, as Resolve reads it
	if got := ExactServers(" glm-5.3[1m] "); !slices.Equal(got, []string{"alpha/glm-5.3", "beta/glm-5.3"}) {
		t.Errorf("glm-5.3[1m]: %v", got)
	}
}
