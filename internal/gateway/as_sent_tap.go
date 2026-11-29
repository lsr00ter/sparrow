package gateway

import (
	"bytes"
	"context"
	"encoding/hex"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// as-sent tap: a copy of the request head a client sends magpie, as it wrote
// it.
//
// The as-sent pipe needs the client's own head, and the handler cannot see it:
// net/http has parsed and discarded the raw bytes -- order, casing, the
// request line -- by the time it runs. asSentListener sits under srv.Serve and
// tees every accepted connection, so the head the pipe writes is the client's
// own rather than one magpie rebuilt from the same fields.

const (
	// asSentHeadMax bounds the head the tap keeps, and asSentBodyMax the body.
	// Past either, the connection stops being tapped and its requests fall
	// back to magpie's own head, which is today's behaviour.
	asSentHeadMax = 64 << 10
	asSentBodyMax = 32 << 20
)

// asSentHead is one request as the client wrote it.
type asSentHead struct {
	method  string
	target  string
	version string
	lines   [][2]string // header lines in the client's order, original casing
	length  int64       // content-length, or -1 when the request has no body
	body    []byte
	seen    int64 // body bytes consumed from the connection
	over    bool  // body past asSentBodyMax: not kept
}

// whole is whether the whole body arrived and was kept.
func (h *asSentHead) whole() bool {
	return h.length >= 0 && !h.over && h.seen >= h.length
}

// take adds body bytes, dropping the body rather than growing past the cap.
func (h *asSentHead) take(b []byte) {
	if h.over || len(b) == 0 {
		return
	}
	if int64(len(h.body))+int64(len(b)) > asSentBodyMax {
		h.over = true
		h.body = nil
		return
	}
	h.body = append(h.body, b...)
}

// header is the first value the client sent under name, case-insensitively.
func (h *asSentHead) header(name string) string {
	for _, l := range h.lines {
		if strings.EqualFold(l[0], name) {
			return l[1]
		}
	}
	return ""
}

// asSentConn is a connection whose reads are teed into the requests it
// carries.
type asSentConn struct {
	net.Conn

	mu      sync.Mutex
	buf     []byte        // bytes read but not yet part of a complete request
	pending *asSentHead   // head parsed, body still arriving
	queue   []*asSentHead // complete requests, oldest first
	stop    bool          // this connection carries nothing the pipe can replay
}

func (c *asSentConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.keep(p[:n])
	}
	return n, err
}

// keep records the bytes the server just read.
func (c *asSentConn) keep(b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stop {
		return
	}
	c.buf = append(c.buf, b...)
	c.parse()
}

// lose stops tapping this connection: what it carries cannot be replayed, and
// a half-replayed head is worse than magpie's own.
func (c *asSentConn) lose() {
	c.stop = true
	c.buf = nil
	c.pending = nil
	c.queue = nil
}

// parse takes every complete request out of buf.
func (c *asSentConn) parse() {
	for !c.stop {
		if c.pending == nil {
			end := bytes.Index(c.buf, []byte("\r\n\r\n"))
			if end < 0 {
				if len(c.buf) > asSentHeadMax {
					c.lose()
				}
				return
			}
			if end > asSentHeadMax {
				c.lose()
				return
			}
			h, ok := parseAsSentHead(c.buf[:end])
			if !ok {
				c.lose()
				return
			}
			c.buf = c.buf[end+4:]
			c.pending = h
			continue
		}
		h := c.pending
		if h.length < 0 {
			c.queue = append(c.queue, h)
			c.pending = nil
			continue
		}
		need := h.length - h.seen
		if need <= 0 {
			c.queue = append(c.queue, h)
			c.pending = nil
			continue
		}
		if int64(len(c.buf)) < need {
			h.seen += int64(len(c.buf))
			h.take(c.buf)
			c.buf = nil
			return
		}
		h.seen += need
		h.take(c.buf[:need])
		c.buf = c.buf[need:]
		c.queue = append(c.queue, h)
		c.pending = nil
	}
}

// claim takes the oldest request off the queue, when it is the one the
// handler is serving. A head that belongs to another request means the tap
// and the server have lost each other's place, and the connection stops
// being tapped.
func (c *asSentConn) claim(method, target string) *asSentHead {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stop || len(c.queue) == 0 {
		return nil
	}
	h := c.queue[0]
	if h.method != method || h.target != target {
		c.lose()
		return nil
	}
	c.queue = c.queue[1:]
	return h
}

// parseAsSentHead reads one request line and header block, as the client
// wrote it.
func parseAsSentHead(b []byte) (*asSentHead, bool) {
	lines := strings.Split(string(b), "\r\n")
	if len(lines) == 0 {
		return nil, false
	}
	first := strings.SplitN(lines[0], " ", 3)
	if len(first) != 3 || !strings.HasPrefix(first[2], "HTTP/") {
		return nil, false
	}
	h := &asSentHead{method: first[0], target: first[1], version: first[2], length: -1}
	for _, line := range lines[1:] {
		name, value, ok := strings.Cut(line, ":")
		if !ok || name == "" {
			return nil, false
		}
		h.lines = append(h.lines, [2]string{name, strings.TrimLeft(value, " \t")})
	}
	if h.header("transfer-encoding") != "" {
		// a chunked body is not what the client's content-length said, and
		// re-framing it would put magpie's bytes on the wire
		return nil, false
	}
	if v := h.header("content-length"); v != "" {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || n < 0 {
			return nil, false
		}
		h.length = n
	}
	return h, true
}

// asSentListener tees every accepted connection.
type asSentListener struct {
	net.Listener
}

func (l asSentListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &asSentConn{Conn: c}, nil
}

// asSentConnKey carries the connection's tap from ConnContext to the handler.
type asSentConnKey struct{}

// withAsSentConn is the server's ConnContext: it puts the tap on the request
// context, where the handler can claim its head.
func withAsSentConn(ctx context.Context, c net.Conn) context.Context {
	tap, ok := c.(*asSentConn)
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, asSentConnKey{}, tap)
}

// asSentHeadKey carries the head claimed for the request being served.
type asSentHeadKey struct{}

// claimAsSent takes this request's head off its connection's tap and puts it
// on the request's context. Every request goes through it, including the ones
// that never use the head: a request that skipped it would leave its head on
// the queue and put the next one's on this one's body.
func (s *Server) claimAsSent(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tap, ok := r.Context().Value(asSentConnKey{}).(*asSentConn); ok {
			if h := tap.claim(r.Method, r.URL.RequestURI()); h != nil {
				r = r.WithContext(context.WithValue(r.Context(), asSentHeadKey{}, h))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// asSentHeadFrom is the head this request was sent with, when the tap kept
// it. Nil means magpie builds the head, as it does today.
func asSentHeadFrom(ctx context.Context) *asSentHead {
	h, _ := ctx.Value(asSentHeadKey{}).(*asSentHead)
	return h
}

var _ = hex.EncodeToString
