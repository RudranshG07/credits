// Package credits checks a paid AI agent service's Credits score before an
// agent pays it.
//
// The simplest use is Guard: wrap the transport of the HTTP client your
// x402 payment code uses. When a service answers 402 Payment Required,
// Guard looks up its score first, and if the grade is below MinGrade it
// returns an error instead of the 402, so the payment is never made.
//
//	c := credits.New()            // MinGrade "C"
//	httpClient.Transport = c.Guard(httpClient.Transport)
//
// Check and Allow look up a score directly. Report files an outcome report
// after a payment, signed by the paying wallet.
package credits

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// DefaultBase is the public Credits server.
const DefaultBase = "https://creditspay.duckdns.org"

// Score is a service's credit check.
type Score struct {
	Resource string   `json:"resource"`
	Service  string   `json:"service"`
	Grade    string   `json:"grade"`
	Score    int      `json:"score"`
	Flags    []string `json:"flags"`
	Payers30 int      `json:"payers30"`
	Reports  *struct {
		Delivered, Failed, Wrong, Tricked, Payers int
	} `json:"reports"`
}

// BlockedError is returned when a service's grade is below the minimum.
type BlockedError struct{ Score Score }

func (e *BlockedError) Error() string {
	why := strings.Join(e.Score.Flags, "; ")
	return fmt.Sprintf("credits: not paying %s: grade %s (%d/100): %s", e.Score.Resource, e.Score.Grade, e.Score.Score, why)
}

// IsBlocked reports whether err is a Credits refusal.
func IsBlocked(err error) bool {
	var b *BlockedError
	return errors.As(err, &b)
}

// Client looks up scores. The zero value is not usable; call New.
type Client struct {
	Base     string
	HTTP     *http.Client
	MinGrade string // lowest grade to pay: "A", "B", "C" (default), "D"
	// FailOpen pays anyway when Credits cannot be reached. Off by default:
	// an unreachable check blocks the payment.
	FailOpen bool
	// TTL is how long a score is cached.
	TTL time.Duration

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	at time.Time
	s  Score
}

// New returns a client for the public server with MinGrade "C".
func New() *Client {
	return &Client{Base: DefaultBase, HTTP: &http.Client{Timeout: 20 * time.Second}, MinGrade: "C", TTL: 10 * time.Minute}
}

var rank = map[string]int{"A": 5, "B": 4, "C": 3, "D": 2, "F": 1}

// Passes reports whether grade meets min.
func Passes(grade, min string) bool { return rank[grade] >= rank[strings.ToUpper(min)] }

// Check returns the score of a service URL. Services that are not in the
// last scan are checked live.
func (c *Client) Check(ctx context.Context, service string) (Score, error) {
	k := strings.TrimRight(service, "/")
	c.mu.Lock()
	if e, ok := c.cache[k]; ok && time.Since(e.at) < c.TTL {
		c.mu.Unlock()
		return e.s, nil
	}
	c.mu.Unlock()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/api/score?url="+url.QueryEscape(service), nil)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Score{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return Score{}, fmt.Errorf("credits: %d %s", resp.StatusCode, bytes.TrimSpace(b))
	}
	var s Score
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return Score{}, err
	}
	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[string]cached{}
	}
	c.cache[k] = cached{time.Now(), s}
	c.mu.Unlock()
	return s, nil
}

// Allow returns nil if the service may be paid, or a *BlockedError.
func (c *Client) Allow(ctx context.Context, service string) error {
	s, err := c.Check(ctx, service)
	if err != nil {
		if c.FailOpen {
			return nil
		}
		return fmt.Errorf("credits: could not check %s: %w", service, err)
	}
	if !Passes(s.Grade, c.MinGrade) {
		return &BlockedError{Score: s}
	}
	return nil
}

// Guard wraps next (nil means http.DefaultTransport). A 402 answer is
// passed on only if the service's grade passes; otherwise the round trip
// fails with a *BlockedError and the payment code never sees a price.
func (c *Client) Guard(next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return guard{c, next}
}

type guard struct {
	c    *Client
	next http.RoundTripper
}

func (g guard) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := g.next.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusPaymentRequired {
		return resp, err
	}
	u := *req.URL
	u.RawQuery, u.Fragment = "", ""
	if err := g.c.Allow(req.Context(), u.String()); err != nil {
		resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

// ReportMessage is the exact text the paying wallet signs to file a report.
func ReportMessage(service, tx, result string) string {
	return fmt.Sprintf("Credits report\nservice: %s\ntx: %s\nresult: %s", service, strings.TrimSpace(tx), result)
}

// Report files an outcome report: result is delivered, failed, wrong or
// tricked, and signature is the paying wallet's signature over
// ReportMessage (personal_sign on EVM, ed25519 on Solana, the account key
// on Hedera).
func (c *Client) Report(ctx context.Context, service, tx, result, signature string) error {
	body, _ := json.Marshal(map[string]string{"service": service, "tx": tx, "result": result, "signature": signature})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+"/v1/report", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("credits: report refused: %d %s", resp.StatusCode, bytes.TrimSpace(b))
	}
	return nil
}
