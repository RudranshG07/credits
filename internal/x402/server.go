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
	"sync"
)

// Paywall protects HTTP handlers with x402 payments in HBAR or an HTS token,
// verified and settled through a facilitator. Flow: verify, run the handler
// into a buffer, settle, and only then release the response.
type Paywall struct {
	Facilitator *Facilitator
	Network     string
	Asset       string // "0.0.0" for HBAR
	FeePayer    string // from the facilitator's /supported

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
}

func (p *Paywall) requirements(o Offer) Requirements {
	return Requirements{
		Scheme:            SchemeExact,
		Network:           p.Network,
		Amount:            strconv.FormatInt(o.Amount, 10),
		Asset:             p.Asset,
		PayTo:             o.PayTo,
		MaxTimeoutSeconds: 120,
		Extra:             map[string]any{"feePayer": p.FeePayer},
	}
}

// Protect wraps next so it runs only for a request carrying a valid payment.
// offer may depend on the request (e.g. a per-source payTo).
func (p *Paywall) Protect(offer func(*http.Request) Offer, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o := offer(r)
		req := p.requirements(o)
		resource := Resource{URL: requestURL(r), Description: o.Description, MimeType: "application/json", ServiceName: o.ServiceName}

		sig := r.Header.Get(HeaderSignature)
		if sig == "" {
			p.challenge(w, resource, req, "PAYMENT-SIGNATURE header is required")
			return
		}
		var payload PaymentPayload
		if err := DecodeHeader(sig, &payload); err != nil {
			p.challenge(w, resource, req, "invalid PAYMENT-SIGNATURE header")
			return
		}
		// The client must have accepted exactly what we asked for.
		a := payload.Accepted
		if a.Scheme != req.Scheme || a.Network != req.Network || a.Amount != req.Amount ||
			a.Asset != req.Asset || a.PayTo != req.PayTo || a.FeePayer() != req.FeePayer() {
			p.challenge(w, resource, req, "payment does not match requirements")
			return
		}
		key := payloadKey(payload)
		if !p.claim(key) {
			p.challenge(w, resource, req, "payment already used")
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
			p.challenge(w, resource, req, msg)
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
			p.challenge(w, resource, req, "settlement failed: "+sr.ErrorReason)
			return
		}
		h, _ := EncodeHeader(sr)
		rec.header.Set(HeaderResponse, h)
		rec.flush(w)
	})
}

func (p *Paywall) challenge(w http.ResponseWriter, res Resource, req Requirements, msg string) {
	pr := PaymentRequired{X402Version: Version, Error: msg, Resource: res, Accepts: []Requirements{req}}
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
