// Package chain wraps the Hedera (Hiero) Go SDK for what Credits needs:
// accounts, one-transaction multi-party splits, and HCS receipts.
package chain

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RudranshG07/some/internal/hedera"
	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"
)

type Account struct {
	ID  hiero.AccountID
	Key hiero.PrivateKey
}

func ParseAccount(id, key string) (Account, error) {
	aid, err := hiero.AccountIDFromString(strings.TrimSpace(id))
	if err != nil {
		return Account{}, fmt.Errorf("account id %q: %w", id, err)
	}
	k, err := ParseKey(key)
	if err != nil {
		return Account{}, fmt.Errorf("key for %s: %w", id, err)
	}
	return Account{ID: aid, Key: k}, nil
}

// ParseKey accepts DER (portal export) or raw hex keys, ECDSA or ED25519.
func ParseKey(s string) (hiero.PrivateKey, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "0x")
	if k, err := hiero.PrivateKeyFromStringDer(s); err == nil {
		return k, nil
	}
	if k, err := hiero.PrivateKeyFromStringECDSA(s); err == nil {
		return k, nil
	}
	return hiero.PrivateKeyFromString(s)
}

// Chain is a Hedera client whose operator (the Credits treasury) pays fees.
type Chain struct {
	Client   *hiero.Client
	Operator Account
	Network  string // "testnet" or "mainnet"

	// Dry simulates the network: transactions are built, signed and checked
	// but never submitted. Only for local dry runs.
	Dry bool

	mu       sync.Mutex
	prepared map[string]string // txID -> sha256 of the body bytes we prepared
	dryseq   uint64
}

func New(network string, op Account) (*Chain, error) {
	c, err := hedera.Client(network)
	if err != nil {
		return nil, err
	}
	c.SetOperator(op.ID, op.Key)
	return &Chain{Client: c, Operator: op, Network: network, prepared: map[string]string{}}, nil
}

// CAIP2 returns the x402 network id.
func (c *Chain) CAIP2() string { return "hedera:" + c.Network }

func (c *Chain) CreateAccount(initial hiero.Hbar, memo string) (Account, error) {
	key, err := hiero.PrivateKeyGenerateEcdsa()
	if err != nil {
		return Account{}, err
	}
	resp, err := hiero.NewAccountCreateTransaction().
		SetKeyWithoutAlias(key.PublicKey()).
		SetInitialBalance(initial).
		SetMaxAutomaticTokenAssociations(-1).
		SetAccountMemo(memo).
		Execute(c.Client)
	if err != nil {
		return Account{}, err
	}
	rec, err := resp.GetReceipt(c.Client)
	if err != nil {
		return Account{}, err
	}
	if rec.AccountID == nil {
		return Account{}, errors.New("account create: no account id in receipt")
	}
	return Account{ID: *rec.AccountID, Key: key}, nil
}

func (c *Chain) CreateTopic(memo string) (hiero.TopicID, error) {
	resp, err := hiero.NewTopicCreateTransaction().
		SetTopicMemo(memo).
		SetSubmitKey(c.Operator.Key.PublicKey()).
		Execute(c.Client)
	if err != nil {
		return hiero.TopicID{}, err
	}
	rec, err := resp.GetReceipt(c.Client)
	if err != nil {
		return hiero.TopicID{}, err
	}
	if rec.TopicID == nil {
		return hiero.TopicID{}, errors.New("topic create: no topic id in receipt")
	}
	return *rec.TopicID, nil
}

