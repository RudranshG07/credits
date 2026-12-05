package x402

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"

	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"
)

// LocalFacilitator verifies Hedera exact payments by the spec's
// cryptoTransfer rules but never submits them. Used for dry runs and tests.
type LocalFacilitator struct {
	FeePayer string
	Network  string

	mu   sync.Mutex
	seen map[string]bool
}

func NewLocalFacilitator(feePayer, network string) *LocalFacilitator {
	return &LocalFacilitator{FeePayer: feePayer, Network: network, seen: map[string]bool{}}
}

func (f *LocalFacilitator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/supported":
		_ = json.NewEncoder(w).Encode(Supported{Kinds: []SupportedKind{{X402Version: Version, Scheme: SchemeExact, Network: f.Network, Extra: map[string]any{"feePayer": f.FeePayer}}}})
	case "/verify", "/settle":
		var fr facilitatorRequest
		if err := json.NewDecoder(r.Body).Decode(&fr); err != nil {
			w.WriteHeader(400)
			return
		}
		txID, payer, reason := f.check(fr.PaymentPayload, fr.PaymentRequirements)
		if r.URL.Path == "/verify" {
			_ = json.NewEncoder(w).Encode(VerifyResponse{IsValid: reason == "", InvalidReason: reason, Payer: payer})
			return
		}
		if reason == "" {
			f.mu.Lock()
			if f.seen[txID] {
				reason = "duplicate_transaction"
			}
			f.seen[txID] = true
			f.mu.Unlock()
		}
		if reason != "" {
			_ = json.NewEncoder(w).Encode(SettleResponse{Success: false, ErrorReason: reason, Network: f.Network, Payer: payer})
			return
		}
		_ = json.NewEncoder(w).Encode(SettleResponse{Success: true, Transaction: txID, Network: f.Network, Payer: payer})
	default:
		w.WriteHeader(404)
	}
}

func (f *LocalFacilitator) check(p PaymentPayload, r Requirements) (txID, payer, reason string) {
	if r.Network != f.Network || p.Accepted.Network != f.Network {
		return "", "", "invalid_network"
	}
	b64, _ := p.Payload["transaction"].(string)
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", "", "invalid_payload"
	}
	anyTx, err := hiero.TransactionFromBytes(raw)
	if err != nil {
		return "", "", "invalid_payload"
	}
	tx, ok := anyTx.(hiero.TransferTransaction)
	if !ok {
		return "", "", "invalid_exact_hedera_payload_not_transfer"
	}
	id := tx.GetTransactionID()
	if id.AccountID == nil || id.AccountID.String() != f.FeePayer {
		return "", "", "invalid_exact_hedera_payload_fee_payer"
	}
	if len(tx.GetTokenTransfers()) > 0 || len(tx.GetNftTransfers()) > 0 {
		return "", "", "invalid_exact_hedera_payload_extra_transfers"
	}
	want, _ := strconv.ParseInt(r.Amount, 10, 64)
	var net int64
	for acct, v := range tx.GetHbarTransfers() {
		t := v.AsTinybar()
		net += t
		switch {
		case acct.String() == r.PayTo:
			if t != want {
				return "", "", "invalid_exact_hedera_payload_amount_mismatch"
			}
		case acct.String() == f.FeePayer && t < 0:
			return "", "", "invalid_exact_hedera_payload_fee_payer_debited"
		case t < 0:
			payer = acct.String()
		default:
			return "", "", "invalid_exact_hedera_payload_extra_recipient"
		}
	}
	if net != 0 {
		return "", "", "invalid_exact_hedera_payload_unbalanced"
	}
	if sigs, err := tx.GetSignatures(); err != nil || len(sigs) == 0 {
		return "", "", "invalid_exact_hedera_payload_signature_invalid"
	}
	return id.String(), payer, ""
}
