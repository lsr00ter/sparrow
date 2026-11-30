package catalog

import (
	"context"
	"net/http"
)

// listSignerKey is the context key for the signer of a model list's requests.
type listSignerKey struct{}

// WithListSigner is ctx with sign called on each request for a model list
// before it is sent, for a vendor whose list is signed rather than keyed
// (provider's signAWS).
func WithListSigner(ctx context.Context, sign func(*http.Request) error) context.Context {
	if sign == nil {
		return ctx
	}
	return context.WithValue(ctx, listSignerKey{}, sign)
}

// listSignerOf is the signer ctx was made with, or nil.
func listSignerOf(ctx context.Context) func(*http.Request) error {
	sign, _ := ctx.Value(listSignerKey{}).(func(*http.Request) error)
	return sign
}

// listTransportKey is the context key for the transport a model list's
// requests go through.
type listTransportKey struct{}

// WithListTransport is ctx with every request for a model list sent through
// rt, for a provider whose wire profile the list has to carry too
// (gateway's as_sent_wire.go): a relay that turns away anything but its own
// client turns away a list asked for in magpie's own head, and the provider
// then shows no models.
func WithListTransport(ctx context.Context, rt http.RoundTripper) context.Context {
	if rt == nil {
		return ctx
	}
	return context.WithValue(ctx, listTransportKey{}, rt)
}

// listTransportOf is the transport ctx was made with, or nil.
func listTransportOf(ctx context.Context) http.RoundTripper {
	rt, _ := ctx.Value(listTransportKey{}).(http.RoundTripper)
	return rt
}

// listClient is the client a model list's requests go through.
func listClient(ctx context.Context) *http.Client {
	rt := listTransportOf(ctx)
	if rt == nil {
		return http.DefaultClient
	}
	c := *http.DefaultClient
	c.Transport = rt
	return &c
}