// Publish writes msg to an HCS topic (chunked when over 1 KB) and returns the
// transaction id and sequence number of the first chunk.
func (c *Chain) Publish(topic hiero.TopicID, msg []byte) (string, uint64, error) {
	if c.Dry {
		c.mu.Lock()
		c.dryseq++
		seq := c.dryseq
		c.mu.Unlock()
		return hiero.TransactionIDGenerate(c.Operator.ID).String(), seq, nil
	}
	resps, err := hiero.NewTopicMessageSubmitTransaction().
		SetTopicID(topic).
		SetMessage(msg).
		SetMaxChunks(20).
		ExecuteAll(c.Client)
	if err != nil {
		return "", 0, err
	}
	if len(resps) == 0 {
		return "", 0, errors.New("hcs: no response")
	}
	rec, err := resps[0].GetReceipt(c.Client)
	if err != nil {
		return "", 0, err
	}
	return resps[0].TransactionID.String(), rec.TopicSequenceNumber, nil
}

// Balance reads an account's HBAR balance from the public mirror node; the
// network no longer answers balance queries directly.
func (c *Chain) Balance(id hiero.AccountID) (hiero.Hbar, error) {
	host := "https://testnet.mirrornode.hedera.com"
	if c.Network == "mainnet" {
		host = "https://mainnet-public.mirrornode.hedera.com"
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Get(host + "/api/v1/accounts/" + id.String())
	if err != nil {
		return hiero.Hbar{}, err
	}
	defer resp.Body.Close()
	var body struct {
		Balance struct {
			Balance int64 `json:"balance"`
		} `json:"balance"`
	}
	if resp.StatusCode != http.StatusOK {
		return hiero.Hbar{}, fmt.Errorf("mirror node: account %s: %s", id, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return hiero.Hbar{}, err
	}
	return hiero.HbarFromTinybar(body.Balance.Balance), nil
}

// Leg is one credit in a split: Tinybar goes to Account.
type Leg struct {
	Account hiero.AccountID `json:"-"`
	ID      string          `json:"account"`
	Tinybar int64           `json:"tinybar"`
	Role    string          `json:"role"`  // merchant | source | rebate | credits
	Label   string          `json:"label"` // human name
}

func buildSplit(payer hiero.AccountID, legs []Leg, memo string) (*hiero.TransferTransaction, error) {
	if len(legs) == 0 {
		return nil, errors.New("split: no legs")
	}
	// Merge legs to the same account: Hedera rejects duplicate accounts in one transfer list.
	merged := map[string]int64{}
	order := []hiero.AccountID{}
	var total int64
	for _, l := range legs {
		if l.Tinybar < 0 {
			return nil, fmt.Errorf("split: negative leg for %s", l.Account)
		}
		if l.Tinybar == 0 {
			continue
		}
		k := l.Account.String()
		if _, ok := merged[k]; !ok {
			order = append(order, l.Account)
		}
		merged[k] += l.Tinybar
		total += l.Tinybar
	}
	tx := hiero.NewTransferTransaction()
	if v, ok := merged[payer.String()]; ok {
		// Payer is also a payee (e.g. its own rebate): net it out.
		total -= v
		delete(merged, payer.String())
	}
	tx.AddHbarTransfer(payer, hiero.HbarFromTinybar(-total))
	for _, a := range order {
		if v, ok := merged[a.String()]; ok {
			tx.AddHbarTransfer(a, hiero.HbarFromTinybar(v))
		}
	}
	if len(memo) > 100 {
		memo = memo[:100]
	}
	tx.SetTransactionMemo(memo)
	return tx, nil
}

// ExecuteSplit pays every leg from payer in one atomic TransferTransaction.
// The Credits operator pays the network fee; payer signs for its debit.
func (c *Chain) ExecuteSplit(ctx context.Context, payer Account, legs []Leg, memo string) (string, error) {
	tx, err := buildSplit(payer.ID, legs, memo)
	if err != nil {
		return "", err
	}
	frozen, err := tx.FreezeWith(c.Client)
	if err != nil {
		return "", err
	}
	frozen.Sign(payer.Key)
	if c.Dry {
		return frozen.GetTransactionID().String(), nil
	}
	resp, err := frozen.Execute(c.Client)
	if err != nil {
		return "", err
	}
	if _, err := resp.GetReceipt(c.Client); err != nil {
		return resp.TransactionID.String(), err
	}
	return resp.TransactionID.String(), nil
}

// PrepareSplit builds the split for an outside payer who holds its own key.
// Credits is the fee payer and signs first; the payer adds its signature and
// returns the bytes to SubmitPrepared.
func (c *Chain) PrepareSplit(payer hiero.AccountID, legs []Leg, memo string) (txID, b64 string, err error) {
	tx, err := buildSplit(payer, legs, memo)
	if err != nil {
		return "", "", err
	}
	tx.SetTransactionID(hiero.TransactionIDGenerate(c.Operator.ID))
	frozen, err := tx.FreezeWith(c.Client)
	if err != nil {
		return "", "", err
	}
	frozen.Sign(c.Operator.Key)
	body, err := frozen.ToBytes()
	if err != nil {
		return "", "", err
	}
	id := frozen.GetTransactionID().String()
	c.mu.Lock()
	c.prepared[id] = transfersDigest(frozen.GetHbarTransfers())
	c.mu.Unlock()
	return id, base64.StdEncoding.EncodeToString(body), nil
}

// SubmitPrepared executes a transaction from PrepareSplit after the payer
// signed it. It refuses anything whose transfers differ from what we prepared.
func (c *Chain) SubmitPrepared(ctx context.Context, b64 string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", fmt.Errorf("transaction is not base64: %w", err)
	}
	anyTx, err := hiero.TransactionFromBytes(raw)
	if err != nil {
		return "", fmt.Errorf("transaction does not parse: %w", err)
	}
	tx, ok := anyTx.(hiero.TransferTransaction)
	if !ok {
		if p, ok2 := anyTx.(*hiero.TransferTransaction); ok2 {
			tx = *p
		} else {
			return "", errors.New("not a TransferTransaction")
		}
	}
	id := tx.GetTransactionID().String()
	c.mu.Lock()
	want, known := c.prepared[id]
	c.mu.Unlock()
	if !known {
		return "", errors.New("unknown transaction: prepare it with /v1/attribute first")
	}
	if transfersDigest(tx.GetHbarTransfers()) != want {
		return "", errors.New("transfers differ from the prepared split")
	}
	if c.Dry {
		c.mu.Lock()
		delete(c.prepared, id)
		c.mu.Unlock()
		return id, nil
	}
	resp, err := tx.Execute(c.Client)
	if err != nil {
		return "", err
	}
	if _, err := resp.GetReceipt(c.Client); err != nil {
		return id, err
	}
	c.mu.Lock()
	delete(c.prepared, id)
	c.mu.Unlock()
	return id, nil
}

func transfersDigest(m map[hiero.AccountID]hiero.Hbar) string {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		keys = append(keys, fmt.Sprintf("%s=%d", k.String(), v.AsTinybar()))
	}
	sortStrings(keys)
	h := sha256.Sum256([]byte(strings.Join(keys, ",")))
	return hex.EncodeToString(h[:])
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// HashScanTx links a transaction id ("0.0.1@123.456") on HashScan.
func (c *Chain) HashScanTx(txID string) string {
	return fmt.Sprintf("https://hashscan.io/%s/transaction/%s", c.Network, MirrorTxID(txID))
}

func (c *Chain) HashScanTopic(topic string) string {
	return fmt.Sprintf("https://hashscan.io/%s/topic/%s", c.Network, topic)
}

// MirrorTxID converts "0.0.1@123.456" to the mirror-node form "0.0.1-123-456".
func MirrorTxID(id string) string {
	at := strings.IndexByte(id, '@')
	if at < 0 {
		return id
	}
	acct, ts := id[:at], id[at+1:]
	if q := strings.IndexByte(ts, '?'); q >= 0 {
		ts = ts[:q]
	}
	return acct + "-" + strings.Replace(ts, ".", "-", 1)
}

// Now is overridable in tests.
var Now = time.Now
