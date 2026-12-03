package gateway

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	utls "github.com/refraction-networking/utls"

	"github.com/yetone/magpie/internal/provider"
)

// as-sent: a request leaves as a wire wrote it, whatever sent it.
//
// A relay that serves one agent alone knows its clients by their headers and
// their TLS hello, and turns away everything else before the body is read
// (#3449, #1758). The default profile sends each request out as the client
// that sent it wrote it, on the API that client spoke: Claude Code's wire for
// Claude Code, Codex's for Codex, and magpie's own build for a client whose
// wire magpie doesn't hold or a provider that can't carry it. A route's
// AsSent pins one wire instead — magpie's, Claude Code's or Codex's, named
// with its API (provider's AsSentProtocol) — and a request in another API is
// read into the IR and built again in the route's.
//
// The profiles run inside net/http, in a RoundTripper that throws the head
// away and writes the profile's (as_sent_wire.go). The client's own bytes are
// not among the profiles: a request's body is magpie's build of the wire, the
// client's own relayed where it can be, so there is no client head to replay.
// What is left here is what the transport needs of it: the hello, and the
// reply read back off the connection it was written to.

// asSentHello is the hello the profile opens with.
func asSentHello(profile string) (*utls.ClientHelloSpec, error) {
	switch profile {
	case provider.AsSentCodex:
		return codexHelloSpec()
	case provider.AsSentClaude:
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

// asSentIdle is how long a read waits for the reply to move. A turn that is
// thinking has not stalled, and a turn that has stopped is not held open: the
// deadline belongs to each read, not to the whole reply.
const asSentIdle = 10 * time.Minute

// readAsSent reads the response and parses it, with its body decoded and
// streamed as it arrives. The head the transport writes advertises every
// encoding the profile's client can read and the vendor answers in one of
// them: http.ReadResponse hands the body back as it came, so it is unwrapped
// here before anything downstream parses it. Nothing waits for the whole body
// -- a turn's reply is a stream, and buffering it would hold the first token
// until the last.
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

// asSentRequestFor is the request http.ReadResponse needs to parse an answer:
// it reads the method to know whether a body follows, and nothing else.
func asSentRequestFor(method string) *http.Request {
	return &http.Request{
		Method: method,
		Header: make(http.Header),
	}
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
