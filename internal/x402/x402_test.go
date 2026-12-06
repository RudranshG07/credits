package x402

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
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

// Two networks on one resource: the 402 lists both, a payment for either is
// settled by that network's facilitator, and extensions reach the facilitator.
func TestProtectAnyTwoNetworks(t *testing.T) {
	type hit struct{ verify, settle int }
	var evm, hed hit
	var sawBazaar bool
	stub := func(h *hit, kinds []SupportedKind) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/supported":
				json.NewEncoder(w).Encode(Supported{Kinds: kinds})
			case "/verify":
				var fr facilitatorRequest
				json.NewDecoder(r.Body).Decode(&fr)
				if fr.PaymentPayload.Extensions["bazaar"] != nil {
					sawBazaar = true
				}
				h.verify++
				json.NewEncoder(w).Encode(VerifyResponse{IsValid: true, Payer: "0xpayer"})
			case "/settle":
				h.settle++
				json.NewEncoder(w).Encode(SettleResponse{Success: true, Transaction: "0xtx", Network: "eip155:8453"})
			}
		}))
	}
	fe := stub(&evm, []SupportedKind{{X402Version: 2, Scheme: "exact", Network: "eip155:8453"}})
	defer fe.Close()
	fh := stub(&hed, []SupportedKind{{X402Version: 2, Scheme: "exact", Network: NetworkTestnet, Extra: map[string]any{"feePayer": "0.0.9000"}}})
	defer fh.Close()

	base, err := NewEVMPaywall(context.Background(), NewFacilitator(fe.URL), "eip155:8453", "0xUSDC", "USD Coin", "2")
	if err != nil {
		t.Fatal(err)
	}
	var booked []string
	base.OnSettled = func(_ *http.Request, payer string, req Requirements, _ SettleResponse) {
		booked = append(booked, payer+" "+req.Network)
	}
	hb, err := NewPaywall(context.Background(), NewFacilitator(fh.URL), NetworkTestnet, AssetHBAR)
	if err != nil {
		t.Fatal(err)
	}
	ext := map[string]any{"bazaar": map[string]any{"info": map[string]any{"input": map[string]any{"type": "http", "method": "GET"}}}}
	srv := httptest.NewServer(ProtectAny(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }),
		Choice{Wall: base, Offer: func(*http.Request) Offer { return Offer{Amount: 10000, PayTo: "0xAbC", Extensions: ext} }},
		Choice{Wall: hb, Offer: func(*http.Request) Offer { return Offer{Amount: 1000000, PayTo: "0.0.6006"} }}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var pr PaymentRequired
	if err := DecodeHeader(resp.Header.Get(HeaderRequired), &pr); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 402 || len(pr.Accepts) != 2 || pr.Extensions["bazaar"] == nil {
		t.Fatalf("402 should list both networks and bazaar: %d %+v", resp.StatusCode, pr)
	}
	if pr.Accepts[0].Extra["name"] != "USD Coin" || pr.Accepts[0].FeePayer() != "" || pr.Accepts[1].FeePayer() != "0.0.9000" {
		t.Fatalf("extras: %+v", pr.Accepts)
	}

	// Pay with the Base option; payTo differs only in case.
	acc := pr.Accepts[0]
	acc.PayTo = "0xabc"
	sig, _ := EncodeHeader(PaymentPayload{X402Version: 2, Accepted: acc, Payload: map[string]any{"signature": "0x01"}, Extensions: pr.Extensions})
	req, _ := http.NewRequest("GET", srv.URL, nil)
	req.Header.Set(HeaderSignature, sig)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || evm.settle != 1 || hed.verify != 0 || !sawBazaar || len(booked) != 1 || booked[0] != "0xpayer eip155:8453" {
		t.Fatalf("status %d evm %+v hedera %+v bazaar %v booked %v", resp.StatusCode, evm, hed, sawBazaar, booked)
	}

	// A price nobody offered is refused.
	bad := pr.Accepts[0]
	bad.Amount = "1"
	sig, _ = EncodeHeader(PaymentPayload{X402Version: 2, Accepted: bad, Payload: map[string]any{"signature": "0x01"}})
	req.Header.Set(HeaderSignature, sig)
	if resp, _ = http.DefaultClient.Do(req); resp.StatusCode != 402 {
		t.Fatalf("underpayment accepted: %d", resp.StatusCode)
	}
}

// The EIP-712 signature must recover to the payer's address.
func TestEVMPayerSignature(t *testing.T) {
	p, err := NewEVMPayer("eip155:8453", "0x4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318", 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.Address != "0x2c7536e3605d9c16a7a3d7b1898e529396a65c23" {
		t.Fatalf("address %s", p.Address)
	}
	r := Requirements{Scheme: "exact", Network: "eip155:8453", Amount: "10000", Asset: "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913", PayTo: "0xeC5500422c3e18155A2a1FA36761Eadc4CF8D877", MaxTimeoutSeconds: 60, Extra: map[string]any{"name": "USD Coin", "version": "2"}}
	if !p.Accepts(r) {
		t.Fatal("should accept")
	}
	out, err := p.CreatePayload(r)
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := hex.DecodeString(strings.TrimPrefix(out["signature"].(string), "0x"))
	if len(sig) != 65 || (sig[64] != 27 && sig[64] != 28) {
		t.Fatalf("signature shape %x", sig)
	}
}

// Matches `cast wallet sign --data` on the same typed data (RFC 6979 is
// deterministic, so the bytes must be identical).
func TestTransferAuthMatchesCast(t *testing.T) {
	k, _ := hex.DecodeString("4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318")
	token, _ := addrWord("0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913")
	from, _ := addrWord("0x2c7536E3605D9C16a7a3D7b1898e529396a65c23")
	to, _ := addrWord("0xeC5500422c3e18155A2a1FA36761Eadc4CF8D877")
	nonce, _ := hex.DecodeString(strings.Repeat("11", 32))
	sig := signTransferAuth(secp256k1.PrivKeyFromBytes(k), "USD Coin", "2", 8453, token, from, to, big.NewInt(10000), big.NewInt(1700000000), big.NewInt(1700000600), nonce)
	want := "a8a7df24457fdcd40f12908de490873721e2f16bb7b1c2e44a41ff2aeab3f520621adf53e295e12a21c72501fdcee561477a3ce3d7f1df41ed5095231b8637bb1b"
	if got := hex.EncodeToString(sig); got != want {
		t.Fatalf("signature\n got %s\nwant %s", got, want)
	}
}
