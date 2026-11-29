package gateway

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
)

// as-sent head: the request line and header block, written in the order and
// casing the profile uses.
//
// net/http writes headers sorted by name, and a relay that fingerprints the
// head reads the sort -- and Go's casing, and the absence of the client's
// x-stainless-* and x-codex-* lines -- as a tell. The head is therefore
// assembled here as bytes and written straight to the connection.

// asSentHeadBytes is the client's own head, line for line, in its order and
// with its casing, but for the two fields the provider owns: the request
// line's target, which gains the provider's base path, and the Host line,
// which names the provider's host rather than the one the client was pointed
// at. The Host line keeps the position and casing the client gave it; a
// duplicate is dropped, because a vendor reads a second Host as a malformed
// request; and one the client never sent is written last, so every line it did
// send stays where it was.
func asSentHeadBytes(h *asSentHead, host, target string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %s %s\r\n", h.method, target, h.version)
	hosted := false
	for _, l := range h.lines {
		if strings.EqualFold(l[0], "host") {
			if hosted {
				continue
			}
			hosted = true
			b.WriteString(l[0])
			b.WriteString(": ")
			b.WriteString(host)
			b.WriteString("\r\n")
			continue
		}
		b.WriteString(l[0])
		b.WriteString(": ")
		b.WriteString(l[1])
		b.WriteString("\r\n")
	}
	if !hosted {
		b.WriteString("Host: ")
		b.WriteString(host)
		b.WriteString("\r\n")
	}
	b.WriteString("\r\n")
	return b.Bytes()
}

// asSentRequestFor is the request http.ReadResponse needs to parse an answer:
// it reads the method to know whether a body follows, and nothing else.
func asSentRequestFor(method string) *http.Request {
	return &http.Request{
		Method: method,
		Header: make(http.Header),
	}
}
