//go:build capture

package gateway

// A one-off capture of the real Claude Code client's wire, run by hand:
//
//	go test -tags capture -run TestCaptureClaudeHello ./internal/gateway
//
// It listens on 127.0.0.1 only, records the ClientHello and the request
// head, answers 400 and closes. It never dials out: the client's whole
// view of the world is this listener, so no request reaches a vendor and
// no account is touched. The client runs on a throwaway config dir with a
// dummy key, so the device id and session in what it sends are not the
// machine's own.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// captureDummyKey is the key the client is given: it goes to this
// listener and nowhere else.
const captureDummyKey = "sk-ant-api03-capture0000000000000000000000000000000000000000000000000000000000000000-AAAAAA"

type wireCapture struct {
	mu    sync.Mutex
	hello []byte
	head  []byte
	heads [][]byte
	body  []byte
	notes []string
}

// allHeads is every request head seen, in the order they arrived: a client
// that probes first and asks second sends more than one.
func (c *wireCapture) allHeads() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]byte(nil), c.heads...)
}

// firstPost is the first head that carries a body, which is the request
// worth capturing: a probe like GET /v1/models says little about the wire.
func (c *wireCapture) firstPost() []byte {
	for _, h := range c.allHeads() {
		if bytes.HasPrefix(h, []byte("POST ")) {
			return h
		}
	}
	return nil
}

func (c *wireCapture) got() (hello, head []byte, notes []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hello, c.head, c.notes
}

