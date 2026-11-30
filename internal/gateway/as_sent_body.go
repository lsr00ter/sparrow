package gateway

import (
	"bufio"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"

	"github.com/yetone/magpie/internal/provider"
)

// The body half of a wire profile.
//
// A profile owns the body's identity fields the way it owns the head: the
// account and session a body names are the profile's client's, and the fields
// that client never sends are gone. Nothing is added beyond the identity, and
// nothing else is touched — the request is still about what the client asked
// for, byte for byte, so a body is edited in place rather than re-encoded.
//
// A body magpie did not write (a non-JSON one, an empty one) passes through
// untouched: a profile that cannot apply falls back to magpie's own bytes,
// never to a half-rewritten one.

// asSentCanon is the body the profile's client would have written.
func asSentCanon(profile string, body []byte, p provider.Provider) []byte {
	switch profile {
	case provider.AsSentClaude:
		return canonClaude(body, p)
	case provider.AsSentCodex:
		return canonCodex(body, p)
	}
	return body
}

// claudeForeign are the top-level fields a body translated from another API
// still carries and Claude Code never sends. The Messages API has no such
// parameters, so a relay that serves one agent reads them as another client's
// leftovers.
var claudeForeign = []string{
	"store",
	"prompt_cache_key",
	"instructions",
	"previous_response_id",
	"reasoning",
	"text",
	"truncation",
	"include",
	"max_output_tokens",
	"parallel_tool_calls",
	"stream_options",
	"response_format",
	"seed",
	"logprobs",
	"top_logprobs",
	"presence_penalty",
	"frequency_penalty",
	"logit_bias",
	"n",
	"user",
	"prompt",
	"verbosity",
	"safety_identifier",
	"functions",
	"function_call",
}

// canonClaude is a Messages body as Claude Code writes it: the foreign fields
// gone, and the account and session it names its own.
//
// system is deliberately kept. Dropping it would delete the caller's system
// prompt, which is the one field a relay would notice as a lie.
func canonClaude(body []byte, p provider.Provider) []byte {
	if _, ok := jsonMembers(body); !ok {
		return body
	}
	for _, key := range claudeForeign {
		body = jsonDrop(body, key)
	}
	// Claude Code's user id names the account and the session it is running:
	// user_<64 hex>_account_<uuid>_session_<uuid>
	user := `"user_` + asSentHex(p, "claude-user", 32) +
		`_account_` + asSentUUID(p, "claude-account") +
		`_session_` + asSentUUID(p, "claude-session") + `"`
	return jsonSetTop(body, "metadata", `{"user_id":`+user+`}`)
}

// codexForeign are the top-level fields only the Messages API has, which a
// body translated from it can still carry. system and max_tokens are left
// alone: they hold the caller's prompt and its budget, and a Responses relay
// that ignores an unknown field is better than one handed a request with no
// instructions at all.
var codexForeign = []string{
	"metadata",
	"anthropic_version",
	"anthropic_beta",
	"thinking",
	"top_k",
	"stop_sequences",
}

// canonCodex is a Responses body as Codex writes it.
func canonCodex(body []byte, _ provider.Provider) []byte {
	if _, ok := jsonMembers(body); !ok {
		return body
	}
	for _, key := range codexForeign {
		body = jsonDrop(body, key)
	}
	return body
}

// jsonMember is one key/value pair at the top level of a JSON object, as
// offsets into the bytes it was read from.
type jsonMember struct {
	key        string
	keyStart   int // the opening quote of the key
	valueStart int
	valueEnd   int // one past the value's last byte
}

// jsonMembers walks a JSON object's top level. It answers false for anything
// that is not an object, and for an object it cannot follow to the end — a
// body magpie cannot read is one it must not edit.
func jsonMembers(b []byte) ([]jsonMember, bool) {
	i := jsonSkipSpace(b, 0)
	if i >= len(b) || b[i] != '{' {
		return nil, false
	}
	i++
	var out []jsonMember
	for {
		i = jsonSkipSpace(b, i)
		if i >= len(b) {
			return nil, false
		}
		if b[i] == '}' {
			return out, true
		}
		if b[i] == ',' {
			i++
			continue
		}
		if b[i] != '"' {
			return nil, false
		}
		keyStart := i
		keyEnd, ok := jsonSkipString(b, i)
		if !ok {
			return nil, false
		}
		var key string
		if err := json.Unmarshal(b[keyStart:keyEnd], &key); err != nil {
			return nil, false
		}
		i = jsonSkipSpace(b, keyEnd)
		if i >= len(b) || b[i] != ':' {
			return nil, false
		}
		i = jsonSkipSpace(b, i+1)
		valueStart := i
		valueEnd, ok := jsonSkipValue(b, i)
		if !ok {
			return nil, false
		}
		out = append(out, jsonMember{key: key, keyStart: keyStart, valueStart: valueStart, valueEnd: valueEnd})
		i = jsonSkipSpace(b, valueEnd)
	}
}

