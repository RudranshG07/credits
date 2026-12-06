package score

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RudranshG07/some/internal/chain"
)

// Payment is a verified on-chain payment from an agent to a service.
type Payment struct {
	Network string
	Payer   string
	Amount  string // in the asset's smallest unit
	Time    time.Time
}

// Verifier checks that a transaction really paid a service, using free
// public endpoints: JSON-RPC for EVM chains and Solana, the mirror node for
// Hedera.
type Verifier struct {
	HTTP   *http.Client
	RPC    map[string]string // CAIP-2 network -> JSON-RPC URLs, "|" separated, tried in order
	Mirror map[string]string // hedera network -> mirror node URL
	USDC   map[string]string // network -> USDC token, used when a service names no asset
	MaxAge time.Duration
}

// NewVerifier returns a verifier for the networks x402 services use most.
func NewVerifier() *Verifier {
	return &Verifier{
		HTTP: &http.Client{Timeout: 20 * time.Second, Transport: IPv4Transport()},
		RPC: map[string]string{
			"eip155:8453":  "https://base-rpc.publicnode.com|https://mainnet.base.org",
			"eip155:84532": "https://sepolia.base.org",
			"eip155:137":   "https://polygon-bor-rpc.publicnode.com|https://polygon-rpc.com",
			"eip155:42161": "https://arbitrum-one-rpc.publicnode.com|https://arb1.arbitrum.io/rpc",
			"eip155:10":    "https://optimism-rpc.publicnode.com|https://mainnet.optimism.io",
			"solana:5eykt4UsFv8P8NJdTREpY1vzqKqZKvdp": "https://solana-rpc.publicnode.com|https://api.mainnet-beta.solana.com",
			"solana:EtWTRABZaYq6iMfeYKouRu166VU2xqa1": "https://api.devnet.solana.com",
		},
		Mirror: map[string]string{
			"hedera:testnet": "https://testnet.mirrornode.hedera.com",
			"hedera:mainnet": "https://mainnet.mirrornode.hedera.com",
		},
		USDC: map[string]string{
			"eip155:8453":  "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913",
			"eip155:84532": "0x036cbd53842c5426634e7929541ec2318f3dcf7e",
			"eip155:137":   "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359",
			"eip155:42161": "0xaf88d065e77c8cc2239327c5edb3a432268e5831",
			"eip155:10":    "0x0b2c639c533813f4aa9d7837caf62653d097ff85",
			"solana:5eykt4UsFv8P8NJdTREpY1vzqKqZKvdp": "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
			"solana:EtWTRABZaYq6iMfeYKouRu166VU2xqa1": "4zMMC9srt5Ri5X14GAgXhaHii3GnPAEERYPJgZJDncDU",
		},
		MaxAge: 30 * 24 * time.Hour,
	}
}

// Network turns the names x402 v1 used into CAIP-2 ids.
func Network(n string) string {
	switch strings.ToLower(strings.TrimSpace(n)) {
	case "base":
		return "eip155:8453"
	case "base-sepolia":
		return "eip155:84532"
	case "polygon":
		return "eip155:137"
	case "arbitrum":
		return "eip155:42161"
	case "optimism":
		return "eip155:10"
	case "solana":
		return "solana:5eykt4UsFv8P8NJdTREpY1vzqKqZKvdp"
	case "solana-devnet":
		return "solana:EtWTRABZaYq6iMfeYKouRu166VU2xqa1"
	}
	return strings.TrimSpace(n)
}

// Supports reports whether payments on network can be verified.
func (v *Verifier) Supports(network string) bool {
	n := Network(network)
	return v.RPC[n] != "" || v.Mirror[n] != ""
}

