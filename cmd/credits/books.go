package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RudranshG07/some/internal/audit"
	"github.com/RudranshG07/some/internal/config"
)

// Books is Credits' profit and loss since launch: what it earned for its
// work and what it paid for its inputs. Hedera fees come straight from the
// mirror node, so anyone can check them.
type Books struct {
	Time     time.Time `json:"time"`
	Accounts []string  `json:"accounts"` // Credits' Hedera accounts: treasury, shopping agent
	Revenue  struct {
		HBARTinybar        int64 `json:"hbarTinybar"`        // lookups, settlement API, commission
		OutsideHBARTinybar int64 `json:"outsideHbarTinybar"` // the part paid by agents that are not ours
		USDC               int64 `json:"usdc"`               // lookups on Base, 6 decimals
		OutsideUSDC        int64 `json:"outsideUsdc"`
		PaidCalls          int   `json:"paidCalls"`
		OutsideTeamsPaid   int   `json:"outsideTeamsPaid"`
	} `json:"revenue"`
	Costs struct {
		HederaFeesTinybar int64   `json:"hederaFeesTinybar"` // network fees our accounts paid, from the mirror node
		HederaTxs         int     `json:"hederaTxs"`
		HCSMessages       int     `json:"hcsMessages"`
		ResearchTinybar   int64   `json:"researchTinybar"` // x402 payments our agent made for research
		BaseGasWei        string  `json:"baseGasWei"`      // ERC-8004 posts on Base
		BasePosts         int     `json:"basePosts"`
		AIUSD             float64 `json:"aiUsd"`      // model calls at list price
		HostingUSD        float64 `json:"hostingUsd"` // Oracle Always Free
	} `json:"costs"`
	Net struct {
		HBARTinybar int64   `json:"hbarTinybar"` // HBAR revenue minus HBAR costs
		USD         float64 `json:"usd"`         // USDC revenue minus AI spend and Base gas
	} `json:"net"`
	// Gas Credits bought itself: USDC swapped for ETH on Uniswap v3.
	Uniswap struct {
		Refuels   int      `json:"refuels"`
		SpentUSDC int64    `json:"spentUsdc"`
		GotWei    string   `json:"gotWei"`
		LastTxs   []string `json:"lastTxs,omitempty"`
	} `json:"uniswap"`
	ETHUSD float64 `json:"ethUsd,omitempty"`

	Mirror    string `json:"mirror"`
	Published *struct {
		Seq  uint64    `json:"seq"`
		Time time.Time `json:"time"`
	} `json:"published,omitempty"`
}

type bookkeeper struct {
	s        *server
	mu       sync.Mutex
	feesAt   time.Time
	fees     int64
	txs, hcs int
	aiPath   string
	aiBefore float64 // AI spend from earlier runs of the server
	lastPath string
}

func newBookkeeper(s *server) *bookkeeper {
	b := &bookkeeper{s: s, aiPath: config.Get("AI_SPEND_PATH", "data/ai-spend.json"), lastPath: config.Get("BOOKS_PATH", "data/books.last.json")}
	if raw, err := os.ReadFile(b.aiPath); err == nil {
		var v struct {
			USD float64 `json:"usd"`
		}
		if json.Unmarshal(raw, &v) == nil {
			b.aiBefore = v.USD
		}
	}
	return b
}

func (b *bookkeeper) accounts() []string {
	out := []string{b.s.chain.Operator.ID.String()}
	if b.s.agent != nil && b.s.agent.Wallet.ID.String() != out[0] {
		out = append(out, b.s.agent.Wallet.ID.String())
	}
	return out
}

// hederaFees sums the network fees our accounts paid, read from the mirror
// node. Cached for ten minutes.
func (b *bookkeeper) hederaFees(ctx context.Context) (int64, int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if time.Since(b.feesAt) < 10*time.Minute || b.s.chain.Dry {
		return b.fees, b.txs, b.hcs
	}
	mirror := audit.MirrorURL(b.s.chain.Network)
	hc := &http.Client{Timeout: 20 * time.Second}
	var fees int64
	txs, hcs := 0, 0
	seen := map[string]bool{}
	for _, acct := range b.accounts() {
		next := "/api/v1/transactions?account.id=" + acct + "&limit=100&order=asc"
		for pages := 0; next != "" && pages < 200; pages++ {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, mirror+next, nil)
			resp, err := hc.Do(req)
			if err != nil {
				return b.fees, b.txs, b.hcs
			}
			var d struct {
				Transactions []struct {
					ID   string `json:"transaction_id"`
					Fee  int64  `json:"charged_tx_fee"`
					Name string `json:"name"`
				} `json:"transactions"`
				Links struct {
					Next string `json:"next"`
				} `json:"links"`
			}
			err = json.NewDecoder(resp.Body).Decode(&d)
			resp.Body.Close()
			if err != nil {
				return b.fees, b.txs, b.hcs
			}
			for _, t := range d.Transactions {
				if seen[t.ID] || !strings.HasPrefix(t.ID, acct+"-") {
					continue // paid by someone else, e.g. the x402 facilitator
				}
				seen[t.ID] = true
				fees += t.Fee
				txs++
				if t.Name == "CONSENSUSSUBMITMESSAGE" {
					hcs++
				}
			}
			next = d.Links.Next
		}
	}
	b.fees, b.txs, b.hcs, b.feesAt = fees, txs, hcs, time.Now()
	return fees, txs, hcs
}