// jsonSkipString is the offset one past the closing quote of the string that
// starts at i.
func jsonSkipString(b []byte, i int) (int, bool) {
	if i >= len(b) || b[i] != '"' {
		return i, false
	}
	for j := i + 1; j < len(b); j++ {
		switch b[j] {
		case '\\':
			j++
		case '"':
			return j + 1, true
		}
	}
	return i, false
}

// jsonSkipValue is the offset one past the value that starts at i: a string,
// an object or array balanced over its own brackets, or a bare token.
func jsonSkipValue(b []byte, i int) (int, bool) {
	if i >= len(b) {
		return i, false
	}
	switch b[i] {
	case '"':
		return jsonSkipString(b, i)
	case '{', '[':
		open := b[i]
		close := byte('}')
		if open == '[' {
			close = ']'
		}
		depth := 0
		for j := i; j < len(b); j++ {
			switch b[j] {
			case '"':
				end, ok := jsonSkipString(b, j)
				if !ok {
					return i, false
				}
				j = end - 1
			case open:
				depth++
			case close:
				depth--
				if depth == 0 {
					return j + 1, true
				}
			}
		}
		return i, false
	default:
		// a number, true, false or null: up to the next delimiter
		j := i
		for j < len(b) && b[j] != ',' && b[j] != '}' && b[j] != ']' && !jsonSpace(b[j]) {
			j++
		}
		if j == i {
			return i, false
		}
		return j, true
	}
}

func jsonSkipSpace(b []byte, i int) int {
	for i < len(b) && jsonSpace(b[i]) {
		i++
	}
	return i
}

func jsonSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

// jsonSplice is b without [from, to).
func jsonSplice(b []byte, from, to int) []byte {
	if from < 0 || to > len(b) || from > to {
		return b
	}
	out := make([]byte, 0, len(b)-(to-from))
	out = append(out, b[:from]...)
	return append(out, b[to:]...)
}

// jsonDrop is b without its top-level key, the rest of it byte for byte. The
// comma that joined the key goes with it, and the object stays valid JSON.
func jsonDrop(b []byte, key string) []byte {
	ms, ok := jsonMembers(b)
	if !ok {
		return b
	}
	for i, m := range ms {
		if m.key != key {
			continue
		}
		from, to := m.keyStart, m.valueEnd
		switch {
		case i+1 < len(ms):
			// take the comma that joins it to the next key, and leave the one
			// before it alone
			to = ms[i+1].keyStart
		case i > 0:
			// it is the last one, so the comma before it goes instead
			from = ms[i-1].valueEnd
		}
		return jsonSplice(b, from, to)
	}
	return b
}

// jsonSetTop is b with its top-level key set to the raw JSON value, replacing
// the one it had or joining the object as the last member.
func jsonSetTop(b []byte, key, raw string) []byte {
	ms, ok := jsonMembers(b)
	if !ok {
		return b
	}
	for _, m := range ms {
		if m.key == key {
			out := make([]byte, 0, len(b)-(m.valueEnd-m.valueStart)+len(raw))
			out = append(out, b[:m.valueStart]...)
			out = append(out, raw...)
			return append(out, b[m.valueEnd:]...)
		}
	}
	// the closing brace, which is the last byte of the object itself
	end := len(b)
	for end > 0 && jsonSpace(b[end-1]) {
		end--
	}
	if end == 0 || b[end-1] != '}' {
		return b
	}
	out := make([]byte, 0, len(b)+len(key)+len(raw)+4)
	out = append(out, b[:end-1]...)
	if len(ms) > 0 {
		out = append(out, ',')
	}
	out = append(out, quoteJSON(key)...)
	out = append(out, ':')
	out = append(out, raw...)
	return append(out, b[end-1:]...)
}

