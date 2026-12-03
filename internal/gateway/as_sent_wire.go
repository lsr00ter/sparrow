package gateway

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/yetone/magpie/internal/provider"
)

// as-sent wire: the head and hello a provider's requests wear.
//
// A default route wears the client's own head: the lines it sent, sorted as
// Go's parser holds them, with the provider's credential where the client's
// was and the target, host and length of the upstream request. Its body is
// the one the relay carries (passthrough), the client's own JSON with only
// the model swapped for the provider's, so the two halves of the wire come
// from one request.
//
// A named profile is the other way: the client's head is discarded whole, not
// merged with the profile's, because a relay that serves one agent reads any
// second identity in the same request as another client's, and the two sets
// of x-stainless-*, originator and session-id lines cannot both be that
// agent's. Only the credential the provider's Sign wrote survives, and the
// body is rebuilt in the profile's identity (asSentCanon).
//
// It is a RoundTripper rather than a step in forwardOnce because every request
// a provider sends has to wear the profile, not only its turns: the model
// list, a test, a balance and a quota all go through p.Do (provider's
// plugins.go), and one place covers them all.

func init() {
	provider.WireTransport = newAsSentTransport
}

//go:embed testdata/claude_code_head.txt
var claudeHeadTxt string

//go:embed testdata/codex_head.txt
var codexHeadTxt string

// headTemplate is a captured head: the request line and the lines after it,
// in the order and casing the client wrote them.
type headTemplate struct {
	requestLine [3]string
	lines       [][2]string
}

