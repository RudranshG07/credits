// Package audit re-checks Credits receipts against the ledger using only
// public data: it reads the HCS topic from a Hedera mirror node and confirms
// each settlement transaction moved exactly the payouts the receipt claims.
// No trust in the Credits server is needed.
package audit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/RudranshG07/some/internal/chain"
	"github.com/RudranshG07/some/internal/engine"
)

func MirrorURL(network string) string {
	if network == "mainnet" {
		return "https://mainnet.mirrornode.hedera.com"
	}
	return "https://testnet.mirrornode.hedera.com"
}

type Check struct {
	Seq      uint64   `json:"seq"`
	SettleTx string   `json:"settleTx"`
	Product  string   `json:"product"`
	OK       bool     `json:"ok"`
	Status   string   `json:"status"` // SUCCESS or the chain's result
	Problems []string `json:"problems,omitempty"`
	Payouts  int      `json:"payouts"`
}

type Report struct {
	Topic    string  `json:"topic"`
	Receipts int     `json:"receipts"`
	Verified int     `json:"verified"`
	Checks   []Check `json:"checks"`
}

type Auditor struct {
	Mirror string
	HTTP   *http.Client
}

func New(network string) *Auditor {
	return &Auditor{Mirror: MirrorURL(network), HTTP: &http.Client{Timeout: 20 * time.Second}}
}

type mirrorMessage struct {
	Message        string `json:"message"`
	SequenceNumber uint64 `json:"sequence_number"`
	ChunkInfo      *struct {
		InitialTransactionID struct {
			AccountID             string `json:"account_id"`
			TransactionValidStart string `json:"transaction_valid_start"`
		} `json:"initial_transaction_id"`
		Number int `json:"number"`
		Total  int `json:"total"`
	} `json:"chunk_info"`
}

// Messages returns the topic's receipts, reassembling chunked messages.
func (a *Auditor) Messages(ctx context.Context, topic string, limit int) (map[uint64][]byte, error) {
	url := fmt.Sprintf("%s/api/v1/topics/%s/messages?limit=100&order=asc", a.Mirror, topic)
	type part struct {
		n    int
		data []byte
	}
	groups := map[string][]part{}
	firstSeq := map[string]uint64{}
	total := map[string]int{}
	for url != "" && len(firstSeq) < limit {
		var page struct {
			Messages []mirrorMessage `json:"messages"`
			Links    struct {
				Next string `json:"next"`
			} `json:"links"`
		}
		if err := a.get(ctx, url, &page); err != nil {
			return nil, err
		}
		for _, m := range page.Messages {
			b, err := base64.StdEncoding.DecodeString(m.Message)
			if err != nil {
				continue
			}
			key, n, t := fmt.Sprint(m.SequenceNumber), 1, 1
			if m.ChunkInfo != nil && m.ChunkInfo.Total > 1 {
				key = m.ChunkInfo.InitialTransactionID.AccountID + "@" + m.ChunkInfo.InitialTransactionID.TransactionValidStart
				n, t = m.ChunkInfo.Number, m.ChunkInfo.Total
			}
			if _, ok := firstSeq[key]; !ok {
				firstSeq[key] = m.SequenceNumber
			}
			groups[key] = append(groups[key], part{n, b})
			total[key] = t
		}
		url = ""
		if page.Links.Next != "" {
			url = a.Mirror + page.Links.Next
		}
	}
	out := map[uint64][]byte{}
	for k, ps := range groups {
		if len(ps) != total[k] {
			continue // incomplete chunk set
		}
		sort.Slice(ps, func(i, j int) bool { return ps[i].n < ps[j].n })
		var buf []byte
		for _, p := range ps {
			buf = append(buf, p.data...)
		}
		out[firstSeq[k]] = buf
	}
	return out, nil
}

type mirrorTx struct {
	Transactions []struct {
		Result    string `json:"result"`
		Name      string `json:"name"`
		Transfers []struct {
			Account string `json:"account"`
			Amount  int64  `json:"amount"`
		} `json:"transfers"`
	} `json:"transactions"`
}

// Verify checks every purchase receipt on the topic.
func (a *Auditor) Verify(ctx context.Context, topic string) (*Report, error) {
	msgs, err := a.Messages(ctx, topic, 500)
	if err != nil {
		return nil, err
	}
	seqs := make([]uint64, 0, len(msgs))
	for s := range msgs {
		seqs = append(seqs, s)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })

	rep := &Report{Topic: topic}
	for _, seq := range seqs {
		var s engine.Summary
		if json.Unmarshal(msgs[seq], &s) != nil || s.Kind != "purchase" || s.SettleTx == "" {
			continue
		}
		rep.Receipts++
		c := Check{Seq: seq, SettleTx: s.SettleTx, Product: s.Product, Payouts: len(s.Payouts)}
		c.Problems, c.Status = a.checkOne(ctx, s)
		c.OK = len(c.Problems) == 0
		if c.OK {
			rep.Verified++
		}
		rep.Checks = append(rep.Checks, c)
	}
	return rep, nil
}

func (a *Auditor) checkOne(ctx context.Context, s engine.Summary) ([]string, string) {
	var tx mirrorTx
	if err := a.get(ctx, a.Mirror+"/api/v1/transactions/"+chain.MirrorTxID(s.SettleTx), &tx); err != nil {
		return []string{"transaction not found on the mirror node: " + err.Error()}, ""
	}
	if len(tx.Transactions) == 0 {
		return []string{"transaction not found"}, ""
	}
	t := tx.Transactions[0]
	var problems []string
	if t.Result != "SUCCESS" {
		problems = append(problems, "transaction result "+t.Result)
	}
	net := map[string]int64{}
	for _, tr := range t.Transfers {
		net[tr.Account] += tr.Amount
	}
	// Every payee must have received exactly its payout. The Credits account
	// also paid the network fee, so its net is only checked to be no more than its cut.
	want := map[string]int64{}
	var credits string
	for _, p := range s.Payouts {
		want[p.Account] += p.Tinybar
		if p.Role == "credits" {
			credits = p.Account
		}
	}
	// The account that funded the transaction can also be a payee, for
	// example an outside agent that earns the referral share on its own
	// purchase. Its net includes what it paid, so it gets the same check.
	payer := ""
	for acct, amt := range net {
		if payer == "" || amt < net[payer] {
			payer = acct
		}
	}
	for acct, amt := range want {
		got := net[acct]
		if acct == credits || acct == payer {
			if got > amt {
				problems = append(problems, fmt.Sprintf("%s got %d, more than its cut %d", acct, got, amt))
			}
			continue
		}
		if got != amt {
			problems = append(problems, fmt.Sprintf("%s received %d tinybar, receipt says %d", acct, got, amt))
		}
	}
	// Influence shares must add up and flagged sources must earn nothing.
	var shares float64
	for _, src := range s.Sources {
		shares += src.Share
		if src.Flagged {
			for _, p := range s.Payouts {
				if p.Role == "source" && p.Account == src.Account {
					problems = append(problems, "flagged source "+src.ID+" was paid")
				}
			}
		}
	}
	if shares > 0 && (shares < 0.99 || shares > 1.01) {
		problems = append(problems, fmt.Sprintf("influence shares sum to %.3f", shares))
	}
	return problems, t.Result
}

func (a *Auditor) get(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("mirror %s: %d", strings.TrimPrefix(url, a.Mirror), resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
