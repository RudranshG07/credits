// Command x402pay calls an x402 URL and pays it in USDC on Base with the
// wallet in BASE_AGENT_KEY, the way an agent would.
//
//	go run ./cmd/x402pay "https://creditspay.duckdns.org/v1/score?url=https://api.exa.ai/search"
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/x402"
)

func main() {
	config.LoadDotenv(".env", ".env.local")
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: x402pay <url>")
		os.Exit(2)
	}
	maxPay := int64(config.Int("X402PAY_MAX", 100_000)) // 0.10 USDC
	payer, err := x402.NewEVMPayer("eip155:8453", config.Get("BASE_AGENT_KEY", ""), maxPay)
	if err != nil {
		fail(err)
	}
	fmt.Fprintln(os.Stderr, "paying from", payer.Address)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := x402.NewClient(payer, maxPay).Do(ctx, "GET", os.Args[1], nil, nil)
	if err != nil {
		fail(err)
	}
	fmt.Fprintln(os.Stderr, "HTTP", res.Status)
	if res.Receipt.Paid {
		r := res.Receipt
		fmt.Fprintf(os.Stderr, "paid %s (atomic units of %s) to %s on %s\n", r.Accepted.Amount, r.Accepted.Asset, r.Accepted.PayTo, r.Accepted.Network)
		fmt.Fprintln(os.Stderr, "settlement:", "https://basescan.org/tx/"+r.Settlement.Transaction)
	}
	var v any
	if json.Unmarshal(res.Body, &v) == nil {
		b, _ := json.MarshalIndent(v, "", "  ")
		os.Stdout.Write(append(b, '\n'))
	} else {
		os.Stdout.Write(res.Body)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "x402pay:", err)
	os.Exit(1)
}