// waitHead waits for the recording goroutine to reach the head, so a
// caller does not read the capture before it is written.
func (c *wireCapture) waitHead(d time.Duration) (hello, head []byte, notes []string) {
	deadline := time.Now().Add(d)
	for {
		hello, head, notes = c.got()
		if len(head) > 0 || time.Now().After(deadline) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// gotBody waits for the request body the client sends after its head.
func (c *wireCapture) gotBody(d time.Duration) []byte {
	deadline := time.Now().Add(d)
	for {
		c.mu.Lock()
		body := c.body
		c.mu.Unlock()
		if len(body) > 0 || time.Now().After(deadline) {
			return body
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// contentLength reads the head's Content-Length, or 0 when there is none.
func contentLength(head []byte) int {
	for _, line := range strings.Split(string(head), "\r\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "content-length") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0
		}
		return n
	}
	return 0
}

func (c *wireCapture) note(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.notes = append(c.notes, fmt.Sprintf(format, args...))
}

func (c *wireCapture) serve(ln net.Listener, cfg *tls.Config) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go c.handle(conn, cfg)
	}
}

func (c *wireCapture) handle(conn net.Conn, cfg *tls.Config) {
	defer conn.Close()
	c.note("accept %s", conn.RemoteAddr())
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	hello, err := readClientHello(conn)
	if err != nil {
		c.note("hello: %v", err)
		return
	}
	c.mu.Lock()
	if c.hello == nil {
		c.hello = hello
	}
	c.mu.Unlock()
	tc := tls.Server(&prefixConn{Conn: conn, pre: hello}, cfg)
	if err := tc.Handshake(); err != nil {
		c.note("handshake: %v", err)
		return
	}
	c.note("handshake ok, alpn %q, sni %q", tc.ConnectionState().NegotiatedProtocol, tc.ConnectionState().ServerName)
	br := bufio.NewReader(tc)
	head, err := readHead(br)
	if err != nil {
		c.note("head: %v", err)
		return
	}
	c.mu.Lock()
	c.heads = append(c.heads, head)
	if c.head == nil {
		c.head = head
	}
	c.mu.Unlock()
	var body []byte
	if n := contentLength(head); n > 0 && n <= 16<<20 {
		body = make([]byte, n)
		if _, err := io.ReadFull(br, body); err != nil {
			c.note("body: %v", err)
			return
		}
		c.mu.Lock()
		c.body = body
		c.mu.Unlock()
	}
	reply := `{"type":"error","error":{"type":"invalid_request_error","message":"captured"}}`
	fmt.Fprintf(tc, "HTTP/1.1 400 Bad Request\r\ncontent-type: application/json\r\ncontent-length: %d\r\nconnection: close\r\n\r\n%s", len(reply), reply)
}

// readClientHello takes the first TLS record, which is the ClientHello,
// off conn and leaves the rest of the handshake in the socket for
// crypto/tls to read.
func readClientHello(conn net.Conn) ([]byte, error) {
	hdr := make([]byte, 5)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		return nil, err
	}
	if hdr[0] != 0x16 {
		return nil, fmt.Errorf("first record is %#x, not a handshake", hdr[0])
	}
	n := int(hdr[3])<<8 | int(hdr[4])
	if n <= 0 || n > 1<<16 {
		return nil, fmt.Errorf("record length %d", n)
	}
	buf := make([]byte, 5+n)
	copy(buf, hdr)
	if _, err := io.ReadFull(conn, buf[5:]); err != nil {
		return nil, err
	}
	return buf, nil
}

// prefixConn replays bytes already taken off a conn, then reads the rest
// from it: the ClientHello has to reach crypto/tls after being recorded.
type prefixConn struct {
	net.Conn
	pre []byte
}

func (c *prefixConn) Read(p []byte) (int, error) {
	if len(c.pre) > 0 {
		n := copy(p, c.pre)
		c.pre = c.pre[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

// describeHello walks a ClientHello's extensions and names the ones that
// decide a handshake: versions, groups, key shares, ALPN, and ECH.
func describeHello(hello []byte) string {
	if len(hello) < 9+4+2+32+1 {
		return "too short"
	}
	b := hello[9:] // past the record and handshake headers
	skip := func(n int) bool {
		if len(b) < n {
			return false
		}
		b = b[n:]
		return true
	}
	// version(2) random(32) session_id(1+n) ciphers(2+n) compression(1+n)
	if !skip(2+32) || len(b) < 1 || !skip(1+int(b[0])) || len(b) < 2 {
		return "malformed"
	}
	if !skip(2+int(b[0])<<8+int(b[1])) || len(b) < 1 || !skip(1+int(b[0])) || len(b) < 2 {
		return "malformed"
	}
	extLen := int(b[0])<<8 | int(b[1])
	if !skip(2) {
		return "malformed"
	}
	if extLen > len(b) {
		extLen = len(b)
	}
	b = b[:extLen]
	var ids []string
	var facts []string
	for len(b) >= 4 {
		id := int(b[0])<<8 | int(b[1])
		n := int(b[2])<<8 | int(b[3])
		b = b[4:]
		if n > len(b) {
			break
		}
		body := b[:n]
		b = b[n:]
		ids = append(ids, fmt.Sprintf("%#04x", id))
		switch id {
		case 0x0010: // ALPN
			if len(body) >= 2 && len(body) >= 2+int(body[0]) {
				var names []string
				for p := body[2:]; len(p) >= 1 && len(p) >= 1+int(p[0]); p = p[1+int(p[0]):] {
					names = append(names, string(p[1:1+int(p[0])]))
				}
				facts = append(facts, "alpn="+strings.Join(names, ","))
			}
		case 0x002b: // supported_versions
			var vs []string
			for p := body[1:]; len(p) >= 2; p = p[2:] {
				vs = append(vs, fmt.Sprintf("%#04x", int(p[0])<<8|int(p[1])))
			}
			facts = append(facts, "versions="+strings.Join(vs, ","))
		case 0x000a: // supported_groups
			var gs []string
			for p := body[2:]; len(p) >= 2; p = p[2:] {
				gs = append(gs, fmt.Sprintf("%#04x", int(p[0])<<8|int(p[1])))
			}
			facts = append(facts, "groups="+strings.Join(gs, ","))
		case 0x0033: // key_share
			var ks []string
			for p := body[2:]; len(p) >= 4; {
				g := int(p[0])<<8 | int(p[1])
				l := int(p[2])<<8 | int(p[3])
				ks = append(ks, fmt.Sprintf("%#04x", g))
				if 4+l > len(p) {
					break
				}
				p = p[4+l:]
			}
			facts = append(facts, "keyshares="+strings.Join(ks, ","))
		case 0xfe0d:
			facts = append(facts, "ech=yes")
		}
	}
	return strings.Join(facts, " ") + "\nextensions: " + strings.Join(ids, " ")
}

func readHead(br *bufio.Reader) ([]byte, error) {
	var out []byte
	for len(out) < 64<<10 {
		line, err := br.ReadBytes('\n')
		out = append(out, line...)
		if err != nil {
			return out, err
		}
		if bytes.HasSuffix(out, []byte("\r\n\r\n")) {
			return out, nil
		}
	}
	return out, errors.New("head over 64 KiB")
}

// captureCert makes a throwaway CA and a leaf for 127.0.0.1 under it, and
// returns the leaf with the CA's PEM. The client is told to trust that CA
// (NODE_EXTRA_CA_CERTS), which is more reliable than asking it to skip
// verification.
func captureCert(t *testing.T) (tls.Certificate, []byte) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "magpie capture CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	return tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: key}, caPEM
}

// captureEnv is the client's environment: the ambient one with every
// ANTHROPIC_, CLAUDE_ and telemetry switch dropped, then the listener's
// own. A key or sign-in inherited from the shell must not be what it
// authenticates with.
func captureEnv(base, configDir, caFile string) []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(k, "ANTHROPIC_"),
			strings.HasPrefix(k, "CLAUDE_"),
			k == "NODE_TLS_REJECT_UNAUTHORIZED",
			k == "NODE_EXTRA_CA_CERTS",
			k == "DISABLE_TELEMETRY",
			k == "DISABLE_ERROR_REPORTING",
			k == "DISABLE_AUTOUPDATER":
			continue
		}
		out = append(out, kv)
	}
	return append(out,
		"ANTHROPIC_BASE_URL="+base,
		"ANTHROPIC_API_KEY="+captureDummyKey,
		"CLAUDE_CONFIG_DIR="+configDir,
		"NODE_TLS_REJECT_UNAUTHORIZED=0",
		"NODE_EXTRA_CA_CERTS="+caFile,
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
		"DISABLE_TELEMETRY=1",
		"DISABLE_ERROR_REPORTING=1",
		"DISABLE_AUTOUPDATER=1",
		"NO_COLOR=1",
	)
}

