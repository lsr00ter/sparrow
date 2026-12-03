package gateway

import (
	"bufio"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf16"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/tidwall/gjson"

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
// gone, the client's two system blocks in front of the caller's prompt, and
// the account and session it names its own.
//
// The caller's system is deliberately kept. Dropping it would delete the
// caller's system prompt, which is the one field a relay would notice as a
// lie; Claude Code's own prompt is a third block, after its identity.
func canonClaude(body []byte, p provider.Provider) []byte {
	if _, ok := jsonMembers(body); !ok {
		return body
	}
	for _, key := range claudeForeign {
		body = jsonDrop(body, key)
	}
	body = claudeSystem(body)
	// Claude Code's user id names the account and the session it is running:
	// user_<64 hex>_account_<uuid>_session_<uuid>
	user := `"user_` + asSentHex(p, "claude-user", 32) +
		`_account_` + asSentUUID(p, "claude-account") +
		`_session_` + asSentUUID(p, "claude-session") + `"`
	return jsonSetTop(body, "metadata", `{"user_id":`+user+`}`)
}

// Claude Code opens its system with two blocks of its own, and the caller's
// prompt starts at the third: a billing line naming the build it runs and the
// entrypoint it runs as, then the sentence it says it is. A request wearing
// its head with another agent's body is the one shape a relay serving Claude
// Code alone reads as a second client's — the head names one build, the body
// none — which is why the profile owns both (provider's as_sent.go).
const (
	// claudeCLIIdentity is what a CLI run says it is.
	claudeCLIIdentity = "You are Claude Code, Anthropic's official CLI for Claude."
	// claudeSDKIdentity is what a run of Claude Code's SDK says: the
	// entrypoint this profile's captured head runs as (claude_code_head.txt,
	// sdk-cli).
	claudeSDKIdentity = "You are a Claude agent, built on Anthropic's Claude Agent SDK."
	// claudeSDKAgentIdentity is what a run inside the Agent SDK that still
	// calls itself the CLI says. magpie writes the other two; this one is
	// only recognised, so a body carrying it goes as it came.
	claudeSDKAgentIdentity = "You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK."
)

// claudeSystem is body with those two blocks in front of the caller's system,
// whatever shape the caller's came in: a block list, a string (a
// translation's instructions), or none at all. A body that already opens with
// both — Claude Code's own, relayed — is returned byte for byte, so a turn
// through two magpies, or a retry of one, sends the same request.
//
// The identity block carries no cache_control where Claude Code's own does: a
// breakpoint magpie adds is a fifth a caller may have used up already
// (Anthropic takes four), and a 5m one in front of the caller's 1h blocks is
// the order it turns away (claude_cache.go).
func claudeSystem(body []byte) []byte {
	version, entrypoint := claudeClient()
	if version == "" || entrypoint == "" {
		// a head magpie cannot read is a head it does not name in a body
		return body
	}
	identity := claudeCLIIdentity
	if entrypoint == "sdk-cli" {
		identity = claudeSDKIdentity
	}
	billing := `{"type":"text","text":` + quoteJSON(
		"x-anthropic-billing-header: cc_version="+version+"."+
			claudeFingerprint(claudeTurnText(body), version)+
			"; cc_entrypoint="+entrypoint+";") + `}`
	ident := `{"type":"text","text":` + quoteJSON(identity) + `}`
	sys := gjson.GetBytes(body, "system")
	switch {
	case sys.Type == gjson.String:
		blocks := []string{billing, ident}
		if words := claudePrompt(claudeWithoutIdentity(withoutBillingHeader(sys.Str))); words != "" {
			blocks = append(blocks, `{"type":"text","text":`+quoteJSON(words)+`}`)
		}
		return jsonSetTop(body, "system", "["+strings.Join(blocks, ",")+"]")
	case sys.IsArray():
		blocks := sys.Array()
		if len(blocks) > 0 && claudeLineOnly(blocks[0]) {
			if len(blocks) > 1 && claudeIdentityBlock(blocks[1]) {
				// Claude Code's own system, relayed as it wrote it
				return body
			}
			// its line names the build the caller runs, whose head this is:
			// it stays as it came
			raw := []string{blocks[0].Raw, ident}
			for _, b := range blocks[1:] {
				raw = append(raw, b.Raw)
			}
			return jsonSetTop(body, "system", "["+strings.Join(raw, ",")+`]`)
		}
		// a body magpie built from the IR folds the caller's system into one
		// block, line, sentence and prompt together: they are split back into
		// the three Claude Code sends, the block's breakpoint on the prompt
		words, mark := "", ""
		rest := blocks
		if len(blocks) > 0 && claudeBillingBlock(blocks[0]) {
			text := strings.TrimLeft(blocks[0].Get("text").Str, " \t\r\n")
			words = claudePrompt(claudeWithoutIdentity(withoutBillingHeader(text)))
			if cc := blocks[0].Get("cache_control"); cc.Exists() {
				mark = cc.Raw
			}
			rest = blocks[1:]
		} else if len(blocks) > 0 && claudeIdentityBlock(blocks[0]) {
			rest = blocks[1:]
		}
		raw := []string{billing, ident}
		if words != "" {
			block := `{"type":"text","text":` + quoteJSON(words)
			if mark != "" {
				block += `,"cache_control":` + mark
			}
			raw = append(raw, block+"}")
		}
		for _, b := range rest {
			raw = append(raw, b.Raw)
		}
		return jsonSetTop(body, "system", "["+strings.Join(raw, ",")+`]`)
	case sys.Type == gjson.Null:
		// no system at all: the client's two blocks are the prompt
		return jsonSetTop(body, "system", "["+billing+","+ident+`]`)
	}
	// a system that is neither text nor a list is one magpie cannot read
	return body
}

// claudePrompt is the caller's prompt out of what was around it, without the
// whitespace that separated it from the client's own blocks.
func claudePrompt(text string) string {
	return strings.TrimLeft(text, " \t\r\n")
}

// claudeBillingBlock is whether a system block opens with Claude Code's
// billing line.
func claudeBillingBlock(b gjson.Result) bool {
	return b.Get("type").Str == "text" &&
		strings.HasPrefix(strings.TrimSpace(b.Get("text").Str), "x-anthropic-billing-header:")
}

// claudeLineOnly is whether a system block is the billing line and nothing
// else, as Claude Code sends it.
func claudeLineOnly(b gjson.Result) bool {
	if !claudeBillingBlock(b) {
		return false
	}
	return claudePrompt(withoutBillingHeader(strings.TrimLeft(b.Get("text").Str, " \t\r\n"))) == ""
}

// claudeWithoutIdentity is text without Claude Code's sentence at its start.
// A body built from the IR carries the client's system as one string, the
// sentence and the prompt together, and the sentence is a block of its own
// here.
func claudeWithoutIdentity(text string) string {
	// the Agent SDK's longer sentence first: the CLI's is its prefix
	for _, s := range [...]string{claudeSDKAgentIdentity, claudeCLIIdentity, claudeSDKIdentity} {
		if rest, ok := strings.CutPrefix(text, s); ok {
			return rest
		}
	}
	return text
}

// claudeIdentityBlock is whether a system block is the sentence Claude Code
// says it is, in any of the three forms a build says it in.
func claudeIdentityBlock(b gjson.Result) bool {
	if b.Get("type").Str != "text" {
		return false
	}
	switch strings.TrimSpace(b.Get("text").Str) {
	case claudeCLIIdentity, claudeSDKIdentity, claudeSDKAgentIdentity:
		return true
	}
	return false
}

// claudeTurnText is the text the billing line's fingerprint is taken over:
// the first text block of the first user message that is the user's own words,
// the <system-reminder> blocks Claude Code wraps its context in left out. In
// magpie's captures that is "say hi" (claude_code_compact_fork/1-turn.json,
// .382) and "Say done." (claude_subagents/general-purpose.json, .20b), and
// each body's own line carries the digits these give back.
func claudeTurnText(body []byte) string {
	for _, m := range gjson.GetBytes(body, "messages").Array() {
		if m.Get("role").Str != "user" {
			continue
		}
		content := m.Get("content")
		if content.Type == gjson.String {
			return content.Str
		}
		for _, part := range content.Array() {
			if part.Get("type").Str != "text" {
				continue
			}
			if text := part.Get("text").Str; !strings.HasPrefix(strings.TrimSpace(text), "<system-reminder>") {
				return text
			}
		}
		return ""
	}
	return ""
}

// claudeFingerprintSalt is what Claude Code hashes into the three hex digits
// its billing line carries after the version.
const claudeFingerprintSalt = "59cf53e54c78"

// claudeFingerprint is those three digits: the start of the SHA-256 of the
// salt, the 5th, 8th and 21st UTF-16 units of the turn's text ('0' where the
// text is shorter, as JavaScript's indexing gives them) and the version. A
// relay that reads the line reads a build number; one that recomputes it
// reads the turn's own text back, and a line whose digits are not this text's
// is a line another turn's — which is the tell this is here to leave.
func claudeFingerprint(messageText, version string) string {
	units := utf16.Encode([]rune(messageText))
	var sampled [3]uint16
	for i, at := range [...]int{4, 7, 20} {
		sampled[i] = '0'
		if at < len(units) {
			sampled[i] = units[at]
		}
	}
	sum := sha256.Sum256([]byte(claudeFingerprintSalt + string(utf16.Decode(sampled[:])) + version))
	return hex.EncodeToString(sum[:])[:3]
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
