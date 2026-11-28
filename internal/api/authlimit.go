package api

// A limit on failed calls: an address that keeps presenting a wrong token, grant or signature is refused for the rest of the minute, before anything is checked.

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/zystem/blobgate/internal/metrics"
)

// authAddresses is how many addresses are counted at once: the memory of the limit is bounded whatever the number of callers.
const authAddresses = 10000

type authCount struct {
	n     int
	until time.Time // the end of the minute that began with the first failure
}

type authLimiter struct {
	max int // failures an address may have in a minute; 0 or less: no limit
	mu  sync.Mutex
	m   map[string]authCount
}

// callerOf is what failures are counted by: the address the connection comes from (never a header that the caller writes: behind an ingress the limit is the ingress's work), an IPv6 address
// by its /64.
func callerOf(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	a = a.Unmap().WithZone("")
	if a.Is6() {
		if p, err := a.Prefix(64); err == nil {
			return p.String()
		}
	}
	return a.String()
}

// wait is how long the caller is still refused; 0: it is not.
func (l *authLimiter) wait(who string, now time.Time) time.Duration {
	if l.max <= 0 {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	c, ok := l.m[who]
	if !ok || c.n < l.max || !now.Before(c.until) {
		return 0
	}
	return c.until.Sub(now)
}

// fail counts a failure and says whether it is the one that reaches the limit.
func (l *authLimiter) fail(who string, now time.Time) bool {
	if l.max <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	c, ok := l.m[who]
	if !ok || !now.Before(c.until) {
		if !ok && len(l.m) >= authAddresses {
			l.makeRoom(now)
		}
		c = authCount{until: now.Add(time.Minute)}
	}
	c.n++
	l.m[who] = c
	return c.n == l.max
}

// makeRoom drops the counts whose minute is over, and then any of the others until a tenth of the places is free: a full table is gone through once for many new addresses, not for each.
func (l *authLimiter) makeRoom(now time.Time) {
	for k, c := range l.m {
		if !now.Before(c.until) {
			delete(l.m, k)
		}
	}
	for k := range l.m {
		if len(l.m) <= authAddresses-authAddresses/10 {
			return
		}
		delete(l.m, k)
	}
}

// refusedFor says whether the caller has failed too often, and sets Retry-After when it has; the answer itself is the door's.
func (s *Server) refusedFor(w http.ResponseWriter, r *http.Request) bool {
	d := s.auths.wait(callerOf(r), s.cfg.Now())
	if d <= 0 {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(int((d+time.Second-1)/time.Second)))
	metrics.Refused("auth_limit")
	return true
}

// tooMany is refusedFor with the answer of the core, the admin and the shim ports.
func (s *Server) tooMany(w http.ResponseWriter, r *http.Request) bool {
	if !s.refusedFor(w, r) {
		return false
	}
	problem(w, 429, "too_many_failures", "too many calls from this address were refused for a wrong token or signature: wait and try again")
	return true
}

// authFailed counts a call that presented a credential that is not right.
func (s *Server) authFailed(r *http.Request) {
	who := callerOf(r)
	if s.auths.fail(who, s.cfg.Now()) {
		s.log.Warn("too many failed calls from an address: its calls are refused until the minute is over", "address", who)
	}
}

// adminOK checks the admin token of a call; the refusal is written here.
func (s *Server) adminOK(w http.ResponseWriter, r *http.Request) bool {
	if s.tooMany(w, r) {
		return false
	}
	token := bearer(r)
	if len(s.cfg.AdminToken) >= 16 && equal(token, s.cfg.AdminToken) {
		return true
	}
	if token != "" {
		s.authFailed(r)
	}
	problem(w, 401, "unauthorized", "the admin token is wrong or none")
	return false
}
