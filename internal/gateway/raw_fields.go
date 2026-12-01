package gateway

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"

	"github.com/yetone/magpie/internal/provider"
)

// The fields a request reader does not model.
//
// A request read into the IR is built again for the wire it goes out on. The
// reader models the fields magpie acts on, and a field it does not know — a
// new beta parameter, a vendor's extension — would be gone from the built
// body. That is a loss on any re-encode, and the one thing a client's own
// turn cannot afford: a relay that serves one agent reads the missing field
// as another client's body.
//
// So the top-level members the reader's struct does not name are kept as they
// came (keepRawFields), and a body built for that same API gets them back,
// unchanged and in a stable order (keepUnreadFields). A body built for another
// API gets none of them: a Messages-only field has no meaning in Chat, and
// carrying it would be inventing one.

// modeledKeys are the top-level fields each reader names. A field outside
// this set is one the reader never looked at, so the IR cannot have changed
// it, and it can go back as it came.
var modeledKeys = map[provider.Protocol]map[string]bool{
	provider.Chat:      jsonKeysOf(cRequest{}),
	provider.Anthropic: jsonKeysOf(aRequest{}),
	provider.Responses: jsonKeysOf(rRequest{}),
}

// jsonKeysOf is the JSON names a struct's top-level fields decode from,
// embedded structs included.
func jsonKeysOf(v any) map[string]bool {
	out := map[string]bool{}
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.Anonymous && f.Tag.Get("json") == "" {
				walk(f.Type)
				continue
			}
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" || name == "-" {
				continue
			}
			out[name] = true
		}
	}
	walk(reflect.TypeOf(v))
	return out
}

// keepRawFields keeps the request's top-level members that its reader does
// not model, so a build for the same API can put them back.
func keepRawFields(r *Request, proto provider.Protocol, body []byte) {
	keys := modeledKeys[proto]
	if r == nil || keys == nil {
		return
	}
	ms, ok := jsonMembers(body)
	if !ok {
		return
	}
	for _, m := range ms {
		if keys[m.key] {
			continue
		}
		if r.raw == nil {
			r.raw = make(map[string]json.RawMessage, len(ms))
		}
		r.raw[m.key] = append(json.RawMessage(nil), body[m.valueStart:m.valueEnd]...)
	}
	if len(r.raw) > 0 {
		r.rawAPI = proto
	}
}

// keepUnreadFields is a body built for proto with the request's unread
// fields put back: every key the build did not write itself, in name order,
// so the same request builds the same bytes on every try. A key the build
// wrote stays the build's, even when the client sent another value: the
// build is magpie's decision about that field.
func keepUnreadFields(r *Request, proto provider.Protocol, out []byte) []byte {
	if r == nil || r.rawAPI != proto || len(r.raw) == 0 {
		return out
	}
	have, ok := jsonMembers(out)
	if !ok {
		return out
	}
	seen := make(map[string]bool, len(have))
	for _, m := range have {
		seen[m.key] = true
	}
	keys := make([]string, 0, len(r.raw))
	for k := range r.raw {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = jsonSetTop(out, k, string(r.raw[k]))
	}
	return out
}
