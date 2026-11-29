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
