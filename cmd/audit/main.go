// Command audit independently verifies every Credits receipt on an HCS topic
// against the Hedera ledger, using only the public mirror node.
//
//	go run ./cmd/audit -topic 0.0.12345
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/RudranshG07/some/internal/audit"
	"github.com/RudranshG07/some/internal/chain"
	"github.com/RudranshG07/some/internal/config"
)

func main() {
	config.LoadDotenv(".env", ".env.local")
	topic := flag.String("topic", os.Getenv("HCS_TOPIC"), "HCS topic id holding Credits receipts")
	network := flag.String("network", "testnet", "testnet or mainnet")
	flag.Parse()
	if *topic == "" {
		log.Fatal("need -topic")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rep, err := audit.New(*network).Verify(ctx, *topic)
	if err != nil {
		log.Fatal(err)
	}
	for _, c := range rep.Checks {
		mark := "OK  "
		if !c.OK {
			mark = "FAIL"
		}
		fmt.Printf("%s #%-4d %-18s %d payouts  https://hashscan.io/%s/transaction/%s\n", mark, c.Seq, c.Product, c.Payouts, *network, chain.MirrorTxID(c.SettleTx))
		for _, p := range c.Problems {
			fmt.Println("       ", p)
		}
	}
	fmt.Printf("\n%d of %d receipts on topic %s match the ledger.\n", rep.Verified, rep.Receipts, rep.Topic)
	if rep.Verified != rep.Receipts {
		os.Exit(1)
	}
}
