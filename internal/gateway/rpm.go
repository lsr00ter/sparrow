package gateway

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// A provider's MaxRPM (coeo91 on Discord: OpenRouter's free models take 20
// requests a minute, which a limit at once of 1 doesn't keep to) is how
// many requests each of its keys or accounts — a candidate's who(), as for
// MaxConcurrency — sends the vendor in any 60 seconds. Its ProviderRPM is
// how many all of them together send: a provider with ten keys under a
// MaxRPM of 10 would otherwise send 100 a minute. Every request that
// goes out counts: each try of the forward loop (a retry, the next key or
// account, a fallback), each request a try makes on the way (a second ask
// after the vendor refused a beta or a shape), and the gateway's own asks
// of the provider (count_tokens, System One's decisions, embeddings,
// drawing, video and search). One more waits until the oldest of the
// minute is a minute old: in the order they came, and never longer than
// rpmWait (2 minutes, or the provider's QueueWait when that is shorter).
// One that would wait longer is turned away at once with a 429 whose
// Retry-After is when it could go; one whose agent goes away while it
// waits gives its place back and is never sent.
//
// A try waits for room in the minute after it has its slot at once
// (concurrency.go), right before it is sent, so the time the minute counts
// is when it really goes. Like a full lane, a key or account with no room
// in the minute gives way to another of its provider's, or of its routing
// group, that has room now (laneMate).
//
// The count is kept as each request's time to go, past and to come: room
// is there when fewer than the limit fall in the last minute, and else the
// next goes a minute after the limit-th from the end. Times only grow, so
// the list stays in order; one taken back (its agent gone) only leaves
// more room. Nothing waits while holding rpms.mu.

// rpmWindow is the rolling window MaxRPM counts over; tests shorten it.
var rpmWindow = time.Minute

// rpmSlack is added to the window. A request is counted when it starts to
// go, but the vendor counts it when it arrives: the first on a connection
// arrives later than the next ones by its dial and TLS handshake, so with
// the bare window the vendor could see one more than the limit in its own
// minute (TestMaxRPMWaitsForRoomInTheMinute went red under CI load, and
// does every time when the first is held 150ms on its way).
var rpmSlack = time.Second

// rpmSpan is how long a request counted stays counted.
func rpmSpan() time.Duration { return rpmWindow + rpmSlack }

// rpmLongest is the longest a request waits for room in the minute when
// the provider's QueueWait isn't shorter; tests shorten it.
var rpmLongest = 2 * time.Minute

// rpmNow is the clock the minute is read on, and rpmTimer the timer a
// request waits for room on; tests hold both, so what they check doesn't
// rest on how fast a loaded machine gets to it (#1791).
var (
	rpmNow   = time.Now
	rpmTimer = func(d time.Duration) (<-chan time.Time, func() bool) {
		t := time.NewTimer(d)
		return t.C, t.Stop
	}
)

// rpms are the times of the requests of each key or account with a MaxRPM.
type rpms struct {
	mu sync.Mutex
	m  map[string][]time.Time
}

// errRPM turns a request away that would wait longer than it may for room
// in the minute: after is how long until it could go.
type errRPM struct {
	limit int
	after time.Duration
	wait  time.Duration
}

func (e *errRPM) Error() string {
	return fmt.Sprintf("%d requests a minute is its limit, and the next could go in %.0fs, longer than a request waits (%.0fs)", e.limit, math.Ceil(e.after.Seconds()), e.wait.Seconds())
}

// retryAfter is e's Retry-After, in whole seconds, at least 1.
func (e *errRPM) retryAfter() string {
	return fmt.Sprint(max(int(math.Ceil(e.after.Seconds())), 1))
}

// rpmWait is how long a request to p waits for room in the minute at most.
func rpmWait(p provider.Provider) time.Duration {
	if w := time.Duration(p.QueueWait) * time.Second; w > 0 && w < rpmLongest {
		return w
	}
	return rpmLongest
}

