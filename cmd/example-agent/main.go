// Command example-agent is a minimal outside shopping agent settling through
// Credits. It is what another team would write:
//
//  1. POST its research to /v1/attribute, paying the x402 fee.
//
//  2. Sign the returned split transaction with its own key.
//
//  3. POST it to /v1/submit; Credits pays the network fee and logs to HCS.
//
//     go run ./cmd/example-agent -credits http://localhost:8080 -id 0.0.x -key 302e...
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"time"

	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"

	"github.com/RudranshG07/some/internal/chain"
	"github.com/RudranshG07/some/internal/score"
	"github.com/RudranshG07/some/internal/x402"
)

func main() {
	base := flag.String("credits", "http://localhost:8080", "Credits server URL")
	id := flag.String("id", "", "this agent's Hedera account id")
	key := flag.String("key", "", "this agent's private key (DER or hex)")
	merchant := flag.String("merchant", "", "merchant account to buy from")
	srcA := flag.String("source-a", "", "payout account for source A")
	srcB := flag.String("source-b", "", "payout account for source B")
	network := flag.String("network", "hedera:testnet", "x402 network")
	checkURL := flag.String("check", "", "only credit-check this x402 service URL, paying the score fee, and exit")
	reportURL := flag.String("report", "", "file an outcome report for this service URL, then exit (needs -tx and -result)")
	reportTx := flag.String("tx", "", "with -report: the transaction that paid the service")
	result := flag.String("result", "delivered", "with -report: delivered, failed, wrong or tricked")
	flag.Parse()
	if *reportURL != "" && *id != "" && *key != "" {
		fileReport(*base, *id, *key, *reportURL, *reportTx, *result)
		return
	}
	if *checkURL != "" && *id != "" && *key != "" {
		creditCheck(*base, *network, *id, *key, *checkURL)
		return
	}
	if *id == "" || *key == "" || *merchant == "" || *srcA == "" || *srcB == "" {
		log.Fatal("need -id, -key, -merchant, -source-a, -source-b")
	}
	me, err := chain.ParseAccount(*id, *key)
	check(err)
	payer, err := x402.NewHederaPayer(*network, me.ID, me.Key)
	check(err)
	client := x402.NewClient(payer, 50_000_000)

	req := map[string]any{
		"request": "Find me a quiet mechanical keyboard for an open office",
		"candidates": []map[string]any{
			{"id": "k1", "name": "Hush75", "blurb": "75%, silent linear switches", "priceTinybar": 129_000_000},
			{"id": "k2", "name": "ClackPro TKL", "blurb": "TKL, tactile switches", "priceTinybar": 99_000_000},
		},
		"sources": []map[string]any{
			{"id": "decibel", "name": "Decibel Lab", "team": "Example Team", "payTo": *srcA,
				"content": "Measured typing noise at 30 cm: Hush75 38 dBA, ClackPro TKL 54 dBA. Hush75 is the quietest board we have tested."},
			{"id": "pricebot", "name": "PriceBot", "team": "Example Team", "payTo": *srcB,
				"content": "ClackPro TKL is $99, 25% below its usual $132. Hush75 is $129, its normal price."},
		},
		"payer": me.ID.String(), "merchant": *merchant, "commissionBps": 800,
	}
	body, _ := json.Marshal(req)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	fmt.Println("1. POST /v1/attribute (paying the x402 fee)...")
	resp, err := client.Do(ctx, http.MethodPost, *base+"/v1/attribute", body, nil)
	check(err)
	if resp.Status != 200 {
		log.Fatalf("attribute: %d %s", resp.Status, resp.Body)
	}
	fmt.Printf("   paid fee, tx %s\n", resp.Receipt.Settlement.TxID())

	var out struct {
		Pick    struct{ Name string } `json:"pick"`
		Reason  string                `json:"reason"`
		Payouts []struct {
			Role, Label, Account string
			Tinybar              int64
		} `json:"payouts"`
		Settlement struct {
			TransactionID string `json:"transactionId"`
			Transaction   string `json:"transaction"`
		} `json:"settlement"`
	}
	check(json.Unmarshal(resp.Body, &out))
	fmt.Printf("   pick: %s (%s)\n", out.Pick.Name, out.Reason)
	for _, p := range out.Payouts {
		fmt.Printf("   %-8s %-14s %-12s %.4f HBAR\n", p.Role, p.Label, p.Account, float64(p.Tinybar)/1e8)
	}

	fmt.Println("2. Signing the split with our key...")
	raw, err := base64.StdEncoding.DecodeString(out.Settlement.Transaction)
	check(err)
	anyTx, err := hiero.TransactionFromBytes(raw)
	check(err)
	tx, ok := anyTx.(hiero.TransferTransaction)
	if !ok {
		log.Fatalf("unexpected transaction type %T", anyTx)
	}
	// Check what we are signing: we pay the sum of the payouts, minus any
	// payout to ourselves (our rebate nets out), and nothing else.
	var total int64
	for _, p := range out.Payouts {
		if p.Account != me.ID.String() {
			total += p.Tinybar
		}
	}
	if got := tx.GetHbarTransfers()[me.ID].AsTinybar(); got != -total {
		log.Fatalf("refusing to sign: debit %d, expected %d", got, -total)
	}
	tx.Sign(me.Key)
	signed, err := tx.ToBytes()
	check(err)

	fmt.Println("3. POST /v1/submit ...")
	sb, _ := json.Marshal(map[string]string{"transaction": base64.StdEncoding.EncodeToString(signed)})
	r2, err := http.Post(*base+"/v1/submit", "application/json", bytes.NewReader(sb))
	check(err)
	defer r2.Body.Close()
	res, _ := io.ReadAll(r2.Body)
	fmt.Printf("   %d %s\n", r2.StatusCode, res)
}

// creditCheck pays for one score over x402 and prints the verdict: what an
// agent does before paying a service it has not used before.
func creditCheck(base, network, id, key, service string) {
	me, err := chain.ParseAccount(id, key)
	check(err)
	payer, err := x402.NewHederaPayer(network, me.ID, me.Key)
	check(err)
	client := x402.NewClient(payer, 5_000_000)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	resp, err := client.Do(ctx, http.MethodGet, base+"/v1/score?url="+url.QueryEscape(service), nil, nil)
	check(err)
	if resp.Status != 200 {
		log.Fatalf("score: %d %s", resp.Status, resp.Body)
	}
	var r struct {
		Grade string   `json:"grade"`
		Score int      `json:"score"`
		Flags []string `json:"flags"`
	}
	check(json.Unmarshal(resp.Body, &r))
	fmt.Printf("paid the score fee, tx %s\n%s: grade %s, %d/100 %v\n", resp.Receipt.Settlement.TxID(), service, r.Grade, r.Score, r.Flags)
	if r.Grade == "F" || r.Grade == "D" {
		fmt.Println("not paying this service")
	}
}

// fileReport tells Credits how a paid service performed. The report is
// signed with this agent's key, so only the payer can report its payment.
func fileReport(base, id, key, service, tx, result string) {
	me, err := chain.ParseAccount(id, key)
	check(err)
	msg := score.ReportMessage(service, tx, result)
	sig := me.Key.Sign([]byte(msg))
	body, _ := json.Marshal(map[string]string{"service": service, "tx": tx, "result": result, "signature": hex.EncodeToString(sig)})
	resp, err := http.Post(base+"/v1/report", "application/json", bytes.NewReader(body))
	check(err)
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	fmt.Printf("%d %s\n", resp.StatusCode, out)
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