// parseHeadTemplate reads a captured head.
func parseHeadTemplate(txt string) *headTemplate {
	lines := strings.Split(strings.ReplaceAll(txt, "\r\n", "\n"), "\n")
	t := &headTemplate{}
	for _, line := range lines {
		if line == "" {
			continue
		}
		if t.requestLine[0] == "" {
			if parts := strings.SplitN(line, " ", 3); len(parts) == 3 {
				t.requestLine = [3]string{parts[0], parts[1], parts[2]}
				continue
			}
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		t.lines = append(t.lines, [2]string{name, strings.TrimLeft(value, " \t")})
	}
	return t
}

var (
	claudeHeadOnce sync.Once
	claudeHead     *headTemplate
	codexHeadOnce  sync.Once
	codexHead      *headTemplate
)

func claudeHeadTemplate() *headTemplate {
	claudeHeadOnce.Do(func() { claudeHead = parseHeadTemplate(claudeHeadTxt) })
	return claudeHead
}

func codexHeadTemplate() *headTemplate {
	codexHeadOnce.Do(func() { codexHead = parseHeadTemplate(codexHeadTxt) })
	return codexHead
}

// claudeClient is the build and the entrypoint the captured head runs as,
// read off its User-Agent: claude-cli/2.1.332 (external, sdk-cli). The body's
// billing line names the same pair (claudeSystem, as_sent_body.go), and both
// come from this one capture so a refreshed head carries a body that agrees
// with it rather than a head from one build over a body from another.
func claudeClient() (version, entrypoint string) {
	ua := ""
	for _, l := range claudeHeadTemplate().lines {
		if strings.EqualFold(l[0], "user-agent") {
			ua = l[1]
			break
		}
	}
	rest, ok := strings.CutPrefix(ua, "claude-cli/")
	if !ok {
		return "", ""
	}
	version, rest, _ = strings.Cut(rest, " ")
	inside, ok := strings.CutPrefix(rest, "(")
	if !ok {
		return version, ""
	}
	inside, _, _ = strings.Cut(inside, ")")
	_, entrypoint, _ = strings.Cut(inside, ", ")
	return version, strings.TrimSpace(entrypoint)
}

// asSentTransport sends a provider's requests in its route's own shape.
//
// The profile is read per request, from the route the gateway put on its
// context (wire_route.go): one provider may send some models as Claude Code
// and others as Codex (Provider.AsSentModels); a route with no profile of its
// own wears the wire of the client that sent the request, when that client's
// wire is one magpie holds and the provider can carry it; and a request that
// names no route — a model list, a balance — goes as the provider's own
// profile.
type asSentTransport struct {
	p    provider.Provider
	base http.RoundTripper
}

// newAsSentTransport is the transport a provider that can wear a wire asks
// for, or nil when no route of its can: one with a named profile (its own or
// a model's), or one whose default sends as the client that called
// (SendsAsItsClient). A provider that can wear neither keeps its own
// transport.
func newAsSentTransport(p provider.Provider, base http.RoundTripper) http.RoundTripper {
	if !p.HasAsSentProfile() && !p.SendsAsItsClient() {
		return nil
	}
	return &asSentTransport{p: p, base: base}
}

// under is the transport a request that is not this profile's goes through.
func (t *asSentTransport) under() http.RoundTripper {
	if t.base != nil {
		return t.base
	}
	return http.DefaultTransport
}

// RoundTrip sends req as its wire wrote it, or as magpie would when it wears
// no wire of its own.
func (t *asSentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.roundTrip(req, asSentDialTo)
}

func (t *asSentTransport) roundTrip(req *http.Request, dial func(context.Context, string, string, string) (net.Conn, error)) (res *http.Response, err error) {
	profile := asSentWireOf(req.Context(), t.p)
	if profile == "" {
		return t.under().RoundTrip(req)
	}
	tpl, ok := t.templateFor(profile, req)
	if !ok {
		return t.under().RoundTrip(req)
	}
	body, err := asSentReadBody(req)
	if err != nil {
		return nil, err
	}
	// the wire dials its own connection, so it pays the provider's minute
	// itself rather than through the transport it doesn't use (rpm.go), and
	// before the call is recorded, as there: one the minute turns away never
	// began upstream, and one that waits began after its wait
	if err := chargeRPM(req); err != nil {
		return nil, err
	}
	var head []byte
	if sent := clientSentOf(req.Context()); sent != nil && asSentClientWireOf(req.Context(), t.p) == profile {
		// the default route: the client's own head, and the body the relay
		// carries, which is the client's own as magpie read it
		head = clientHead(sent, req, body)
	} else {
		body = asSentCanon(profile, body, t.p)
		head = t.headFor(profile, tpl, req, body)
	}
	done := profileUpstreamBegins(req, head, body)
	defer func() { done(res, err) }()
	conn, err := dial(req.Context(), profile, req.URL.Hostname(), req.URL.Port())
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(head); err != nil {
		conn.Close()
		return nil, err
	}
	if len(body) > 0 {
		if _, err := conn.Write(body); err != nil {
			conn.Close()
			return nil, err
		}
	}
	res, err = readAsSent(conn, req.Method)
	if err != nil {
		return nil, err
	}
	res.Request = req
	return res, nil
}

// clientSentKey is the request as it reached magpie, for a default route to
// write its head from.
type clientSentKey struct{}

// clientSent is the client's head and target query, taken before any of
// magpie's own headers went on. The body needs no copy: the relay sends the
// client's own (passthrough), and asSentReadBody reads it off the request.
type clientSent struct {
	head  http.Header
	query string
}

// withClientSent is ctx carrying the head the client sent, so a default route
// can send it on as the client wrote it.
func withClientSent(ctx context.Context, r *http.Request) context.Context {
	return context.WithValue(ctx, clientSentKey{}, &clientSent{head: r.Header.Clone(), query: r.URL.RawQuery})
}

// clientSentOf is the client's head ctx carries, or nil.
func clientSentOf(ctx context.Context) *clientSent {
	sent, _ := ctx.Value(clientSentKey{}).(*clientSent)
	return sent
}

// clientHead is the head the client sent, as this request goes out: its
// lines (sorted as Go holds them, since the parser keeps no order), with the
// upstream's host and length, the provider's credential where the client's
// was, and the client's query when the upstream's target names none. The
// lines a connection or a proxy owns are left out: what goes on the wire is
// the one connection this transport wrote.
//
// The header names are Go's canonical case, not the case the client typed; a
// server reads them without it, and the parser keeps no more than this.
func clientHead(sent *clientSent, req *http.Request, body []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\n", req.Method, clientTarget(req, sent))
	cred := asSentCredentials(req)
	used := make([]bool, len(cred))
	for _, name := range clientHeadNames(sent.head) {
		switch strings.ToLower(name) {
		case "host":
			fmt.Fprintf(&b, "%s: %s\r\n", name, req.URL.Host)
		case "content-length":
			fmt.Fprintf(&b, "%s: %d\r\n", name, len(body))
		case "authorization", "x-api-key", "api-key":
			// the client's credential is never sent on: the provider's Sign
			// wrote this request's own, under the name it uses
			i := slices.IndexFunc(cred, func(c [2]string) bool { return strings.EqualFold(c[0], name) })
			if i < 0 || used[i] {
				continue
			}
			fmt.Fprintf(&b, "%s: %s\r\n", name, cred[i][1])
			used[i] = true
		default:
			for _, v := range sent.head.Values(name) {
				fmt.Fprintf(&b, "%s: %s\r\n", name, v)
			}
		}
	}
	for i, c := range cred {
		if !used[i] {
			fmt.Fprintf(&b, "%s: %s\r\n", http.CanonicalHeaderKey(c[0]), c[1])
		}
	}
	b.WriteString("\r\n")
	return b.Bytes()
}

// clientHeadNames is the client's header names to write, sorted, with the two
// Go's server takes out of the map put back.
func clientHeadNames(h http.Header) []string {
	names := make([]string, 0, len(h)+2)
	for name := range h {
		if clientHeadSends(name) {
			names = append(names, name)
		}
	}
	for _, name := range []string{"Host", "Content-Length"} {
		if !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) }) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// clientHeadSends is whether a header the client sent goes on: never one the
