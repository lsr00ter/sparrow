package gateway

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

func TestAsSentFailedDialRecordsAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := asSentRelay(provider.AsSentClaude)
	p.Anthropic = "https://127.0.0.1:1"
	log := &headerLog{}
	req, err := http.NewRequestWithContext(context.WithValue(ctx, headerLogKey{}, log), http.MethodPost,
		p.Anthropic+"/v1/messages", strings.NewReader(`{"model":"m1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&asSentTransport{p: p}).RoundTrip(req); err == nil {
		t.Fatal("a canceled dial succeeded")
	}
	h := (Call{headers: log}).Headers()
	if len(h.Upstream) != 1 || h.Upstream[0].Error == "" || h.Upstream[0].URL != p.Anthropic+"/v1/messages?beta=true" {
		t.Fatalf("want one profiled attempt with its actual destination and dial error, got %+v", h.Upstream)
	}
}

func TestAsSentRecordsWhatTheHTTPSReceiverSaw(t *testing.T) {
	type received struct {
		method, uri, host, body string
		headers                 http.Header
	}
	seen := make(chan received, 1)
	vendor := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		seen <- received{r.Method, r.RequestURI, r.Host, string(b), r.Header.Clone()}
		w.Header().Set("X-Request-Id", "test-upstream-request")
		w.Header().Set("Set-Cookie", "secret=opaque-response-cookie")
		w.WriteHeader(http.StatusUnprocessableEntity)
		io.WriteString(w, `{"error":"local fixture"}`)
	}))
	defer vendor.Close()

	p := asSentRelay(provider.AsSentClaude)
	p.Anthropic = vendor.URL
	log := &headerLog{content: true}
	ctx := context.WithValue(t.Context(), headerLogKey{}, log)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.Anthropic+"/v1/messages",
		strings.NewReader(`{"model":"m1","messages":[{"role":"user","content":"fixture"}],"store":false,"api_key":"opaque-request-secret"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("User-Agent", "fixture-client")
	req.Header.Set("X-Api-Key", "opaque-provider-key")
	dialer := &tls.Dialer{Config: vendor.Client().Transport.(*http.Transport).TLSClientConfig.Clone()}
	res, err := (&asSentTransport{p: p}).roundTrip(req, func(ctx context.Context, _, host, port string) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if b, err := io.ReadAll(res.Body); err != nil || string(b) != `{"error":"local fixture"}` {
		t.Fatalf("reply = %q, %v", b, err)
	}
	got := <-seen
	c := Call{headers: log}
	h := c.Traffic()
	if len(h.Upstream) != 1 {
		t.Fatalf("wanted one attempt, got %+v", h.Upstream)
	}
	u := h.Upstream[0]
	sent, replied := http.Header(u.Request), http.Header(u.Response)
	if u.Method != got.method || u.URL != vendor.URL+got.uri || sent.Get("Host") != got.host ||
		sent.Get("User-Agent") != got.headers.Get("User-Agent") || sent.Get("User-Agent") == req.UserAgent() ||
		sent.Get("Content-Length") != strconv.Itoa(len(got.body)) {
		t.Errorf("upstream request does not match the receiver: %+v", u)
	}
	if sent.Get("X-Api-Key") != "[REDACTED]" || replied.Get("Set-Cookie") != "[REDACTED]" {
		t.Errorf("credential headers weren't masked: %v %v", sent, replied)
	}
	if want := strings.Replace(got.body, "opaque-request-secret", "[REDACTED]", 1); u.RequestBody != want || strings.Contains(u.RequestBody, `"store"`) {
		t.Errorf("body doesn't match the final JSON with secrets removed: got %s want %s", u.RequestBody, want)
	}
	if u.Status != 422 || replied.Get("X-Request-Id") != "test-upstream-request" {
		t.Errorf("response belongs to the same attempt: %+v", u)
	}
	if c.Headers().Upstream[0].RequestBody != "" {
		t.Error("headers-only archive view includes a body preview")
	}
}
