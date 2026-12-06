// Command setup provisions the demo on Hedera testnet from one funded account
// (CREDITS_ID / CREDITS_KEY in .env): the shopping agent wallet, the user's
// rebate wallet, the merchant, one account per house source, and the HCS
// receipt topic. It writes them to .env.local and never overwrites values
// that already exist there.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"

	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"

	"github.com/RudranshG07/some/internal/chain"
	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/market"
	"github.com/RudranshG07/some/internal/sources"
)

func main() {
	agentHbar := flag.Float64("agent-hbar", 100, "HBAR to fund the shopping agent wallet with")
	flag.Parse()

	config.LoadDotenv(".env", ".env.local")
	network := config.Get("HEDERA_NETWORK", "testnet")
	if network != "testnet" {
		log.Fatal("setup only provisions testnet")
	}
	id, err := config.Must("CREDITS_ID")
	check(err)
	key, err := config.Must("CREDITS_KEY")
	check(err)
	op, err := chain.ParseAccount(id, key)
	check(err)
	c, err := chain.New(network, op)
	check(err)

	bal, err := c.Balance(op.ID)
	check(err)
	fmt.Printf("Credits treasury %s balance: %s\n", op.ID, bal)

	existing := readEnvLocal()
	add := map[string]string{}
	need := func(k string) bool { _, ok := existing[k]; return !ok && os.Getenv(k) == "" }

	mk := func(name string, hbar float64, memo string) chain.Account {
		a, err := c.CreateAccount(hiero.HbarFrom(hbar, hiero.HbarUnits.Hbar), memo)
		check(err)
		fmt.Printf("  created %-28s %s\n", name, a.ID)
		return a
	}

	if need("AGENT_ID") {
		a := mk("shopping agent wallet", *agentHbar, "Credits demo shopping agent")
		add["AGENT_ID"], add["AGENT_KEY"] = a.ID.String(), a.Key.StringDer()
	}
	if need("USER_ID") {
		a := mk("user rebate wallet", 0, "Credits demo user")
		add["USER_ID"] = a.ID.String()
	}
	if need("MERCHANT_ID") {
		a := mk("merchant (demo store)", 0, "Credits demo merchant")
		add["MERCHANT_ID"] = a.ID.String()
	}
	for _, src := range market.Sources {
		k := sources.AccountEnv(src.ID)
		if need(k) {
			a := mk("source "+src.Name, 0, "Credits demo source "+src.ID)
			add[k] = a.ID.String()
		}
	}
	if need("VISITOR_SOURCE_ACCOUNT") {
		a := mk("visitor-written source", 0, "Credits demo visitor source")
		add["VISITOR_SOURCE_ACCOUNT"] = a.ID.String()
	}
	if need("HCS_TOPIC") {
		t, err := c.CreateTopic("Credits: purchase attribution receipts")
		check(err)
		fmt.Printf("  created %-28s %s\n", "HCS receipt topic", t)
		add["HCS_TOPIC"] = t.String()
	}

	if len(add) == 0 {
		fmt.Println("Nothing to create; .env.local is complete.")
		return
	}
	f, err := os.OpenFile(".env.local", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	check(err)
	defer f.Close()
	keys := make([]string, 0, len(add))
	for k := range add {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(f, "%s=%s\n", k, add[k])
	}
	fmt.Printf("Wrote %d values to .env.local\n", len(add))
}

func readEnvLocal() map[string]string {
	m := map[string]string{}
	b, err := os.ReadFile(".env.local")
	if err != nil {
		return m
	}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && !strings.HasPrefix(k, "#") {
			m[k] = v
		}
	}
	return m
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
