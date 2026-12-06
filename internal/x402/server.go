package x402

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// Paywall protects HTTP handlers with x402 payments in HBAR or an HTS token,
// verified and settled through a facilitator. Flow: verify, run the handler
// into a buffer, settle, and only then release the response.
type Paywall struct {
	Facilitator *Facilitator
	Network     string
	Asset       string // "0.0.0" for HBAR
	FeePayer    string // from the facilitator's /supported (Hedera)
	// Extra goes into every requirement, e.g. the EIP-712 domain of an
	// EVM token ({"name": "USD Coin", "version": "2"}).
	Extra map[string]any
	// OnSettled, if set, runs after a payment settles and before the
	// response is released: the place to book revenue.
	OnSettled func(r *http.Request, payer string, req Requirements, sr SettleResponse)

	mu    sync.Mutex
	spent map[string]bool // payload hashes already settled or in flight
}

func NewPaywall(ctx context.Context, f *Facilitator, network, asset string) (*Paywall, error) {
	fp, err := f.FeePayer(ctx, network)
	if err != nil {
		return nil, err
	}
	return &Paywall{Facilitator: f, Network: network, Asset: asset, FeePayer: fp, spent: map[string]bool{}}, nil
}

// NewEVMPaywall takes payment in an EIP-3009 token (USDC) on an EVM network
// such as eip155:8453 (Base), through a facilitator that settles "exact".
func NewEVMPaywall(ctx context.Context, f *Facilitator, network, asset, tokenName, tokenVersion string) (*Paywall, error) {
	if err := f.Supports(ctx, network); err != nil {
		return nil, err
	}
	return &Paywall{Facilitator: f, Network: network, Asset: asset, Extra: map[string]any{"name": tokenName, "version": tokenVersion}, spent: map[string]bool{}}, nil
}

type paymentKey struct{}

// PaymentFrom returns the settled payment for a request served by a Paywall.
// Inside the handler, Settlement is still empty; Payer and Accepted are set.
func PaymentFrom(ctx context.Context) (*Payment, bool) {
	p, ok := ctx.Value(paymentKey{}).(*Payment)
	return p, ok
}

type Payment struct {
	Payer    string
	Accepted Requirements
}

// Offer describes the price of one protected resource.
type Offer struct {
	Amount      int64  // atomic units (tinybars for HBAR)
	PayTo       string // Hedera account id
	Description string
	ServiceName string
	// Extensions are advertised in the 402 response, e.g. "bazaar" so
	// directories can list the resource.
	Extensions map[string]any
	// ResourceURL, if set, names the resource instead of the request URL,
	// so a directory lists one endpoint rather than one entry per query.
	ResourceURL string
}

func (p *Paywall) requirements(o Offer) Requirements {
	extra := map[string]any{}
	for k, v := range p.Extra {
		extra[k] = v
	}
	if p.FeePayer != "" {
		extra["feePayer"] = p.FeePayer
	}
	return Requirements{
		Scheme:            SchemeExact,
		Network:           p.Network,
		Amount:            strconv.FormatInt(o.Amount, 10),
		Asset:             p.Asset,
		PayTo:             o.PayTo,
		MaxTimeoutSeconds: 120,
		Extra:             extra,
	}
}

// Choice is one way to pay for a resource: a paywall on one network and
// the price there.
type Choice struct {
	Wall  *Paywall
	Offer func(*http.Request) Offer
}

// Protect wraps next so it runs only for a request carrying a valid payment.
// offer may depend on the request (e.g. a per-source payTo).
func (p *Paywall) Protect(offer func(*http.Request) Offer, next http.Handler) http.Handler {
	return ProtectAny(next, Choice{Wall: p, Offer: offer})
}

