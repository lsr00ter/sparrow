package gateway

import (
	"io"
	"net"
	"testing"
)

// asSentScriptedConn hands out a client's bytes in the pieces a server reads
// them in, so a test can say exactly where one read ends.
type asSentScriptedConn struct {
	net.Conn
	reads [][]byte
}

func (c *asSentScriptedConn) Read(p []byte) (int, error) {
	if len(c.reads) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.reads[0])
	if n < len(c.reads[0]) {
		c.reads[0] = c.reads[0][n:]
	} else {
		c.reads = c.reads[1:]
	}
	return n, nil
}

// TestAsSentTapRecordsEachBody drives the recording the way a keep-alive
// connection does: a head and its body arriving in one read, the next head
// arriving with the tail of the last body, and each request claiming its own
// head as it arrives — before its body has — while the next one is still on
// its way.
func TestAsSentTapRecordsEachBody(t *testing.T) {
	const (
		head1 = "POST /v1/messages HTTP/1.1\r\nHost: api.anthropic.com\r\nContent-Length: 5\r\n\r\n"
		head2 = "POST /v1/messages?beta=true HTTP/1.1\r\nHost: api.anthropic.com\r\nContent-Length: 6\r\n\r\n"
		head3 = "GET /v1/models HTTP/1.1\r\nHost: api.anthropic.com\r\n\r\n"
	)
	c := &asSentConn{Conn: &asSentScriptedConn{}}
	// the first read carries the whole first request and the next head
	c.keep([]byte(head1 + "first" + head2))
	one := c.claim("POST", "/v1/messages")
	if one == nil {
		t.Fatal("the first request claimed no head")
	}
	if got, whole := c.bodyOf(one); !whole || string(got) != "first" {
		t.Errorf("the first body reads as %q, whole %v", got, whole)
	}
	// the second head is claimed as it arrives, so its body is not there yet
	two := c.claim("POST", "/v1/messages?beta=true")
	if two == nil {
		t.Fatal("the second request claimed no head")
	}
	if _, whole := c.bodyOf(two); whole {
		t.Error("a body that has not arrived reads as whole")
	}
	c.keep([]byte("sec"))
	if _, whole := c.bodyOf(two); whole {
		t.Error("half a body reads as whole")
	}
	c.keep([]byte("ond" + head3))
	if got, whole := c.bodyOf(two); !whole || string(got) != "second" {
		t.Errorf("the second body reads as %q, whole %v", got, whole)
	}
	three := c.claim("GET", "/v1/models")
	if three == nil {
		t.Fatal("the third request claimed no head")
	}
	// a request that announced no length has no body, and is whole without one
	if got, whole := c.bodyOf(three); !whole || len(got) != 0 {
		t.Errorf("a request without a body reads as %q, whole %v", got, whole)
	}
	if c.claim("POST", "/v1/messages") != nil {
		t.Error("a head was claimed for a request that sent none")
	}
	if c.stop {
		t.Error("the recording stopped on a connection it could follow")
	}
}

// TestAsSentTapKeepsAnEmptyBody: a request that says it has no body is whole
// the moment its head is, and is not confused with one whose body has yet to
// arrive.
func TestAsSentTapKeepsAnEmptyBody(t *testing.T) {
	c := &asSentConn{Conn: &asSentScriptedConn{}}
	c.keep([]byte("POST /v1/messages HTTP/1.1\r\nHost: api.anthropic.com\r\nContent-Length: 0\r\n\r\n"))
	h := c.claim("POST", "/v1/messages")
	if h == nil {
		t.Fatal("the request claimed no head")
	}
	if got, whole := c.bodyOf(h); !whole || len(got) != 0 {
		t.Errorf("an empty body reads as %q, whole %v", got, whole)
	}
}

// TestAsSentTapStopsWhenItLosesItsPlace covers the ways a connection stops
// being one request at a time: a body it cannot carry, a head out of step
// with the request being served, and a head that never ends.
func TestAsSentTapStopsWhenItLosesItsPlace(t *testing.T) {
	chunked := &asSentConn{Conn: &asSentScriptedConn{}}
	chunked.keep([]byte("POST /v1/messages HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nfirst\r\n0\r\n\r\n"))
	if !chunked.stop || chunked.claim("POST", "/v1/messages") != nil {
		t.Error("a chunked body was carried, or its head was still offered")
	}

	// the head on the queue belongs to a request that never reached the
	// handler: sending it on would put one request's head on another's body
	astray := &asSentConn{Conn: &asSentScriptedConn{}}
	astray.keep([]byte("POST /v1/models HTTP/1.1\r\nContent-Length: 2\r\n\r\n{}"))
	if h := astray.claim("POST", "/v1/messages"); h != nil {
		t.Errorf("a head for %s was claimed by a request for /v1/messages", h.target)
	}
	if !astray.stop {
		t.Error("the recording went on after losing its place")
	}

	endless := &asSentConn{Conn: &asSentScriptedConn{}}
	endless.keep(make([]byte, asSentHeadMax+1))
	if !endless.stop || endless.claim("POST", "/v1/messages") != nil {
		t.Error("a head that never ended was kept, or offered")
	}
}

// TestAsSentTapDropsABodyPastTheCap pins the bound on what is held: a body
// larger than asSentBodyMax stops being recorded, and the request falls back
// to the one magpie builds.
func TestAsSentTapDropsABodyPastTheCap(t *testing.T) {
	h := &asSentHead{length: asSentBodyMax + 1, body: make([]byte, asSentBodyMax)}
	h.take([]byte("x"))
	if !h.over || h.body != nil {
		t.Errorf("a body past the cap was kept: %d bytes, over %v", len(h.body), h.over)
	}
	if h.whole() {
		t.Error("a body past the cap reads as whole")
	}
}
