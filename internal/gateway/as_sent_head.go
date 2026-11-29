package gateway

import (
	"bytes"
	"fmt"
	"net/http"
)

// as-sent head: the request line and header block, written in the order and
// casing the profile uses.
//
// net/http writes headers sorted by name, and a relay that fingerprints the
// head reads the sort -- and Go's casing, and the absence of the client's
// x-stainless-* and x-codex-* lines -- as a tell. The head is therefore
// assembled here as bytes and written straight to the connection.

// asSentHeadBytes is the client's own head, line for line, in its order and
// with its casing.
func asSentHeadBytes(h *asSentHead) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %s %s\r\n", h.method, h.target, h.version)
	for _, l := range h.lines {
		b.WriteString(l[0])
		b.WriteString(": ")
		b.WriteString(l[1])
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
