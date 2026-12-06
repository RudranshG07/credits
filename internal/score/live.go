package score

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// ErrBadURL means the text is not an http or https service URL.
var ErrBadURL = errors.New("not a service URL: pass the full http or https address")

// ErrPrivate means the URL points at a private or local address.
var ErrPrivate = errors.New("that address is private or local, so it cannot be checked")

// ErrNoScore means the service is not scored and live checks are off.
var ErrNoScore = errors.New("no score for that URL yet")

// SafeTransport refuses to connect to private, loopback, link-local and
// carrier-grade NAT addresses. The check runs on the resolved address, so a
// user-supplied URL cannot reach the server's own network, even through DNS.
func SafeTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	d := &net.Dialer{Timeout: 8 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		if ip := net.ParseIP(host); ip == nil || !PublicIP(ip) {
			return errors.New("address not allowed")
		}
		return nil
	}}
	t.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) { return d.DialContext(ctx, "tcp4", addr) }
	return t
}

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// PublicIP reports whether ip is a normal internet address.
func PublicIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() &&
		!ip.IsUnspecified() && !cgnat.Contains(ip)
}

// NewLiveProber returns a prober for checks on demand, safe for URLs that
// come from anyone.
func NewLiveProber() *Prober {
	return &Prober{
		Client: &http.Client{Timeout: 10 * time.Second, Transport: SafeTransport(),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		PerHost: 2, NoHostCutoff: true,
	}
}

type liveEntry struct {
	at time.Time
	r  Report
}

// CleanURL validates and normalizes a service URL.
func CleanURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", ErrBadURL
	}
	u.Fragment = ""
	return u.String(), nil
}

// Check returns the score for any service URL. A service in the latest
// scan that was called is answered from the scan; anything else (not
// listed, or only sampled) is called now, graded, and cached for 30 minutes.
func (s *Store) Check(ctx context.Context, raw string) (Report, error) {
	return s.check(ctx, raw, false)
}

// Recheck calls the service now, even if the scan or a recent check
// already graded it. Disputes use it.
func (s *Store) Recheck(ctx context.Context, raw string) (Report, error) {
	return s.check(ctx, raw, true)
}

func (s *Store) check(ctx context.Context, raw string, force bool) (Report, error) {
	clean, err := CleanURL(raw)
	if err != nil {
		return Report{}, err
	}
	s.refresh()
	k := key(clean)
	s.mu.RLock()
	i, listed := s.byURL[k]
	var l Listing
	if listed {
		l = s.reports[i].Listing
		if !force && !s.reports[i].Probe.Skipped {
			r := s.reports[i]
			s.mu.RUnlock()
			return s.withFeedback(r), nil
		}
	}
	e, cached := s.live[k]
	c := s.ctx
	s.mu.RUnlock()
	if !force && cached && time.Since(e.at) < 30*time.Minute {
		return s.withFeedback(e.r), nil
	}
	if s.Prober == nil {
		return Report{}, ErrNoScore
	}
	if !listed {
		l = Listing{Resource: clean, Method: http.MethodGet}
	}
	pr := s.Prober.Probe(ctx, l)
	if pr.Status == http.StatusMethodNotAllowed && l.Method != http.MethodPost {
		alt := l
		alt.Method = http.MethodPost
		if p2 := s.Prober.Probe(ctx, alt); p2.Alive {
			pr, l = p2, alt
		}
	}
	if strings.HasPrefix(pr.Error, "refused:") {
		return Report{}, ErrPrivate
	}
	if !listed && len(pr.Accepts) > 0 {
		l.Description, l.PayTo = pr.Offer, pr.Accepts[0].PayTo
		for _, a := range pr.Accepts {
			l.Networks = append(l.Networks, a.Network)
		}
	}
	c.Now = time.Now()
	r := Grade(l, pr, c)
	r.Probe.Accepts = pr.Accepts
	s.mu.Lock()
	if s.live == nil {
		s.live = map[string]liveEntry{}
	}
	if len(s.live) > 20000 {
		s.live = map[string]liveEntry{}
	}
	s.live[k] = liveEntry{at: time.Now(), r: r}
	if listed && i < len(s.reports) && key(s.reports[i].Resource) == k {
		s.reports[i] = r // a sampled listing is now actually checked
	}
	s.mu.Unlock()
	return s.withFeedback(r), nil
}

// Accepts returns how a service says it can be paid, calling it if needed.
func (s *Store) Accepts(ctx context.Context, raw string) ([]Accept, error) {
	clean, err := CleanURL(raw)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	e, ok := s.live[key(clean)]
	s.mu.RUnlock()
	if ok && len(e.r.Probe.Accepts) > 0 && time.Since(e.at) < 30*time.Minute {
		return e.r.Probe.Accepts, nil
	}
	if s.Prober == nil {
		return nil, ErrNoScore
	}
	l := Listing{Resource: clean, Method: http.MethodGet}
	if r, ok := s.Lookup(clean); ok {
		l = r.Listing
	}
	pr := s.Prober.Probe(ctx, l)
	if len(pr.Accepts) == 0 && l.Method != http.MethodPost {
		l.Method = http.MethodPost
		pr = s.Prober.Probe(ctx, l)
	}
	if len(pr.Accepts) == 0 {
		return nil, errors.New("the service did not quote a price, so there is no payment address to check against")
	}
	return pr.Accepts, nil
}
