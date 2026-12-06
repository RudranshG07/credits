// Package x402 implements the x402 v2 payment protocol over HTTP for the
// Hedera "exact" scheme (cryptoTransfer method), following
// specs/schemes/exact/scheme_exact_hedera.md in x402-foundation/x402.
package x402

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
)

const (
	Version = 2

	HeaderRequired  = "PAYMENT-REQUIRED"
	HeaderSignature = "PAYMENT-SIGNATURE"
	HeaderResponse  = "PAYMENT-RESPONSE"

	SchemeExact = "exact"
	AssetHBAR   = "0.0.0"

	NetworkTestnet = "hedera:testnet"
	NetworkMainnet = "hedera:mainnet"
)

type Resource struct {
	URL         string   `json:"url"`
	Description string   `json:"description,omitempty"`
	MimeType    string   `json:"mimeType,omitempty"`
	ServiceName string   `json:"serviceName,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	IconURL     string   `json:"iconUrl,omitempty"`
}

type Requirements struct {
	Scheme            string         `json:"scheme"`
	Network           string         `json:"network"`
	Amount            string         `json:"amount"`
	Asset             string         `json:"asset"`
	PayTo             string         `json:"payTo"`
	MaxTimeoutSeconds int            `json:"maxTimeoutSeconds"`
	Extra             map[string]any `json:"extra,omitempty"`
}

// FeePayer returns extra.feePayer, the facilitator account that sponsors fees.
func (r Requirements) FeePayer() string {
	if r.Extra == nil {
		return ""
	}
	s, _ := r.Extra["feePayer"].(string)
	return s
}

type PaymentRequired struct {
	X402Version int            `json:"x402Version"`
	Error       string         `json:"error,omitempty"`
	Resource    Resource       `json:"resource"`
	Accepts     []Requirements `json:"accepts"`
	Extensions  map[string]any `json:"extensions,omitempty"`
}

type PaymentPayload struct {
	X402Version int            `json:"x402Version"`
	Resource    *Resource      `json:"resource,omitempty"`
	Accepted    Requirements   `json:"accepted"`
	Payload     map[string]any `json:"payload"`
	// Extensions echoed by the client (e.g. "bazaar"), forwarded to the
	// facilitator unchanged so the resource can be listed.
	Extensions map[string]any `json:"extensions,omitempty"`
}

type VerifyResponse struct {
	IsValid        bool   `json:"isValid"`
	InvalidReason  string `json:"invalidReason,omitempty"`
	InvalidMessage string `json:"invalidMessage,omitempty"`
	Payer          string `json:"payer,omitempty"`
}

type SettleResponse struct {
	Success      bool   `json:"success"`
	ErrorReason  string `json:"errorReason,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
	Transaction  string `json:"transaction,omitempty"`
	// Some Hedera facilitators return the id as transactionId.
	TransactionID string `json:"transactionId,omitempty"`
	Network       string `json:"network,omitempty"`
	Payer         string `json:"payer,omitempty"`
	Amount        string `json:"amount,omitempty"`
}

// TxID returns the settled Hedera transaction id, whichever field carried it.
func (s SettleResponse) TxID() string {
	if s.Transaction != "" {
		return s.Transaction
	}
	return s.TransactionID
}

// EncodeHeader base64-encodes v as JSON, as every x402 HTTP header requires.
func EncodeHeader(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// DecodeHeader reverses EncodeHeader. It accepts padded and unpadded base64.
func DecodeHeader(h string, v any) error {
	b, err := base64.StdEncoding.DecodeString(h)
	if err != nil {
		b, err = base64.RawStdEncoding.DecodeString(h)
		if err != nil {
			return fmt.Errorf("x402: header is not base64: %w", err)
		}
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("x402: header is not JSON: %w", err)
	}
	return nil
}
