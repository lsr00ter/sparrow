package provider

import "net/http"

// WireTransport, set by the gateway, wraps a provider's transport so every
// request it sends carries the provider's wire profile (gateway's
// as_sent_wire.go): the head, the body's identity fields, and the TLS hello.
//
// It is a hook rather than a field because the shapes are the gateway's: the
// provider package knows which profile a row asks for, and the gateway knows
// what Claude Code and Codex put on the wire. base is the transport the
// request would otherwise go through, and may be nil. A nil return leaves the
// request exactly as it is, which is what a magpie profile asks for.
var WireTransport func(p Provider, base http.RoundTripper) http.RoundTripper

// wireFor is the transport p's requests go through, if any. An account's
// provider never takes one: it already speaks its vendor's own wire and signs
// with a login the profile would discard (plugins.go's p.do).
func wireFor(p Provider, base http.RoundTripper) http.RoundTripper {
	if WireTransport == nil || p.Account != nil {
		return nil
	}
	return WireTransport(p, base)
}

// withWire is client with p's wire profile on it, or client itself when p
// asks for none.
func (p Provider) withWire(client *http.Client) *http.Client {
	rt := wireFor(p, transportOf(client))
	if rt == nil {
		return client
	}
	if client == nil {
		client = http.DefaultClient
	}
	c := *client
	c.Transport = rt
	return &c
}

// transportOf is the transport a client sends through, nil for its default.
func transportOf(client *http.Client) http.RoundTripper {
	if client == nil {
		return nil
	}
	return client.Transport
}