// Verify checks that tx is a successful payment on network to payTo in
// asset (the service's quoted token; empty means USDC, or HBAR on Hedera).
func (v *Verifier) Verify(ctx context.Context, network, tx, payTo, asset string) (Payment, error) {
	n := Network(network)
	var p Payment
	var err error
	switch {
	case strings.HasPrefix(n, "eip155:") && v.RPC[n] != "":
		p, err = v.evm(ctx, n, tx, payTo, asset)
	case strings.HasPrefix(n, "solana:") && v.RPC[n] != "":
		p, err = v.solana(ctx, n, tx, payTo, asset)
	case strings.HasPrefix(n, "hedera:") && v.Mirror[n] != "":
		p, err = v.hedera(ctx, n, tx, payTo, asset)
	default:
		return p, fmt.Errorf("payments on %s cannot be checked yet", network)
	}
	if err != nil {
		return p, err
	}
	if v.MaxAge > 0 && time.Since(p.Time) > v.MaxAge {
		return p, fmt.Errorf("the payment is older than %d days", int(v.MaxAge.Hours()/24))
	}
	p.Network = n
	return p, nil
}

// rpc calls each endpoint in turn until one answers. "Not found" is an
// answer; a refusal or an outage moves on to the next endpoint.
func (v *Verifier) rpc(ctx context.Context, endpoints, method string, params []any, out any) error {
	var err error
	for _, ep := range strings.Split(endpoints, "|") {
		if err = v.rpcOne(ctx, ep, method, params, out); err == nil || errors.Is(err, errNotFound) {
			return err
		}
	}
	return err
}

var errNotFound = errors.New("transaction not found")

func (v *Verifier) rpcOne(ctx context.Context, endpoint, method string, params []any, out any) error {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := v.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach the %s node: %v", method, short(err))
	}
	defer resp.Body.Close()
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return fmt.Errorf("node answered %d", resp.StatusCode)
	}
	if env.Error != nil {
		return errors.New("node: " + env.Error.Message)
	}
	if len(env.Result) == 0 || string(env.Result) == "null" {
		return errNotFound
	}
	return json.Unmarshal(env.Result, out)
}

const transferTopic = "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"

func (v *Verifier) evm(ctx context.Context, n, tx, payTo, asset string) (Payment, error) {
	var p Payment
	tx = strings.ToLower(strings.TrimSpace(tx))
	if len(tx) != 66 || !strings.HasPrefix(tx, "0x") {
		return p, errors.New("an EVM transaction hash is 0x followed by 64 hex characters")
	}
	token := strings.ToLower(asset)
	if token == "" {
		token = v.USDC[n]
	}
	want := strings.TrimPrefix(strings.ToLower(payTo), "0x")
	var rc struct {
		Status      string `json:"status"`
		BlockNumber string `json:"blockNumber"`
		Logs        []struct {
			Address string   `json:"address"`
			Topics  []string `json:"topics"`
			Data    string   `json:"data"`
		} `json:"logs"`
	}
	if err := v.rpc(ctx, v.RPC[n], "eth_getTransactionReceipt", []any{tx}, &rc); err != nil {
		return p, err
	}
	if rc.Status != "0x1" {
		return p, errors.New("the transaction failed on-chain")
	}
	total := new(big.Int)
	for _, lg := range rc.Logs {
		if strings.ToLower(lg.Address) != token || len(lg.Topics) < 3 || strings.ToLower(lg.Topics[0]) != transferTopic {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(lg.Topics[2]), want) {
			continue
		}
		amt, ok := new(big.Int).SetString(strings.TrimPrefix(lg.Data, "0x"), 16)
		if !ok || amt.Sign() <= 0 {
			continue
		}
		total.Add(total, amt)
		p.Payer = "0x" + lg.Topics[1][len(lg.Topics[1])-40:]
	}
	if total.Sign() <= 0 {
		return p, errors.New("the transaction did not pay this service's address in its quoted token")
	}
	p.Amount = total.String()
	var blk struct {
		Timestamp string `json:"timestamp"`
	}
	if err := v.rpc(ctx, v.RPC[n], "eth_getBlockByNumber", []any{rc.BlockNumber, false}, &blk); err != nil {
		return p, err
	}
	sec, err := strconv.ParseInt(strings.TrimPrefix(blk.Timestamp, "0x"), 16, 64)
	if err != nil {
		return p, errors.New("bad block time")
	}
	p.Time = time.Unix(sec, 0)
	return p, nil
}

