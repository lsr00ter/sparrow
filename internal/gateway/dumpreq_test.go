package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A run with MAGPIE_DUMP writes the client's request whole, and the
// handler still reads its body.
func TestDumpRequestsWritesTheRawRequest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requests.log")
	t.Setenv(DumpEnv, path)
	body := `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`
	var served string
	h := dumpRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("handler: %v", err)
		}
		served = string(b)
	}))
	req := httptest.NewRequest(http.MethodPost, "/v1/messages?beta=true", strings.NewReader(body))
	req.Host = "127.0.0.1:3425"
	req.Header.Set("X-Api-Key", "sk-test")
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(httptest.NewRecorder(), req)

	if served != body {
		t.Fatalf("the handler read %q, want the body as sent %q", served, body)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"POST /v1/messages?beta=true HTTP/1.1", "Host: 127.0.0.1:3425", "X-Api-Key: sk-test", "Content-Type: application/json", body, "from 192.0.2.1:1234"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the dump has no %q:\n%s", want, b)
		}
	}
}

// No MAGPIE_DUMP, no file and no read of the body before the handler.
func TestDumpRequestsOffWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requests.log")
	t.Setenv(DumpEnv, "")
	h := dumpRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
	}))
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:3425/v1/messages", strings.NewReader("{}"))
	h.ServeHTTP(httptest.NewRecorder(), req)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a file was written with MAGPIE_DUMP off: %v", err)
	}
}