// prune drops who's times a minute (and rpmSlack) old or older, at now.
func (l *rpms) prune(who string, now time.Time) []time.Time {
	ts := l.m[who]
	i := 0
	for i < len(ts) && !ts[i].After(now.Add(-rpmSpan())) {
		i++
	}
	ts = ts[i:]
	if len(ts) == 0 {
		delete(l.m, who)
		return nil
	}
	l.m[who] = ts
	return ts
}

// rpmPlace is one minute a request counts in as it goes: whose, and how
// many a minute they may send.
type rpmPlace struct {
	who   string
	limit int
}

// rpmProviderWho is the provider's own minute, the one all its keys and
// accounts count in: never a candidate's who(), which is the provider's id
// with a key's or an account's after it.
func rpmProviderWho(id string) string { return "rpm:" + id }

// rpmPlaces are the minutes a request to p for who counts in: its key or
// account's, and the provider's own across all of them.
func rpmPlaces(p provider.Provider, who string) []rpmPlace {
	places := []rpmPlace{{who: who, limit: p.RPMLimit()}}
	if n := p.ProviderRPMLimit(); n > 0 {
		places = append(places, rpmPlace{who: rpmProviderWho(p.ID), limit: n})
	}
	return places
}

// limited says whether any of places has a limit, so a provider with none
// never touches the clock or the map.
func limited(places []rpmPlace) bool {
	for _, p := range places {
		if p.limit > 0 {
			return true
		}
	}
	return false
}

// reserve takes places' next time to go, at most longest from now (0: no
// bound): now when every minute has room, else the latest of the times each
// says it must wait. The request is counted at that time in every minute it
// has a limit in; one turned away counts nowhere.
func (l *rpms) reserve(places []rpmPlace, longest time.Duration, now time.Time) (time.Time, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string][]time.Time{}
	}
	at, binding := now, rpmPlace{}
	for _, p := range places {
		if p.limit <= 0 {
			continue
		}
		ts := l.prune(p.who, now)
		if len(ts) < p.limit {
			continue
		}
		if t := ts[len(ts)-p.limit].Add(rpmSpan()); t.After(at) {
			at, binding = t, p
		}
	}
	if d := at.Sub(now); longest > 0 && d > longest {
		return time.Time{}, &errRPM{limit: binding.limit, after: d, wait: longest}
	}
	for _, p := range places {
		if p.limit > 0 {
			l.m[p.who] = append(l.m[p.who], at)
		}
	}
	return at, nil
}

// giveBack takes back a time to go that wasn't used, its agent gone.
func (l *rpms) giveBack(places []rpmPlace, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range places {
		if p.limit <= 0 {
			continue
		}
		ts := l.m[p.who]
		for i := len(ts) - 1; i >= 0; i-- {
			if ts[i].Equal(at) {
				l.m[p.who] = append(ts[:i:i], ts[i+1:]...)
				break
			}
		}
		if len(l.m[p.who]) == 0 {
			delete(l.m, p.who)
		}
	}
}

// wait waits for room in every minute of places and counts the request in
// them. It answers how long it waited, and an *errRPM, with nothing
// counted, when the wait would be longer than longest, or ctx's error when
// ctx ended first, its times given back. Places with a limit of 0 count
// nothing.
func (l *rpms) wait(ctx context.Context, places []rpmPlace, longest time.Duration) (time.Duration, error) {
	if !limited(places) {
		return 0, nil
	}
	now := rpmNow()
	at, err := l.reserve(places, longest, now)
	if err != nil {
		return 0, err
	}
	d := at.Sub(now)
	if d <= 0 {
		return 0, nil
	}
	defer notePhase(ctx, "rpm")()
	c, stop := rpmTimer(d)
	defer stop()
	select {
	case <-c:
		return d, nil
	case <-ctx.Done():
		// the wait ends before its place is given back, so once the place
		// is back nothing is left to send it
		stop()
		l.giveBack(places, at)
		return rpmNow().Sub(now), ctx.Err()
	}
}

