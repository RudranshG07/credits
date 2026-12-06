package x402

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Facilitator is a client for an x402 facilitator's HTTP API
// (GET /supported, POST /verify, POST /settle).
type Facilitator struct {
	URL  string
	HTTP *http.Client
}

func NewFacilitator(url string) *Facilitator {
	return &Facilitator{
		URL:  strings.TrimRight(url, "/"),
		HTTP: &http.Client{Timeout: 60 * time.Second},
	}
}

type SupportedKind struct {
	X402Version int            `json:"x402Version"`
	Scheme      string         `json:"scheme"`
	Network     string         `json:"network"`
	Extra       map[string]any `json:"extra,omitempty"`
}

type Supported struct {
	Kinds []SupportedKind `json:"kinds"`
}

// FeePayer asks the facilitator which account sponsors fees on network.
func (f *Facilitator) FeePayer(ctx context.Context, network string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL+"/supported", nil)
	if err != nil {
		return "", err
	}
	var s Supported
	if err := f.do(req, &s); err != nil {
		return "", err
	}
	for _, k := range s.Kinds {
		if k.X402Version == Version && k.Scheme == SchemeExact && k.Network == network {
			if fp, _ := k.Extra["feePayer"].(string); fp != "" {
				return fp, nil
			}
		}
	}
	return "", fmt.Errorf("x402: facilitator %s does not support exact on %s", f.URL, network)
}

// Supports checks that the facilitator settles "exact" on network.
func (f *Facilitator) Supports(ctx context.Context, network string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL+"/supported", nil)
	if err != nil {
		return err
	}
	var s Supported
	if err := f.do(req, &s); err != nil {
		return err
	}
	for _, k := range s.Kinds {
		if k.X402Version == Version && k.Scheme == SchemeExact && k.Network == network {
			return nil
		}
	}
	return fmt.Errorf("x402: facilitator %s does not support exact on %s", f.URL, network)
}

type facilitatorRequest struct {
	X402Version         int            `json:"x402Version"`
	PaymentPayload      PaymentPayload `json:"paymentPayload"`
	PaymentRequirements Requirements   `json:"paymentRequirements"`
}

func (f *Facilitator) Verify(ctx context.Context, p PaymentPayload, r Requirements) (VerifyResponse, error) {
	var out VerifyResponse
	err := f.post(ctx, "/verify", facilitatorRequest{Version, p, r}, &out)
	return out, err
}

func (f *Facilitator) Settle(ctx context.Context, p PaymentPayload, r Requirements) (SettleResponse, error) {
	var out SettleResponse
	err := f.post(ctx, "/settle", facilitatorRequest{Version, p, r}, &out)
	return out, err
}

func (f *Facilitator) post(ctx context.Context, path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.URL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return f.do(req, out)
}

func (f *Facilitator) do(req *http.Request, out any) error {
	resp, err := f.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("x402: facilitator %s: %w", req.URL.Path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	// Verify and settle answer with a JSON body even on 4xx; decode it if we can.
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("x402: facilitator %s returned %d: %s", req.URL.Path, resp.StatusCode, truncate(string(b), 300))
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("x402: facilitator %s returned %d: %s", req.URL.Path, resp.StatusCode, truncate(string(b), 300))
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