// redactCapture fails rather than write a head carrying anything but the
// dummy key: the fixture is committed.
func redactCapture(t *testing.T, head []byte, key string) []byte {
	t.Helper()
	lines := strings.Split(string(head), "\r\n")
	for i, line := range lines {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "authorization", "x-api-key":
			if !strings.Contains(v, key) {
				t.Fatalf("%s carries something other than the dummy key", k)
			}
			lines[i] = strings.Replace(line, key, "<key>", 1)
		case "cookie":
			t.Fatalf("the client sent a cookie")
		}
	}
	return []byte(strings.Join(lines, "\r\n"))
}

// TestCaptureListenerSelfCheck is the listener against crypto/tls: it
// proves the head recorder before any real client is involved.
func TestCaptureListenerSelfCheck(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cert, caPEM := captureCert(t)
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}
	c := &wireCapture{}
	go c.serve(ln, cfg)

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("CA PEM did not parse")
	}
	cc, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", NextProtos: []string{"http/1.1"}})
	if err != nil {
		hello, _, notes := c.got()
		t.Fatalf("dial: %v (hello %d bytes; notes %v)", err, len(hello), notes)
	}
	fmt.Fprintf(cc, "GET /control HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")
	cc.Close()
	hello, head, notes := c.waitHead(5 * time.Second)
	if len(head) == 0 {
		t.Fatalf("no head captured (hello %d bytes; notes %v)", len(hello), notes)
	}
	t.Logf("control head:\n%s", head)
}