func ethUSD(ctx context.Context) float64 {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.coinbase.com/v2/prices/ETH-USD/spot", nil)
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	var d struct {
		Data struct {
			Amount string `json:"amount"`
		} `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&d) != nil {
		return 0
	}
	v, _ := strconv.ParseFloat(d.Data.Amount, 64)
	return v
}

func (b *bookkeeper) aiUSD() float64 {
	if b.s.llm == nil {
		return b.aiBefore
	}
	total := b.aiBefore + b.s.llm.Stats().ListCostUSD
	raw, _ := json.Marshal(map[string]float64{"usd": total})
	_ = os.WriteFile(b.aiPath, raw, 0o644)
	return total
}

func (b *bookkeeper) compute(ctx context.Context) Books {
	var bk Books
	bk.Time = time.Now().UTC()
	bk.Accounts = b.accounts()
	bk.Mirror = audit.MirrorURL(b.s.chain.Network)
	l := b.s.store.Ledger(0)
	bk.Revenue.HBARTinybar = l.APIFees + l.CreditsCut
	bk.Revenue.OutsideHBARTinybar = l.OutsideAPIFees + l.CreditsCutOutside
	bk.Revenue.USDC = l.APIFeesUSDC
	bk.Revenue.OutsideUSDC = l.OutsideAPIFeesUSDC
	bk.Revenue.PaidCalls = l.APICalls
	bk.Revenue.OutsideTeamsPaid = l.OutsideTeamsPaid
	bk.Costs.HederaFeesTinybar, bk.Costs.HederaTxs, bk.Costs.HCSMessages = b.hederaFees(ctx)
	bk.Costs.ResearchTinybar = l.ResearchSpend
	gas := new(big.Int)
	if o := b.s.chainID; o != nil {
		o.mu.Lock()
		for _, p := range o.posted {
			if v, ok := new(big.Int).SetString(p.FeeWei, 10); ok {
				gas.Add(gas, v)
			}
			bk.Costs.BasePosts++
		}
		o.mu.Unlock()
	}
	if extra, ok := new(big.Int).SetString(config.Get("BASE_GAS_EXTRA_WEI", "0"), 10); ok {
		gas.Add(gas, extra) // gas spent outside the log, e.g. registering Credits
	}
	bk.Costs.BaseGasWei = gas.String()
	bk.Costs.AIUSD = b.aiUSD()
	got := new(big.Int)
	for _, e := range refuels() {
		bk.Uniswap.Refuels++
		v, _ := strconv.ParseInt(e.SpentUSDC, 10, 64)
		bk.Uniswap.SpentUSDC += v
		if w, ok := new(big.Int).SetString(e.GotWei, 10); ok {
			got.Add(got, w)
		}
		bk.Uniswap.LastTxs = e.Txs
	}
	bk.Uniswap.GotWei = got.String()
	bk.Net.HBARTinybar = bk.Revenue.HBARTinybar - bk.Costs.HederaFeesTinybar - bk.Costs.ResearchTinybar
	gasETH, _ := new(big.Float).Quo(new(big.Float).SetInt(gas), big.NewFloat(1e18)).Float64()
	if gasETH > 0 {
		bk.ETHUSD = ethUSD(ctx)
	}
	bk.Net.USD = float64(bk.Revenue.USDC)/1e6 - bk.Costs.AIUSD - gasETH*bk.ETHUSD
	if raw, err := os.ReadFile(b.lastPath); err == nil {
		var p struct {
			Seq  uint64    `json:"seq"`
			Time time.Time `json:"time"`
		}
		if json.Unmarshal(raw, &p) == nil && p.Seq > 0 {
			bk.Published = &struct {
				Seq  uint64    `json:"seq"`
				Time time.Time `json:"time"`
			}{p.Seq, p.Time}
		}
	}
	return bk
}

// publish puts the books on HCS: one short message, so the ledger's history
// is public and ordered.
func (b *bookkeeper) publish(ctx context.Context) (uint64, error) {
	bk := b.compute(ctx)
	msg, _ := json.Marshal(map[string]any{"v": 1, "kind": "books", "time": bk.Time, "accounts": bk.Accounts,
		"revenue": bk.Revenue, "costs": bk.Costs, "net": bk.Net})
	if len(msg) > 1000 {
		return 0, fmt.Errorf("books message too long: %d bytes", len(msg))
	}
	_, seq, err := b.s.chain.Publish(b.s.topic, msg)
	if err != nil {
		return 0, err
	}
	raw, _ := json.Marshal(map[string]any{"seq": seq, "time": time.Now().UTC()})
	_ = os.WriteFile(b.lastPath, raw, 0o644)
	return seq, nil
}

// run publishes the books once a day (and soon after start if the last
// entry is older than that).
func (b *bookkeeper) run(every time.Duration) {
	for {
		wait := time.Minute
		if raw, err := os.ReadFile(b.lastPath); err == nil {
			var p struct {
				Time time.Time `json:"time"`
			}
			if json.Unmarshal(raw, &p) == nil {
				wait = max(time.Minute, time.Until(p.Time.Add(every)))
			}
		}
		time.Sleep(wait)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		if seq, err := b.publish(ctx); err != nil {
			slog.Warn("books not published", "err", err)
			_ = os.WriteFile(b.lastPath+".err", []byte(err.Error()), 0o644)
			time.Sleep(time.Hour)
		} else {
			slog.Info("books on HCS", "seq", seq)
		}
		cancel()
	}
}

func (s *server) handleBooks(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	writeJSON(w, 200, s.books.compute(ctx))
}