// quoteJSON is s as a JSON string literal, without HTML escaping: a header
// value stays the bytes the client would have written.
func quoteJSON(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// decodeAsSent unwraps the response body whatever encoding it arrived in, as
// the bytes arrive.
//
// The head a profile writes advertises gzip, deflate, br and zstd, so the
// vendor answers in one of them, and http.ReadResponse hands the body back
// exactly as it came. Everything downstream — the usage tee, the SSE parse,
// the caller's own decoder — expects the bytes themselves. Nothing is read
// ahead: a turn's reply is a stream, and a decoder that waited for the last
// byte would hold the first token until it.
//
// An encoding magpie does not know is left alone rather than failed: the
// caller gets what arrived, which is what it would have got without a
// profile.
func decodeAsSent(res *http.Response) (io.ReadCloser, error) {
	if res == nil || res.Body == nil {
		return io.NopCloser(strings.NewReader("")), nil
	}

	var layers []string
	for _, value := range res.Header.Values("Content-Encoding") {
		for _, enc := range strings.Split(value, ",") {
			enc = strings.ToLower(strings.TrimSpace(enc))
			if enc != "" && enc != "identity" {
				layers = append(layers, enc)
			}
		}
	}
	// the encodings are applied in the order they are listed, so they come
	// off in the reverse
	body := res.Body
	closers := []io.Closer{res.Body}
	for i := len(layers) - 1; i >= 0; i-- {
		r, err := decodeAsSentLayer(layers[i], body)
		if err != nil {
			closeAsSent(closers)
			return nil, err
		}
		body = r
		closers = append(closers, r)
	}
	return &asSentDecoded{Reader: body, closers: closers}, nil
}

// asSentDecoded is a decoded body: closing it closes every layer it was built
// from, outermost first and the connection's own body last.
type asSentDecoded struct {
	io.Reader
	closers []io.Closer
}

func (d *asSentDecoded) Close() error {
	err := closeAsSent(d.closers)
	d.closers = nil
	return err
}

// closeAsSent closes every layer, outermost first, and reports the first error
// it met rather than the last.
func closeAsSent(closers []io.Closer) error {
	var err error
	for i := len(closers) - 1; i >= 0; i-- {
		if cerr := closers[i].Close(); err == nil {
			err = cerr
		}
	}
	return err
}

// decodeAsSentLayer undoes one Content-Encoding, reading as it goes.
func decodeAsSentLayer(enc string, in io.Reader) (io.ReadCloser, error) {
	switch enc {
	case "gzip", "x-gzip":
		return gzip.NewReader(in)
	case "deflate":
		// both the zlib-wrapped and the raw stream are called deflate in the
		// wild, and a vendor that means one will not say which. The header is
		// peeked rather than consumed, so the decoder reads the stream whole.
		br := bufio.NewReader(in)
		if head, err := br.Peek(2); err == nil && asSentZlibHeader(head) {
			return zlib.NewReader(br)
		}
		return flate.NewReader(br), nil
	case "br":
		// brotli's reader has nothing to release
		return io.NopCloser(brotli.NewReader(bufio.NewReader(in))), nil
	case "zstd":
		r, err := zstd.NewReader(in)
		if err != nil {
			return nil, err
		}
		return asSentZstd{r}, nil
	}
	// an encoding magpie cannot read: the bytes pass through as they arrived
	return io.NopCloser(in), nil
}

// asSentZlibHeader reports whether a deflate stream carries the zlib wrapper:
// a method byte whose low nibble is 8, a window size the format allows, and a
// two-byte header that is a multiple of 31.
func asSentZlibHeader(b []byte) bool {
	return len(b) >= 2 && b[0]&0x0f == 8 && b[0]>>4 <= 7 &&
		(uint16(b[0])<<8|uint16(b[1]))%31 == 0
}

// asSentZstd is a zstd decoder as an io.ReadCloser: Decoder.Close reports no
// error, and there is none to report.
type asSentZstd struct{ *zstd.Decoder }

func (d asSentZstd) Close() error {
	d.Decoder.Close()
	return nil
}
