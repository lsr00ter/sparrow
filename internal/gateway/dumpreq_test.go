package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

// A capture writes the client's request whole, the handler still reads its
// body, and taking the file leaves a fresh one for the next capture.
func TestDumpRequestsCapturesTheRawRequest(t *testing.T) {
	old := settings.Load()
	dump.close()
	path := DumpFile()
	t.Cleanup(func() {
		dump.close()
		if err := settings.Save(old); err != nil {
			t.Error(err)
		}
		os.Remove(path)
	})
	s := old
	s.DumpRequests = true
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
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
			t.Errorf("the capture has no %q:\n%s", want, b)
		}
	}
	if got := DumpSize(); got != int64(len(b)) {
		t.Errorf("DumpSize = %d, want %d", got, len(b))
	}

	taken, size, err := TakeDump()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(taken) })
	got, err := os.ReadFile(taken)
	if err != nil || size != int64(len(got)) || string(got) != string(b) {
		t.Fatalf("the taken file is %q (%d bytes, %d reported), want the capture: %v", got, len(got), size, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the capture's path still holds a file after the take: %v", err)
	}
	// the next capture starts another file: the taken one is not rewritten
	req = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("{}"))
	h.ServeHTTP(httptest.NewRecorder(), req)
	fresh, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(fresh), body) {
		t.Fatalf("a new capture carried the taken request over:\n%s", fresh)
	}
}

// With the setting off, nothing is written, and the body is left for the
// handler alone.
func TestDumpRequestsOffWritesNothing(t *testing.T) {
	old := settings.Load()
	dump.close()
	path := DumpFile()
	t.Cleanup(func() {
		dump.close()
		if err := settings.Save(old); err != nil {
			t.Error(err)
		}
		os.Remove(path)
	})
	s := old
	s.DumpRequests = false
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
	os.Remove(path)
	h := dumpRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
	}))
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:3425/v1/messages", strings.NewReader("{}"))
	h.ServeHTTP(httptest.NewRecorder(), req)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a file was written with the capture off: %v", err)
	}
	if _, _, err := TakeDump(); err == nil {
		t.Fatal("TakeDump found a capture with the setting off")
	}
}