// free says whether a request for places would go at once: no limit, or
// room in every minute.
func (l *rpms) free(places []rpmPlace) bool {
	if !limited(places) {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		return true
	}
	now := rpmNow()
	for _, p := range places {
		if p.limit > 0 && len(l.prune(p.who, now)) >= p.limit {
			return false
		}
	}
	return true
}

// used is how many requests of who's are counted in its minute now, to go
// or gone.
func (l *rpms) used(who string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		return 0
	}
	return len(l.prune(who, rpmNow()))
}

// rpmTicket, on a request's context, counts each request made with it
// against places' minutes as it goes out (rpmTransport), waiting at most
// longest (0: no bound). paid is a place the forward loop took already,
// which the first request uses; try marks the forward loop's ticket for
// provider id's try.
type rpmTicket struct {
	l       *rpms
	id      string
	try     bool
	who     string
	places  []rpmPlace
	longest time.Duration
	paid    atomic.Bool
}

type rpmKey struct{}

// meterWho is p's key or account as its limits count it: candidate.who for a
// provider not planned as a candidate.
func meterWho(p provider.Provider) string {
	switch {
	case p.Account != nil && p.Account.User != "":
		return candidate{p: p}.restKey()
	case p.Account == nil && p.Key != "":
		return candidate{p: p}.who()
	}
	return p.ID
}

// metered is ctx with requests made with it counted against p's MaxRPM
// for who, "" for p's own key or account, and against its ProviderRPM. One
// counted for who already is kept, and so is the forward loop's for a try
// of p: a try's own requests are counted against the key or account the try
// is of.
func (s *Server) metered(ctx context.Context, p provider.Provider, who string) context.Context {
	if p.RPMLimit() <= 0 && p.ProviderRPMLimit() <= 0 {
		return ctx
	}
	if who == "" {
		who = meterWho(p)
	}
	if t, ok := ctx.Value(rpmKey{}).(*rpmTicket); ok && (t.who == who || t.try && t.id == p.ID) {
		return ctx
	}
	return context.WithValue(ctx, rpmKey{}, &rpmTicket{l: &s.rpms, who: who, places: rpmPlaces(p, who), longest: rpmWait(p)})
}

// paidFor is ctx whose first request to who counts already: the
// forward loop waited for it. The ones the try makes after it (a second
// ask after the vendor refused a beta or a shape) wait as long as it
// takes: the try is under way, and turned away it would rest its key or
// account for nothing. That is never long, the minute's places to come
// being bounded by rpmWait.
func (s *Server) paidFor(ctx context.Context, p provider.Provider, who string) context.Context {
	t := &rpmTicket{l: &s.rpms, id: p.ID, try: true, who: who, places: rpmPlaces(p, who)}
	t.paid.Store(true)
	return context.WithValue(ctx, rpmKey{}, t)
}

// rpmTransport counts each request whose context has a ticket against its
// MaxRPM, and its provider's ProviderRPM, before it goes out, waiting for
// room in every minute it counts in.
type rpmTransport struct{ next http.RoundTripper }

func (t rpmTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := chargeRPM(r); err != nil {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, err
	}
	// its headers, both ways, for the call it is for (wire_headers.go)
	done := upstreamBegins(r, "")
	res, err := t.next.RoundTrip(r)
	done(res, err)
	return res, err
}

// chargeRPM waits for room in every minute r counts in, and counts it there:
// what rpmTransport does before it sends, for a request a wire dials itself
// (as_sent_wire.go), past this transport and the minute it keeps. A request
// with no ticket, or one the forward loop paid for already, waits for
// nothing.
func chargeRPM(r *http.Request) error {
	tk, ok := r.Context().Value(rpmKey{}).(*rpmTicket)
	if !ok || tk.paid.CompareAndSwap(true, false) {
		return nil
	}
	if _, err := tk.l.wait(r.Context(), tk.places, tk.longest); err != nil {
		var e *errRPM
		if errors.As(err, &e) {
			return fmt.Errorf("%s: %w", tk.who, err)
		}
		return err
	}
	return nil
}
