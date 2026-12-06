package x402

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Payer creates scheme payloads for requirements it can pay.
type Payer interface {
	Accepts(Requirements) bool
	CreatePayload(Requirements) (map[string]any, error)
}

// Client performs HTTP requests and pays x402 challenges automatically.
type Client struct {
	HTTP  *http.Client
	Payer Payer
	// MaxAmount caps what one request may pay, in atomic units. 0 means no cap.
	MaxAmount int64
}

func NewClient(p Payer, maxAmount int64) *Client {
	return &Client{HTTP: &http.Client{Timeout: 90 * time.Second}, Payer: p, MaxAmount: maxAmount}
}

// Receipt describes a payment the client made.
type Receipt struct {
	Paid       bool           `json:"paid"`
	Accepted   Requirements   `json:"accepted"`
	Settlement SettleResponse `json:"settlement"`
}

var ErrNoAcceptableOffer = errors.New("x402: no payment option this payer can use")

// Response is the outcome of a paid request.
type Response struct {
	Status  int
	Header  http.Header
	Body    []byte
	Receipt Receipt
}

// Do sends method url with body; on 402 it pays and retries once.
func (c *Client) Do(ctx context.Context, method, url string, body []byte, header http.Header) (*Response, error) {
	resp, err := c.send(ctx, method, url, body, header, "")
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusPaymentRequired {
		return resp, nil
	}

	pr, err := parseRequired(resp)
	if err != nil {
		return nil, err
	}
	var chosen *Requirements
	for i := range pr.Accepts {
		if c.Payer.Accepts(pr.Accepts[i]) {
			chosen = &pr.Accepts[i]
			break
		}
	}
	if chosen == nil {
		return nil, ErrNoAcceptableOffer
	}
	if c.MaxAmount > 0 {
		var amt int64
		if _, err := fmt.Sscan(chosen.Amount, &amt); err != nil || amt > c.MaxAmount {
			return nil, fmt.Errorf("x402: price %s exceeds cap %d", chosen.Amount, c.MaxAmount)
		}
	}
	payload, err := c.Payer.CreatePayload(*chosen)
	if err != nil {
		return nil, err
	}
	res := pr.Resource
	sig, err := EncodeHeader(PaymentPayload{X402Version: Version, Resource: &res, Accepted: *chosen, Payload: payload, Extensions: pr.Extensions})
	if err != nil {
		return nil, err
	}

	paid, err := c.send(ctx, method, url, body, header, sig)
	if err != nil {
		return nil, err
	}
	paid.Receipt = Receipt{Accepted: *chosen}
	if h := paid.Header.Get(HeaderResponse); h != "" {
		_ = DecodeHeader(h, &paid.Receipt.Settlement)
		paid.Receipt.Paid = paid.Receipt.Settlement.Success
	}
	if paid.Status == http.StatusPaymentRequired {
		reason := paid.Receipt.Settlement.ErrorReason
		if reason == "" {
			if p2, err := parseRequired(paid); err == nil {
				reason = p2.Error
			}
		}
		return paid, fmt.Errorf("x402: payment rejected: %s", reason)
	}
	return paid, nil
}

func (c *Client) send(ctx context.Context, method, url string, body []byte, header http.Header, sig string) (*Response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return nil, err
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if sig != "" {
		req.Header.Set(HeaderSignature, sig)
	}
	r, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	return &Response{Status: r.StatusCode, Header: r.Header, Body: b}, nil
}

// parseRequired reads PaymentRequired from the header, falling back to the body
// (some servers send it only in the body).
func parseRequired(r *Response) (PaymentRequired, error) {
	var pr PaymentRequired
	if h := r.Header.Get(HeaderRequired); h != "" {
		if err := DecodeHeader(h, &pr); err == nil && len(pr.Accepts) > 0 {
			return pr, nil
		}
	}
	if err := json.Unmarshal(r.Body, &pr); err == nil && len(pr.Accepts) > 0 {
		return pr, nil
	}
	return pr, errors.New("x402: 402 response carried no payment requirements")
}