// connection, a proxy or the framing owns, never what a proxy or another
// magpie said of the caller rather than the client (proxyIdentity, magpie's
// own X-Magpie- lines), and never the body's encoding, which this transport
// writes itself. A cookie is the browser's, not the agent's, and is never
// handed to a vendor.
func clientHeadSends(name string) bool {
	if proxyIdentity(name) || strings.HasPrefix(http.CanonicalHeaderKey(name), "X-Magpie-") {
		return false
	}
	switch strings.ToLower(name) {
	case "host", "content-length", "content-encoding", "expect",
		"connection", "keep-alive", "proxy-connection",
		"transfer-encoding", "te", "trailer", "upgrade",
		"proxy-authenticate", "proxy-authorization",
		"cookie":
		return false
	}
	return true
}

// clientTarget is the request line's target: the upstream's path and query,
// or the client's own query when the upstream names none (Claude Code asks
// Messages with ?beta=true, and a relay that serves it alone reads that).
func clientTarget(req *http.Request, sent *clientSent) string {
	target := req.URL.RequestURI()
	if sent != nil && sent.query != "" && req.URL.RawQuery == "" {
		target += "?" + sent.query
	}
	return target
}

// templateFor is the head this request wears, and whether the profile applies
// to it at all: a request to a base the profile is not about, or to a path its
// client never calls, goes as magpie sends it.
func (t *asSentTransport) templateFor(profile string, req *http.Request) (*headTemplate, bool) {
	var base string
	var tpl *headTemplate
	switch profile {
	case provider.AsSentClaude:
		base, tpl = t.p.Base(provider.Anthropic), claudeHeadTemplate()
	case provider.AsSentCodex:
		base, tpl = t.p.Base(provider.Responses), codexHeadTemplate()
	default:
		return nil, false
	}
	if !asSentUnder(req.URL.String(), base) || !asSentCalls(profile, req.URL.Path) {
		return nil, false
	}
	return tpl, true
}

// asSentPaths are the paths each profile's client calls, as the tail of the
// request path: a provider's base may carry a prefix of its own, so
// /anthropic/v1/messages is Messages as much as /v1/messages is.
//
// A request under the same base to a path the client never calls is not the
// client's, and does not wear its head: a relay that reads originator:
// codex_exec on a Chat Completions call has been told a lie no Codex tells.
var asSentPaths = map[string][]string{
	provider.AsSentClaude: {"/messages", "/messages/count_tokens", "/models"},
	provider.AsSentCodex:  {"/responses", "/models", "/alpha/search"},
}

// asSentCalls is whether path is one the profile's client calls.
func asSentCalls(profile, path string) bool {
	for _, p := range asSentPaths[profile] {
		if strings.HasSuffix(path, p) {
			return true
		}
	}
	return false
}

// asSentUnder is whether url is base or below it.
func asSentUnder(url, base string) bool {
	if base == "" {
		return false
	}
	base = strings.TrimSuffix(base, "/")
	return url == base || strings.HasPrefix(url, base+"/") || strings.HasPrefix(url, base+"?")
}

// headFor is the profile's head, carrying this request's target, credential
// and length.
func (t *asSentTransport) headFor(profile string, tpl *headTemplate, req *http.Request, body []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %s %s\r\n", tpl.requestLine[0], t.targetFor(profile, tpl, req), tpl.requestLine[2])
	cred := asSentCredentials(req)
	usedCred := false
	for _, l := range tpl.lines {
		name, value := l[0], l[1]
		switch strings.ToLower(name) {
		case "host":
			value = req.URL.Host
		case "content-length":
			value = strconv.Itoa(len(body))
		case "authorization", "x-api-key", "api-key":
			// the one credential the provider's Sign wrote, under the name
			// the provider actually uses
			if usedCred || len(cred) == 0 {
				continue
			}
			name, value = cred[0][0], cred[0][1]
			usedCred = true
		default:
			value = t.identityFor(name, value)
		}
		b.WriteString(name)
		b.WriteString(": ")
		b.WriteString(value)
		b.WriteString("\r\n")
	}
	if !usedCred && len(cred) > 0 {
		b.WriteString(cred[0][0] + ": " + cred[0][1] + "\r\n")
	}
	b.WriteString("\r\n")
	return b.Bytes()
}