// ProtectAny accepts payment through any of the choices: the 402 response
// lists them all, and a payment is verified and settled by the paywall of
// the network the client chose.
func ProtectAny(next http.Handler, choices ...Choice) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs := make([]Requirements, len(choices))
		var first Offer
		for i, c := range choices {
			o := c.Offer(r)
			if i == 0 {
				first = o
			}
			reqs[i] = c.Wall.requirements(o)
		}
		resource := Resource{URL: requestURL(r), Description: first.Description, MimeType: "application/json", ServiceName: first.ServiceName}
		if first.ResourceURL != "" {
			resource.URL = first.ResourceURL
		}
		challenge := func(msg string) { writeChallenge(w, resource, reqs, first.Extensions, msg) }

		sig := r.Header.Get(HeaderSignature)
		if sig == "" {
			challenge("PAYMENT-SIGNATURE header is required")
			return
		}
		var payload PaymentPayload
		if err := DecodeHeader(sig, &payload); err != nil {
			challenge("invalid PAYMENT-SIGNATURE header")
			return
		}
		// The client must have accepted exactly one of the options we gave.
		a := payload.Accepted
		var p *Paywall
		var req Requirements
		for i, c := range choices {
			q := reqs[i]
			if a.Scheme == q.Scheme && a.Network == q.Network && a.Amount == q.Amount &&
				strings.EqualFold(a.Asset, q.Asset) && strings.EqualFold(a.PayTo, q.PayTo) && a.FeePayer() == q.FeePayer() {
				p, req = c.Wall, q
				break
			}
		}
		if p == nil {
			challenge("payment does not match requirements")
			return
		}
		key := payloadKey(payload)
		if !p.claim(key) {
			challenge("payment already used")
			return
		}

		vr, err := p.Facilitator.Verify(r.Context(), payload, req)
		if err != nil || !vr.IsValid {
			p.release(key)
			msg := "payment verification failed"
			if err != nil {
				slog.Warn("x402 verify error", "err", err)
			} else {
				msg = vr.InvalidReason
				if vr.InvalidMessage != "" {
					msg += ": " + vr.InvalidMessage
				}
			}
			challenge(msg)
			return
		}

		rec := &recorder{header: http.Header{}, status: http.StatusOK}
		ctx := context.WithValue(r.Context(), paymentKey{}, &Payment{Payer: vr.Payer, Accepted: req})
		next.ServeHTTP(rec, r.WithContext(ctx))
		if rec.status >= 400 {
			// Do not charge for failed work.
			p.release(key)
			rec.flush(w)
			return
		}

		sr, err := p.Facilitator.Settle(r.Context(), payload, req)
		if err != nil || !sr.Success {
			p.release(key)
			if err != nil {
				slog.Warn("x402 settle error", "err", err)
				sr = SettleResponse{Success: false, ErrorReason: "unexpected_settle_error", Network: p.Network}
			}
			h, _ := EncodeHeader(sr)
			w.Header().Set(HeaderResponse, h)
			challenge("settlement failed: " + sr.ErrorReason)
			return
		}
		if p.OnSettled != nil {
			p.OnSettled(r, vr.Payer, req, sr)
		}
		h, _ := EncodeHeader(sr)
		rec.header.Set(HeaderResponse, h)
		rec.flush(w)
	})
}

func writeChallenge(w http.ResponseWriter, res Resource, reqs []Requirements, ext map[string]any, msg string) {
	pr := PaymentRequired{X402Version: Version, Error: msg, Resource: res, Accepts: reqs, Extensions: ext}
	h, _ := EncodeHeader(pr)
	w.Header().Set(HeaderRequired, h)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusPaymentRequired)
	_ = json.NewEncoder(w).Encode(pr)
}

func (p *Paywall) claim(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.spent[key] {
		return false
	}
	p.spent[key] = true
	return true
}

func (p *Paywall) release(key string) {
	p.mu.Lock()
	delete(p.spent, key)
	p.mu.Unlock()
}

func payloadKey(p PaymentPayload) string {
	b, _ := json.Marshal(p.Payload)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func requestURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host + r.URL.RequestURI()
}

// recorder buffers a handler's response until payment settles.
type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
	wrote  bool
}

func (r *recorder) Header() http.Header { return r.header }
func (r *recorder) Write(b []byte) (int, error) {
	r.wrote = true
	return r.body.Write(b)
}
func (r *recorder) WriteHeader(code int) {
	if !r.wrote {
		r.status = code
		r.wrote = true
	}
}

func (r *recorder) flush(w http.ResponseWriter) {
	for k, vs := range r.header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(r.status)
	_, _ = w.Write(r.body.Bytes())
}

// CORS adds the headers browsers need to read x402 headers.
func CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, "+HeaderSignature)
		w.Header().Set("Access-Control-Expose-Headers", HeaderRequired+", "+HeaderResponse)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