func TestCaptureClaudeHello(t *testing.T) {
	bin := os.Getenv("CLAUDE_BIN")
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("claude.orig"); err != nil {
			t.Skip("set CLAUDE_BIN to the Claude Code binary to capture from")
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cert, caPEM := captureCert(t)
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}
	c := &wireCapture{}
	go c.serve(ln, cfg)

	// A control request from crypto/tls first: if the listener answers it,
	// a stall in the real client's handshake is the client's own.
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("CA PEM did not parse")
	}
	cc, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", NextProtos: []string{"http/1.1"}})
	if err != nil {
		t.Fatalf("control dial: %v", err)
	}
	fmt.Fprintf(cc, "GET /control HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")
	cc.Close()
	if _, h, _ := c.waitHead(5 * time.Second); len(h) == 0 {
		t.Fatal("the listener did not capture the control request")
	}
	c.mu.Lock()
	c.hello, c.head, c.notes = nil, nil, nil
	c.mu.Unlock()

	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-p", "hi")
	cmd.Dir = dir
	cmd.Env = captureEnv("https://"+ln.Addr().String(), filepath.Join(dir, "config"), caFile)
	var stderr, stdout bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = &stdout
	runErr := cmd.Run()

	hello, head, notes := c.waitHead(5 * time.Second)
	for _, n := range notes {
		t.Log(n)
	}
	if len(hello) == 0 {
		t.Fatalf("no ClientHello; client said: %v\nstderr:\n%s\nstdout:\n%s", runErr, stderr.String(), stdout.String())
	}
	if err := os.MkdirAll("testdata", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("testdata/claude_code_hello.bin", hello, 0o644); err != nil {
		t.Fatal(err)
	}
	if len(hello) > 9 {
		hsLen := int(hello[6])<<16 | int(hello[7])<<8 | int(hello[8])
		t.Logf("hello %d bytes: record body %d, handshake type %#x, handshake length %d", len(hello), len(hello)-5, hello[5], hsLen)
		t.Logf("hello: %s", describeHello(hello))
	}
	if len(head) == 0 {
		t.Fatalf("no request head; client said: %v\nstderr:\n%s\nstdout:\n%s", runErr, stderr.String(), stdout.String())
	}
	head = redactCapture(t, head, captureDummyKey)
	if err := os.WriteFile("testdata/claude_code_head.txt", head, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d-byte hello and %d-byte head", len(hello), len(head))
	t.Logf("head:\n%s", head)

	// The body is the machine's own prompt and goes to a temp file, never
	// to testdata: only the metadata shape is of interest here.
	body := c.gotBody(5 * time.Second)
	bodyFile := filepath.Join(os.TempDir(), "magpie-capture-body.json")
	if err := os.WriteFile(bodyFile, body, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("body %d bytes at %s", len(body), bodyFile)
	if i := bytes.Index(body, []byte(`"metadata"`)); i >= 0 && i+200 < len(body) {
		t.Logf("metadata: %s", body[i:i+200])
	}
}

// captureDummyCodexKey is the key Codex is given: like the Claude one, it
// goes to this listener and nowhere else.
const captureDummyCodexKey = "sk-capture0000000000000000000000000000000000000000000000"

// codexCaptureEnv is Codex's environment: the ambient one with every
// OPENAI_, CODEX_, ANTHROPIC_ and CLAUDE_ switch dropped, the proxies too,
// then a home of its own, the listener's CA and the dummy key. A sign-in or
// key inherited from the shell must not be what it authenticates with, and
// CODEX_HOME keeps the machine's own auth.json out of reach.
func codexCaptureEnv(home, caFile string) []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		switch {
		case strings.HasPrefix(u, "OPENAI_"),
			strings.HasPrefix(u, "CODEX_"),
			strings.HasPrefix(u, "ANTHROPIC_"),
			strings.HasPrefix(u, "CLAUDE_"),
			u == "HTTP_PROXY", u == "HTTPS_PROXY", u == "ALL_PROXY", u == "NO_PROXY",
			u == "SSL_CERT_FILE", u == "SSL_CERT_DIR",
			u == "NODE_EXTRA_CA_CERTS", u == "NODE_TLS_REJECT_UNAUTHORIZED":
			continue
		}
		out = append(out, kv)
	}
	return append(out,
		"CODEX_HOME="+home,
		"OPENAI_API_KEY="+captureDummyCodexKey,
		"CODEX_CA_CERTIFICATE="+caFile,
		"NO_COLOR=1",
	)
}

