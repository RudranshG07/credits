// Command erc8004 registers Credits as an ERC-8004 agent on Base and reads
// any agent's registration.
//
//	go run ./cmd/erc8004 show 42
//	go run ./cmd/erc8004 register https://creditspay.duckdns.org/agent.json
//	go run ./cmd/erc8004 set-uri <id> <uri>
//	go run ./cmd/erc8004 scan 1000 [seed] [--publish]
//	go run ./cmd/erc8004 refuel [usdc-units] [--force]
//
// Writes use BASE_AGENT_KEY from .env; reads need no key.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/erc8004"
	"github.com/RudranshG07/some/internal/evm"
	"github.com/RudranshG07/some/internal/uniswap"
)

var rpcs = []string{"https://base-rpc.publicnode.com", "https://mainnet.base.org"}

func main() {
	config.LoadDotenv(".env", ".env.local")
	if len(os.Args) < 2 || len(os.Args) < 3 && os.Args[1] != "refuel" {
		fmt.Fprintln(os.Stderr, "usage: erc8004 show <id> | register <uri> | set-uri <id> <uri> | scan <n> [seed] | refuel [usdc-units] [--force]")
		os.Exit(2)
	}
	key := config.Get("BASE_AGENT_KEY", "")
	if key == "" {
		key = "0x" + strings.Repeat("11", 32) // read-only use
	}
	w, err := evm.NewWallet(rpcs, erc8004.BaseChainID, key)
	if err != nil {
		fail(err)
	}
	c := erc8004.New(w)
	if os.Args[1] == "refuel" {
		refuel(w)
		return
	}
	if os.Args[1] == "scan" {
		n, _ := strconv.Atoi(os.Args[2])
		seed := int64(20261206)
		publish := false
		for _, x := range os.Args[3:] {
			if x == "--publish" {
				publish = true
			} else if v, err := strconv.ParseInt(x, 10, 64); err == nil {
				seed = v
			}
		}
		if err := scan(c, n, seed, publish); err != nil {
			fail(err)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	switch os.Args[1] {
	case "show":
		id, _ := new(big.Int).SetString(os.Args[2], 10)
		owner, err := c.Owner(ctx, id)
		if err != nil {
			fail(err)
		}
		uri, _ := c.AgentURI(ctx, id)
		fmt.Println("owner:", owner)
		fmt.Printf("uri:   %.120s\n", uri)
		reg, err := c.Fetch(ctx, uri)
		if err != nil {
			fail(err)
		}
		b, _ := json.MarshalIndent(reg, "", "  ")
		fmt.Println(string(b))
	case "register":
		bal, err := w.Balance(ctx)
		if err != nil {
			fail(err)
		}
		fmt.Println("wallet", w.Address, "balance wei", bal)
		id, tx, err := c.Register(ctx, os.Args[2])
		if err != nil {
			fail(fmt.Errorf("%v (tx %s)", err, tx))
		}
		fmt.Println("agentId:", id, "tx:", "https://basescan.org/tx/"+tx)
	case "set-uri":
		id, _ := new(big.Int).SetString(os.Args[2], 10)
		tx, err := c.SetAgentURI(ctx, id, os.Args[3])
		if err != nil {
			fail(err)
		}
		fmt.Println("tx:", "https://basescan.org/tx/"+tx)
	default:
		fail(fmt.Errorf("unknown command %q", os.Args[1]))
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "erc8004:", err)
	os.Exit(1)
}

// refuel swaps USDC for ETH on Uniswap v3 when the wallet is low on gas.
// --force refuels even when the tank is full, for a demo.
func refuel(w *evm.Wallet) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	r := uniswap.Refuel{MinWei: big.NewInt(int64(config.Int("BASE_REFUEL_BELOW_WEI", 100_000_000_000_000))), MaxUSDC: big.NewInt(200_000), SlippageBps: 100}
	for _, a := range os.Args[2:] {
		if a == "--force" {
			bal, err := w.Balance(ctx)
			if err != nil {
				fail(err)
			}
			r.MinWei = new(big.Int).Add(bal, big.NewInt(1))
		} else if n, err := strconv.ParseInt(a, 10, 64); err == nil {
			r.MaxUSDC = big.NewInt(n)
		}
	}
	res, err := r.Run(ctx, w)
	if errors.Is(err, uniswap.ErrNotNeeded) {
		fmt.Println("gas tank is full enough; pass --force to refuel anyway")
		return
	}
	if err != nil {
		fail(err)
	}
	entry, _ := json.Marshal(map[string]any{"time": time.Now().UTC(), "spentUsdc": res.SpentUSDC.String(), "gotWei": res.GotWei.String(), "txs": res.Txs})
	if f, err := os.OpenFile(config.Get("REFUEL_LOG", "data/refuel.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		f.Write(append(entry, '\n'))
		f.Close()
	}
	fmt.Printf("swapped %s USDC units for %s wei (quoted %s) on Uniswap v3\n", res.SpentUSDC, res.GotWei, res.QuotedWei)
	for _, h := range res.Txs {
		fmt.Println("  https://basescan.org/tx/" + h)
	}
}
