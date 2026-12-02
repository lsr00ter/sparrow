package useragent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDefaultNamesHermesAgent(t *testing.T) {
	want := "hermes-agent/" + Version + " (cli; " + OS() + ")"
	if got := Default(); got != want {
		t.Fatalf("Default() = %q, want %q", got, want)
	}
	if !strings.HasPrefix(Default(), "hermes-agent/") || strings.Contains(strings.ToLower(Default()), "magpie") {
		t.Fatalf("Default() isn't Hermes Agent's: %q", Default())
	}
}

func TestStampFillsOnlyWhatTheCallerLeftOut(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "https://example.com/models", nil)
	Stamp(req)
	if got := req.Header.Get("User-Agent"); got != Default() {
		t.Errorf("User-Agent = %q, want %q", got, Default())
	}
	if got := req.Header.Get("Accept"); got != "*/*" {
		t.Errorf("Accept = %q, want */*", got)
	}
	req.Header.Set("User-Agent", "a vendor's own client")
	req.Header.Set("Accept", "application/json")
	Stamp(req)
	if got := req.Header.Get("User-Agent"); got != "a vendor's own client" {
		t.Errorf("User-Agent overwritten: %q", got)
	}
	if got := req.Header.Get("Accept"); got != "application/json" {
		t.Errorf("Accept overwritten: %q", got)
	}
}
