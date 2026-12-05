package x402

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"
)

func testPayer(t *testing.T) *HederaPayer {
	t.Helper()
	key, err := hiero.PrivateKeyGenerateEcdsa()
	if err != nil {
		t.Fatal(err)
	}
	acct, _ := hiero.AccountIDFromString("0.0.5005")
	p, err := NewHederaPayer(NetworkTestnet, acct, key)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The payload must be a TransferTransaction whose transaction id belongs to
// the fee payer and which moves exactly amount from payer to payTo.
func TestHederaPayloadShape(t *testing.T) {
	p := testPayer(t)
	req := Requirements{Scheme: SchemeExact, Network: NetworkTestnet, Amount: "2000000", Asset: AssetHBAR, PayTo: "0.0.6006",
		MaxTimeoutSeconds: 120, Extra: map[string]any{"feePayer": "0.0.7162784"}}
	if !p.Accepts(req) {
		t.Fatal("payer should accept")
	}
	pl, err := p.CreatePayload(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(pl["transaction"].(string))
	if err != nil {
		t.Fatal(err)
	}
	anyTx, err := hiero.TransactionFromBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	tx, ok := anyTx.(hiero.TransferTransaction)
	if !ok {
		t.Fatalf("got %T, want TransferTransaction", anyTx)
	}
	if got := tx.GetTransactionID().AccountID.String(); got != "0.0.7162784" {
		t.Errorf("transaction id account = %s, want fee payer", got)
	}
	tr := tx.GetHbarTransfers()
	from, _ := hiero.AccountIDFromString("0.0.5005")
	to, _ := hiero.AccountIDFromString("0.0.6006")
	if tr[from].AsTinybar() != -2000000 || tr[to].AsTinybar() != 2000000 || len(tr) != 2 {
		t.Errorf("transfers = %v", tr)
	}
	sigs, err := tx.GetSignatures()
	if err != nil || len(sigs) == 0 {
		t.Errorf("payer signature missing: %v", err)
	}
}

// Full HTTP round trip against a stub facilitator.
func TestPaidRoundTrip(t *testing.T) {
	var verified, settled int
	fac := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/supported":
			json.NewEncoder(w).Encode(Supported{Kinds: []SupportedKind{{X402Version: 2, Scheme: "exact", Network: NetworkTestnet, Extra: map[string]any{"feePayer": "0.0.9000"}}}})
		case "/verify":
			var fr facilitatorRequest
			json.NewDecoder(r.Body).Decode(&fr)
			if fr.PaymentPayload.Payload["transaction"] == nil || fr.PaymentRequirements.PayTo != "0.0.6006" {
				json.NewEncoder(w).Encode(VerifyResponse{IsValid: false, InvalidReason: "invalid_payload"})
				return
			}
			verified++
			json.NewEncoder(w).Encode(VerifyResponse{IsValid: true, Payer: "0.0.5005"})
		case "/settle":
			settled++
			json.NewEncoder(w).Encode(SettleResponse{Success: true, Transaction: "0.0.9000@1700000000.000000001", Network: NetworkTestnet, Payer: "0.0.5005"})
		}
	}))
	defer fac.Close()

	pw, err := NewPaywall(context.Background(), NewFacilitator(fac.URL), NetworkTestnet, AssetHBAR)
	if err != nil {
		t.Fatal(err)
	}
	if pw.FeePayer != "0.0.9000" {
		t.Fatalf("fee payer %s", pw.FeePayer)
	}
	srv := httptest.NewServer(pw.Protect(func(*http.Request) Offer { return Offer{Amount: 2000000, PayTo: "0.0.6006"} },
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, ok := PaymentFrom(r.Context()); !ok || p.Payer != "0.0.5005" {
				t.Error("payment not in context")
			}
			w.Write([]byte(`{"content":"secret"}`))
		})))
	defer srv.Close()

	// Unpaid: 402 with requirements in the header.
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 402 || resp.Header.Get(HeaderRequired) == "" {
		t.Fatalf("want 402 with header, got %d", resp.StatusCode)
	}

	c := NewClient(testPayer(t), 10_000_000)
	out, err := c.Do(context.Background(), "GET", srv.URL, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != 200 || string(out.Body) != `{"content":"secret"}` {
		t.Fatalf("status %d body %s", out.Status, out.Body)
	}
	if !out.Receipt.Paid || out.Receipt.Settlement.TxID() != "0.0.9000@1700000000.000000001" {
		t.Errorf("receipt %+v", out.Receipt)
	}
	if verified != 1 || settled != 1 {
		t.Errorf("verify=%d settle=%d", verified, settled)
	}

	// Over the cap: refuse to pay.
	c2 := NewClient(testPayer(t), 1000)
	if _, err := c2.Do(context.Background(), "GET", srv.URL, nil, nil); err == nil {
		t.Error("expected cap error")
	}
}