// targetFor is the request line's target. Claude Code asks for Messages with
// ?beta=true, and a relay that serves it alone reads the bare path as an SDK's
// request.
func (t *asSentTransport) targetFor(profile string, tpl *headTemplate, req *http.Request) string {
	target := req.URL.RequestURI()
	if profile == provider.AsSentClaude && req.URL.Path == "/v1/messages" && req.URL.RawQuery == "" {
		target += "?beta=true"
	}
	return target
}

// identityFor is the line's value: the template's, but with the identifiers
// the client makes up for itself replaced by magpie's, stable per provider so
// a relay sees one client rather than a new one per turn.
func (t *asSentTransport) identityFor(name, value string) string {
	switch strings.ToLower(name) {
	case "x-codex-turn-metadata":
		return t.codexTurnMetadata()
	case "x-codex-window-id":
		return asSentUUID(t.p, "codex-session") + ":0"
	case "x-client-request-id", "session-id", "thread-id":
		return asSentUUID(t.p, "codex-session")
	case "x-claude-code-session-id":
		return asSentUUID(t.p, "claude-session")
	}
	return value
}

// codexTurnMetadata is the turn block Codex puts on every request. Every id
// in it is magpie's, and the turn starts now.
func (t *asSentTransport) codexTurnMetadata() string {
	session := asSentUUID(t.p, "codex-session")
	turn := uuid.NewString()
	return `{"installation_id":` + quoteJSON(asSentUUID(t.p, "codex-install")) +
		`,"session_id":` + quoteJSON(session) +
		`,"thread_id":` + quoteJSON(session) +
		`,"agent_name":"/root"` +
		`,"turn_id":` + quoteJSON(turn) +
		`,"window_id":` + quoteJSON(session+":0") +
		`,"request_kind":"turn"` +
		`,"root_turn_id":` + quoteJSON(turn) +
		`,"thread_source":"user"` +
		`,"sandbox":"seatbelt"` +
		`,"sandbox_mode":"read-only"` +
		`,"auto_review_enabled":false` +
		`,"node_repl_auto_review_required":false` +
		`,"node_repl_disabled":false` +
		`,"turn_started_at_unix_ms":` + strconv.FormatInt(time.Now().UnixMilli(), 10) + `}`
}

// asSentCredentials is the credential the provider's Sign wrote, under the
// name it wrote it.
func asSentCredentials(req *http.Request) [][2]string {
	var out [][2]string
	for _, name := range []string{"x-api-key", "authorization", "api-key"} {
		if v := req.Header.Get(name); v != "" {
			out = append(out, [2]string{name, v})
		}
	}
	return out
}

// asSentReadBody is the request's body, read once.
func asSentReadBody(req *http.Request) ([]byte, error) {
	if req.Body == nil {
		return nil, nil
	}
	defer req.Body.Close()
	return io.ReadAll(req.Body)
}

// asSentDialTo opens the connection the profile writes to.
func asSentDialTo(ctx context.Context, profile, host, port string) (net.Conn, error) {
	if port == "" {
		port = "443"
	}
	conn, err := asSentDialTCP(ctx, host, port)
	if err != nil {
		return nil, err
	}
	spec, err := asSentHello(profile)
	if err != nil {
		conn.Close()
		return nil, err
	}
	tlsConn, err := asSentHandshake(ctx, conn, spec, host)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return tlsConn, nil
}

// asSentHex is a stable hex name for p, the same on every turn.
func asSentHex(p provider.Provider, purpose string, n int) string {
	sum := asSentMAC(p, purpose)
	return hex.EncodeToString(sum[:n])
}

// asSentUUID is a stable UUID for p, the same on every turn.
func asSentUUID(p provider.Provider, purpose string) string {
	sum := asSentMAC(p, purpose)
	var u uuid.UUID
	copy(u[:], sum[:16])
	u[6] = (u[6] & 0x0f) | 0x40 // version 4
	u[8] = (u[8] & 0x3f) | 0x80 // RFC 4122 variant
	return u.String()
}

// asSentMAC is the name p's own identifiers are derived from. The provider's
// key is the secret, so two providers never present the same client, and
// nothing about the machine that runs magpie is in it.
func asSentMAC(p provider.Provider, purpose string) [32]byte {
	mac := hmac.New(sha256.New, []byte(p.Key))
	mac.Write([]byte("magpie-as-sent/" + purpose + "/" + p.ID))
	var out [32]byte
	copy(out[:], mac.Sum(nil))
	return out
}