func (v *Verifier) solana(ctx context.Context, n, sig, payTo, asset string) (Payment, error) {
	var p Payment
	sig = strings.TrimSpace(sig)
	if len(sig) < 80 || len(sig) > 90 {
		return p, errors.New("a Solana transaction signature is about 88 base58 characters")
	}
	mint := asset
	if mint == "" {
		mint = v.USDC[n]
	}
	type bal struct {
		Mint          string `json:"mint"`
		Owner         string `json:"owner"`
		UITokenAmount struct {
			Amount string `json:"amount"`
		} `json:"uiTokenAmount"`
	}
	var tx struct {
		BlockTime int64 `json:"blockTime"`
		Meta      struct {
			Err  json.RawMessage `json:"err"`
			Pre  []bal           `json:"preTokenBalances"`
			Post []bal           `json:"postTokenBalances"`
		} `json:"meta"`
	}
	opts := map[string]any{"encoding": "json", "maxSupportedTransactionVersion": 0, "commitment": "confirmed"}
	if err := v.rpc(ctx, v.RPC[n], "getTransaction", []any{sig, opts}, &tx); err != nil {
		return p, err
	}
	if len(tx.Meta.Err) > 0 && string(tx.Meta.Err) != "null" {
		return p, errors.New("the transaction failed on-chain")
	}
	change := map[string]*big.Int{}
	add := func(bs []bal, sign int64) {
		for _, b := range bs {
			if b.Mint != mint {
				continue
			}
			amt, ok := new(big.Int).SetString(b.UITokenAmount.Amount, 10)
			if !ok {
				continue
			}
			if change[b.Owner] == nil {
				change[b.Owner] = new(big.Int)
			}
			change[b.Owner].Add(change[b.Owner], amt.Mul(amt, big.NewInt(sign)))
		}
	}
	add(tx.Meta.Pre, -1)
	add(tx.Meta.Post, 1)
	got := change[payTo]
	if got == nil || got.Sign() <= 0 {
		return p, errors.New("the transaction did not pay this service's address in its quoted token")
	}
	for owner, d := range change {
		if d.Sign() < 0 && (p.Payer == "" || d.Cmp(change[p.Payer]) < 0) {
			p.Payer = owner
		}
	}
	p.Amount, p.Time = got.String(), time.Unix(tx.BlockTime, 0)
	return p, nil
}

func (v *Verifier) hedera(ctx context.Context, n, txID, payTo, asset string) (Payment, error) {
	var p Payment
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, v.Mirror[n]+"/api/v1/transactions/"+chain.MirrorTxID(strings.TrimSpace(txID)), nil)
	resp, err := v.HTTP.Do(req)
	if err != nil {
		return p, fmt.Errorf("could not reach the mirror node: %v", short(err))
	}
	defer resp.Body.Close()
	var out struct {
		Transactions []struct {
			Result    string `json:"result"`
			Consensus string `json:"consensus_timestamp"`
			Transfers []struct {
				Account string `json:"account"`
				Amount  int64  `json:"amount"`
			} `json:"transfers"`
			TokenTransfers []struct {
				Token   string `json:"token_id"`
				Account string `json:"account"`
				Amount  int64  `json:"amount"`
			} `json:"token_transfers"`
		} `json:"transactions"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&out) != nil || len(out.Transactions) == 0 {
		return p, errors.New("transaction not found")
	}
	t := out.Transactions[0]
	if t.Result != "SUCCESS" {
		return p, errors.New("the transaction failed on-chain")
	}
	net := map[string]int64{}
	if asset == "" || asset == "0.0.0" {
		for _, tr := range t.Transfers {
			net[tr.Account] += tr.Amount
		}
	} else {
		for _, tr := range t.TokenTransfers {
			if tr.Token == asset {
				net[tr.Account] += tr.Amount
			}
		}
	}
	if net[payTo] <= 0 {
		return p, errors.New("the transaction did not pay this service's account")
	}
	for acct, amt := range net {
		if amt < 0 && (p.Payer == "" || amt < net[p.Payer]) {
			p.Payer = acct
		}
	}
	sec, _ := strconv.ParseFloat(t.Consensus, 64)
	p.Amount, p.Time = strconv.FormatInt(net[payTo], 10), time.Unix(int64(sec), 0)
	return p, nil
}
