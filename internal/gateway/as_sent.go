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
	"strings"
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
// the client's own profile does -- and only when the provider names an address
// of its own to dial (asSentTarget).
func asSentWanted(p provider.Provider, to provider.Protocol, h *asSentHead) bool {
	if asSentProfile(p, to, h) != provider.AsSentClient {
		return false
	}
	_, _, _, ok := asSentTarget(p, to)
	return ok
}

// forwardAsSent sends one request down the byte pipe, with the client's own
// head, body and hello, and returns the response parsed as net/http would
// have parsed it. body is the head's body, whole: the caller has already
// checked that the tap has all of it.
func (s *Server) forwardAsSent(ctx context.Context, p provider.Provider, to provider.Protocol, h *asSentHead, body []byte) (*http.Response, error) {
	host, port, prefix, ok := asSentTarget(p, to)
	if !ok {
		return nil, errors.New("as-sent: no address to dial")
	}
	conn, err := asSentDial(ctx, p, to, provider.AsSentClient)
	if err != nil {
		return nil, err
	}
	target := h.target
	if prefix != "" && strings.HasPrefix(target, "/") {
		// the provider's base carries a path (a /v1, say) and the client's own
		// head knows nothing of it: the request line is the base's path, then
		// the client's
		target = prefix + target
	}
	if err := writeAsSent(conn, h, asSentHostHeader(host, port), target, body); err != nil {
		conn.Close()
		return nil, err
	}
	return readAsSent(conn, h.method)
}

// asSentDial opens the connection the pipe writes to: TCP to the provider's own
// address, then the profile's hello. The address is the provider's, never the
// one the client's head named -- that one is whatever the client was pointed
// at, magpie itself in the deployment this runs in, and it is the client's to
// choose rather than magpie's to dial.
func asSentDial(ctx context.Context, p provider.Provider, to provider.Protocol, profile string) (net.Conn, error) {
	host, port, _, ok := asSentTarget(p, to)
	if !ok {
		return nil, errors.New("as-sent: no address to dial")
	}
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

// asSentTarget is the address the client's own bytes are dialled to: the
// provider's own base, in the protocol this request speaks. A base that is not
// https, or names no host, has no address to dial, and the request goes as
// magpie built it (asSentWanted).
func asSentTarget(p provider.Provider, to provider.Protocol) (host, port, prefix string, ok bool) {
	u, err := url.Parse(p.Base(to))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "", "", "", false
	}
	port = u.Port()
	if port == "" {
		port = "443"
	}
	return u.Hostname(), port, strings.TrimRight(u.EscapedPath(), "/"), true
}

// asSentHostHeader is the Host line written for host:port: the host alone on
// the port a vendor's own clients leave implicit.
func asSentHostHeader(host, port string) string {
	h := net.JoinHostPort(host, port)
	if port == "443" {
		h = strings.TrimSuffix(h, ":443")
	}
	return h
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

// writeAsSent writes the client's head and body to the connection. host and
// target are the provider's; everything else in the head is the client's.
func writeAsSent(conn net.Conn, h *asSentHead, host, target string, body []byte) error {
	if _, err := conn.Write(asSentHeadBytes(h, host, target)); err != nil {
		return err
	}
	if len(body) == 0 {
		return nil
	}
	_, err := conn.Write(body)
	return err
}

// asSentIdle is how long a read waits for the reply to move. A turn that is
// thinking has not stalled, and a turn that has stopped is not held open: the
// deadline belongs to each read, not to the whole reply.
const asSentIdle = 10 * time.Minute

// readAsSent reads the response and parses it, with its body decoded and
// streamed as it arrives. The head the client sent advertises every encoding
// it can read and the vendor answers in one of them: http.ReadResponse hands
// the body back as it came, so it is unwrapped here before anything downstream
// parses it. Nothing waits for the whole body -- a turn's reply is a stream,
// and buffering it would hold the first token until the last.
func readAsSent(conn net.Conn, method string) (*http.Response, error) {
	conn.SetDeadline(time.Now().Add(asSentIdle))
	res, err := http.ReadResponse(bufio.NewReaderSize(conn, 64<<10), asSentRequestFor(method))
	if err != nil {
		conn.Close()
		return nil, err
	}
	body, err := decodeAsSent(res)
	if err != nil {
		res.Body.Close()
		conn.Close()
		return nil, err
	}
	res.Body = &asSentReplyBody{ReadCloser: body, conn: conn}
	res.ContentLength = -1
	res.Header.Del("Content-Length")
	res.Header.Del("Transfer-Encoding")
	res.Header.Del("Content-Encoding")
	res.Uncompressed = true
	return res, nil
}

// asSentReplyBody is the reply as it streams off the connection: every read
// gets its own deadline, so a long turn is not cut off and a dead one is, and
// closing it closes the connection it came in on.
type asSentReplyBody struct {
	io.ReadCloser
	conn net.Conn
}

func (b *asSentReplyBody) Read(p []byte) (int, error) {
	b.conn.SetDeadline(time.Now().Add(asSentIdle))
	return b.ReadCloser.Read(p)
}

func (b *asSentReplyBody) Close() error {
	// a caller that drops the body early (its own client went away) is not
	// left waiting on a read that will never return
	b.conn.SetDeadline(time.Now())
	err := b.ReadCloser.Close()
	if cerr := b.conn.Close(); err == nil {
		err = cerr
	}
	return err
}