// codexConfig points Codex at the listener: a provider of its own on the
// Responses API, which is the wire the as-sent path has to carry for it.
func codexConfig(base string) string {
	return `model = "gpt-5.1-codex"
model_provider = "capture"

[model_providers.capture]
name = "capture"
base_url = "` + base + `/v1"
env_key = "OPENAI_API_KEY"
wire_api = "responses"
requires_openai_auth = false
`
}

// realCodex is the Codex on the machine rather than the package's stand-in.
// TestMain puts an inert fake first on PATH and it answers everything with
// exit 1, which reads like a client that refuses to start.
func realCodex(t *testing.T) string {
	t.Helper()
	if bin := os.Getenv("CODEX_BIN"); bin != "" {
		return bin
	}
	stand := os.Getenv(standInsEnv)
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || (stand != "" && filepath.Clean(dir) == filepath.Clean(stand)) {
			continue
		}
		p := filepath.Join(dir, "codex")
		if st, err := os.Stat(p); err == nil && st.Mode()&0o111 != 0 {
			return p
		}
	}
	t.Skip("set CODEX_BIN to the Codex binary to capture from")
	return ""
}

// TestCaptureCodexHello is the same capture for Codex: its own ClientHello
// and its own head, so the as-sent path knows what Codex's wire is before
// it carries one.
func TestCaptureCodexHello(t *testing.T) {
	bin := realCodex(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cert, caPEM := captureCert(t)
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}
	c := &wireCapture{}
	go c.serve(ln, cfg)

	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	base := "https://" + ln.Addr().String()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(codexConfig(base)), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "exec", "--skip-git-repo-check", "--ephemeral",
		"-s", "read-only", "hi")
	cmd.Dir = dir
	cmd.Env = codexCaptureEnv(home, caFile)
	var stderr, stdout bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = &stdout
	runErr := cmd.Run()

	hello, _, notes := c.waitHead(5 * time.Second)
	for _, n := range notes {
		t.Log(n)
	}
	if len(hello) == 0 {
		t.Fatalf("no ClientHello from %s; codex said: %v\nstderr:\n%s\nstdout:\n%s",
			bin, runErr, stderr.String(), stdout.String())
	}
	if err := os.MkdirAll("testdata", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("testdata/codex_hello.bin", hello, 0o644); err != nil {
		t.Fatal(err)
	}
	if len(hello) > 9 {
		hsLen := int(hello[6])<<16 | int(hello[7])<<8 | int(hello[8])
		t.Logf("hello %d bytes: record body %d, handshake type %#x, handshake length %d", len(hello), len(hello)-5, hello[5], hsLen)
		t.Logf("hello: %s", describeHello(hello))
	}
	head := c.firstPost()
	if len(head) == 0 {
		t.Fatalf("no POST head (saw %d heads); codex said: %v\nstderr:\n%s\nstdout:\n%s",
			len(c.allHeads()), runErr, stderr.String(), stdout.String())
	}
	head = redactCapture(t, head, captureDummyCodexKey)
	if err := os.WriteFile("testdata/codex_head.txt", head, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d-byte hello and %d-byte head", len(hello), len(head))
	t.Logf("head:\n%s", head)

	// The body is the machine's own prompt and instructions and goes to a
	// temp file, never to testdata.
	body := c.gotBody(5 * time.Second)
	bodyFile := filepath.Join(os.TempDir(), "magpie-capture-codex-body.json")
	if err := os.WriteFile(bodyFile, body, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("body %d bytes at %s", len(body), bodyFile)
}
