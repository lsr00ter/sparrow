package gateway

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	utls "github.com/refraction-networking/utls"

	"github.com/yetone/magpie/internal/provider"
)

// as-sent: the request leaves as one profile wrote it, whatever sent it.
//
// A relay that serves one agent alone knows its clients by their headers and
// their TLS hello, and turns away everything else before the body is read
// (#3449, #1758). A provider's AsSent picks the one profile every request to
// it wears: magpie's own (the default), Claude Code's, Codex's, or the
// client's own bytes.
//
// The two named profiles run inside net/http, in a RoundTripper that throws
// the head away and writes the profile's (as_sent_wire.go). The client's own
// bytes cannot: they have to be replayed at the connection, because the
// server hands the handler a parsed *http.Request and the raw head -- order,
// casing, duplicates, the request line -- is gone by then. asSentListener
// tees every accepted connection (as_sent_tap.go), so the head this file
// writes is the client's own.

// asSentProfile is the profile this request goes as, or "" for magpie's own.
//
// A profile the provider cannot carry falls back to magpie's own head, never
// to the client's: the fallback must not be the one thing the profile exists
// to keep out.
func asSentProfile(p provider.Provider, to provider.Protocol, h *asSentHead) string {
	// an account's provider already speaks its vendor's own wire and signs
	// with a login the profile would discard (provider's plugins.go)
	if p.Account != nil {
		return ""
	}
	switch p.AsSent {
	case provider.AsSentClient, provider.AsSentOn:
		// AsSentOn is the older name for the same thing
		if h != nil && p.TakesAsSentProfile(provider.AsSentClient) {
			return provider.AsSentClient
		}
	case provider.AsSentClaude:
		if to == provider.Anthropic && p.TakesAsSentProfile(provider.AsSentClaude) {
			return provider.AsSentClaude
		}
	case provider.AsSentCodex:
		if to == provider.Responses && p.TakesAsSentProfile(provider.AsSentCodex) {
			return provider.AsSentCodex
		}
	}
	// "" (auto), AsSentOff and AsSentMagpie all mean magpie's own head, which
	// is what magpie sent before any of this existed
	return ""
}

// asSentWanted is whether the request goes down the byte pipe, which only
// the client's own profile does.
func asSentWanted(p provider.Provider, to provider.Protocol, h *asSentHead) bool {
	return asSentProfile(p, to, h) == provider.AsSentClient
}

// forwardAsSent sends one request down the byte pipe, with the client's own
// head, body and hello, and returns the response parsed as net/http would
// have parsed it. body is the head's body, whole: the caller has already
// checked that the tap has all of it.
func (s *Server) forwardAsSent(ctx context.Context, p provider.Provider, to provider.Protocol, h *asSentHead, body []byte) (*http.Response, error) {
	if h == nil || !h.whole() {
		// nothing to replay: magpie's own request, as it built it
		return nil, errors.New("as-sent: no request to replay")
	}
	conn, err := asSentDial(ctx, p, provider.AsSentClient, h)
	if err != nil {
		return nil, err
	}
	if err := writeAsSent(conn, h); err != nil {
		conn.Close()
		return nil, err
	}
	return readAsSent(conn, h.method)
}

// asSentDial opens the connection the pipe writes to: TCP to the head's own
// host, then the profile's hello.
func asSentDial(ctx context.Context, p provider.Provider, profile string, h *asSentHead) (net.Conn, error) {
	host, port := asSentHostPort(h)
	conn, err := asSentDialTCP(ctx, host, port)
	if err != nil {
		return nil, err
	}
	spec, err := asSentHello(profile)
	if err != nil {
		conn.Close()
		return nil, err
	}
	tlsConn, err := asSentHandshake(ctx, conn, spec, host)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return tlsConn, nil
}

// asSentHostPort is the host and port the client's head asked for.
func asSentHostPort(h *asSentHead) (string, string) {
	host := h.header("host")
	if host == "" {
		host = h.target
	}
	if u, err := url.Parse("//" + host); err == nil && u.Host != "" {
		host = u.Host
	}
	port := "443"
	if i := lastColon(host); i >= 0 && !hasBrackets(host) {
		host, port = host[:i], host[i+1:]
	}
	return host, port
}

func lastColon(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ':' {
			return i
		}
	}
	return -1
}

func hasBrackets(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == ']' {
			return true
		}
	}
	return false
}

// asSentHello is the hello the named profile opens with.
func asSentHello(profile string) (*utls.ClientHelloSpec, error) {
	switch profile {
	case provider.AsSentCodex:
		return codexHelloSpec()
	case provider.AsSentClient, provider.AsSentClaude:
		return claudeHelloSpec()
	}
	return nil, fmt.Errorf("as-sent: no hello for profile %q", profile)
}

// asSentDialTCP is the plain TCP connection under the TLS one.
func asSentDialTCP(ctx context.Context, host, port string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 30 * time.Second}
	return d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
}

// asSentHandshake performs the TLS handshake with the given spec.
func asSentHandshake(ctx context.Context, conn net.Conn, spec *utls.ClientHelloSpec, serverName string) (net.Conn, error) {
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	defer conn.SetDeadline(time.Time{})
	tlsConn := utls.UClient(conn, &utls.Config{ServerName: serverName}, utls.HelloCustom)
	if err := tlsConn.ApplyPreset(spec); err != nil {
		return nil, err
	}
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return tlsConn, nil
}

// writeAsSent writes the client's head and body to the connection.
func writeAsSent(conn net.Conn, h *asSentHead) error {
	if _, err := conn.Write(asSentHeadBytes(h)); err != nil {
		return err
	}
	if len(h.body) == 0 {
		return nil
	}
	_, err := conn.Write(h.body)
	return err
}

// readAsSent reads the response and parses it. The head the client sent
// advertises every encoding it can read, and the vendor answers in one of
// them: http.ReadResponse hands the body back as it arrived, so it is decoded
// here before anything downstream parses it.
func readAsSent(conn net.Conn, method string) (*http.Response, error) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Minute))
	res, err := http.ReadResponse(bufio.NewReaderSize(conn, 64<<10), asSentRequestFor(method))
	if err != nil {
		return nil, err
	}
	body, err := decodeAsSent(res)
	if err != nil {
		res.Body.Close()
		return nil, err
	}
	res.Body = io.NopCloser(body)
	res.ContentLength = int64(body.Len())
	res.Header.Del("Content-Length")
	res.Header.Del("Transfer-Encoding")
	res.Uncompressed = true
	return res, nil
}
