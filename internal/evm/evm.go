// Package evm sends and reads transactions on EVM chains (Base) with no
// dependency beyond secp256k1 and keccak: JSON-RPC, ABI encoding of the
// few types Credits needs, and EIP-1559 transactions.
package evm

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"golang.org/x/crypto/sha3"
)

func Keccak(b ...[]byte) []byte {
	h := sha3.NewLegacyKeccak256()
	for _, x := range b {
		h.Write(x)
	}
	return h.Sum(nil)
}

// Selector is the 4-byte function selector of a signature like "register(string)".
func Selector(sig string) []byte { return Keccak([]byte(sig))[:4] }

// Address parses a 0x address.
func Address(s string) ([]byte, error) {
	b, err := hex.DecodeString(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "0x"))
	if err != nil || len(b) != 20 {
		return nil, fmt.Errorf("evm: bad address %q", s)
	}
	return b, nil
}

// --- ABI ---------------------------------------------------------------

// Arg is one ABI argument. Static: Uint, Int, Addr, Bytes32. Dynamic: Str, Bytes.
type Arg struct {
	kind byte
	n    *big.Int
	b    []byte
}

func Uint(n *big.Int) Arg   { return Arg{kind: 'u', n: n} }
func Uint64(n uint64) Arg   { return Arg{kind: 'u', n: new(big.Int).SetUint64(n)} }
func Int(n int64) Arg       { return Arg{kind: 'i', n: big.NewInt(n)} }
func Addr(a []byte) Arg     { return Arg{kind: 'a', b: a} }
func Bytes32(b []byte) Arg  { return Arg{kind: 'h', b: b} }
func Str(s string) Arg      { return Arg{kind: 's', b: []byte(s)} }
func DynBytes(b []byte) Arg { return Arg{kind: 's', b: b} }
func (a Arg) dynamic() bool { return a.kind == 's' }
func pad32(b []byte) []byte { return append(make([]byte, 32-len(b)), b...) }
func padRight(b []byte) []byte {
	if r := len(b) % 32; r != 0 {
		return append(append([]byte{}, b...), make([]byte, 32-r)...)
	}
	return b
}

func (a Arg) head() []byte {
	switch a.kind {
	case 'u':
		return pad32(a.n.Bytes())
	case 'i': // two's complement
		if a.n.Sign() >= 0 {
			return pad32(a.n.Bytes())
		}
		m := new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 256), a.n)
		return pad32(m.Bytes())
	case 'a':
		return pad32(a.b)
	case 'h':
		out := make([]byte, 32)
		copy(out, a.b)
		return out
	}
	return nil
}

// Encode ABI-encodes the arguments of a call (without the selector).
func Encode(args ...Arg) []byte {
	var head, tail []byte
	off := 32 * len(args)
	for _, a := range args {
		if a.dynamic() {
			head = append(head, pad32(big.NewInt(int64(off+len(tail))).Bytes())...)
			tail = append(tail, pad32(big.NewInt(int64(len(a.b))).Bytes())...)
			tail = append(tail, padRight(a.b)...)
		} else {
			head = append(head, a.head()...)
		}
	}
	return append(head, tail...)
}

// Call builds calldata: selector of sig, then the encoded args.
func Call(sig string, args ...Arg) []byte {
	return append(Selector(sig), Encode(args...)...)
}

// DecodeString reads an ABI-encoded string return value.
func DecodeString(b []byte) (string, error) {
	if len(b) < 64 {
		return "", errors.New("evm: short string")
	}
	off := new(big.Int).SetBytes(b[:32]).Int64()
	if off+32 > int64(len(b)) {
		return "", errors.New("evm: bad offset")
	}
	n := new(big.Int).SetBytes(b[off : off+32]).Int64()
	if off+32+n > int64(len(b)) {
		return "", errors.New("evm: bad length")
	}
	return string(b[off+32 : off+32+n]), nil
}

// --- RLP and transactions ---------------------------------------------------

func rlpBytes(b []byte) []byte {
	if len(b) == 1 && b[0] < 0x80 {
		return b
	}
	return append(rlpLen(len(b), 0x80), b...)
}

func rlpLen(n int, base byte) []byte {
	if n < 56 {
		return []byte{base + byte(n)}
	}
	l := big.NewInt(int64(n)).Bytes()
	return append([]byte{base + 55 + byte(len(l))}, l...)
}

func rlpList(items ...[]byte) []byte {
	body := bytes.Join(items, nil)
	return append(rlpLen(len(body), 0xc0), body...)
}

func rlpInt(n *big.Int) []byte {
	if n == nil || n.Sign() == 0 {
		return rlpBytes(nil)
	}
	return rlpBytes(n.Bytes())
}

// Tx is an EIP-1559 transaction.
type Tx struct {
	ChainID, Nonce, MaxPriorityFee, MaxFee, Gas, Value *big.Int
	To                                                 []byte
	Data                                               []byte
}

func (t Tx) fields() [][]byte {
	return [][]byte{rlpInt(t.ChainID), rlpInt(t.Nonce), rlpInt(t.MaxPriorityFee), rlpInt(t.MaxFee), rlpInt(t.Gas),
		rlpBytes(t.To), rlpInt(t.Value), rlpBytes(t.Data), rlpList()}
}

// Sign returns the raw signed transaction (0x02 || rlp([...fields, v, r, s])).
func (t Tx) Sign(key *secp256k1.PrivateKey) []byte {
	unsigned := append([]byte{0x02}, rlpList(t.fields()...)...)
	compact := ecdsa.SignCompact(key, Keccak(unsigned), false)
	v := big.NewInt(int64(compact[0] - 27))
	r, s := new(big.Int).SetBytes(compact[1:33]), new(big.Int).SetBytes(compact[33:65])
	f := append(t.fields(), rlpInt(v), rlpInt(r), rlpInt(s))
	return append([]byte{0x02}, rlpList(f...)...)
}

// --- Wallet and RPC --------------------------------------------------------------

// Wallet signs and sends transactions on one chain.
type Wallet struct {
	RPCs    []string // tried in order
	ChainID int64
	Key     *secp256k1.PrivateKey
	Address string
	HTTP    *http.Client
	mu      sync.Mutex // one transaction at a time, so nonces do not collide
}

func NewWallet(rpcs []string, chainID int64, hexKey string) (*Wallet, error) {
	b, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(hexKey), "0x"))
	if err != nil || len(b) != 32 {
		return nil, errors.New("evm: key must be 32 bytes of hex")
	}
	k := secp256k1.PrivKeyFromBytes(b)
	return &Wallet{RPCs: rpcs, ChainID: chainID, Key: k, Address: AddressOf(k.PubKey()), HTTP: &http.Client{Timeout: 20 * time.Second}}, nil
}

func AddressOf(pub *secp256k1.PublicKey) string {
	return "0x" + hex.EncodeToString(Keccak(pub.SerializeUncompressed()[1:])[12:])
}

// RPC calls method on the first endpoint that answers.
func (w *Wallet) RPC(ctx context.Context, method string, params []any, out any) error {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	var last error
	for _, u := range w.RPCs {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := w.HTTP.Do(req)
		if err != nil {
			last = err
			continue
		}
		var r struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		err = json.NewDecoder(resp.Body).Decode(&r)
		resp.Body.Close()
		if err != nil {
			last = err
			continue
		}
		if r.Error != nil {
			return fmt.Errorf("evm: %s: %s", method, r.Error.Message) // the chain said no; do not retry elsewhere
		}
		return json.Unmarshal(r.Result, out)
	}
	return fmt.Errorf("evm: %s: no endpoint answered: %v", method, last)
}

func hexBig(s string) *big.Int {
	n, _ := new(big.Int).SetString(strings.TrimPrefix(s, "0x"), 16)
	if n == nil {
		return new(big.Int)
	}
	return n
}

// EthCall runs a read-only call.
func (w *Wallet) EthCall(ctx context.Context, to string, data []byte) ([]byte, error) {
	var out string
	if err := w.RPC(ctx, "eth_call", []any{map[string]string{"to": to, "data": "0x" + hex.EncodeToString(data)}, "latest"}, &out); err != nil {
		return nil, err
	}
	return hex.DecodeString(strings.TrimPrefix(out, "0x"))
}

// Balance is the wallet's ETH balance in wei.
func (w *Wallet) Balance(ctx context.Context) (*big.Int, error) {
	var out string
	if err := w.RPC(ctx, "eth_getBalance", []any{w.Address, "latest"}, &out); err != nil {
		return nil, err
	}
	return hexBig(out), nil
}

// Log is one event log from a receipt.
type Log struct {
	Address string   `json:"address"`
	Topics  []string `json:"topics"`
	Data    string   `json:"data"`
}

// Receipt is a mined transaction's receipt.
type Receipt struct {
	Hash    string
	Status  bool
	GasUsed *big.Int
	FeeWei  *big.Int
	Logs    []Log
}

// Send signs and sends a call to `to`, waits for it to be mined, and
// returns the receipt. A reverted call is an error.
func (w *Wallet) Send(ctx context.Context, to string, data []byte) (*Receipt, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	toB, err := Address(to)
	if err != nil {
		return nil, err
	}
	call := map[string]string{"from": w.Address, "to": to, "data": "0x" + hex.EncodeToString(data)}
	var gasHex, nonceHex, baseHex, tipHex string
	if err := w.RPC(ctx, "eth_estimateGas", []any{call}, &gasHex); err != nil {
		return nil, err // reverts surface here, before spending gas
	}
	if err := w.RPC(ctx, "eth_getTransactionCount", []any{w.Address, "pending"}, &nonceHex); err != nil {
		return nil, err
	}
	if err := w.RPC(ctx, "eth_gasPrice", nil, &baseHex); err != nil {
		return nil, err
	}
	if err := w.RPC(ctx, "eth_maxPriorityFeePerGas", nil, &tipHex); err != nil {
		tipHex = "0xf4240" // 0.001 gwei
	}
	gas := hexBig(gasHex)
	gas.Add(gas, new(big.Int).Div(gas, big.NewInt(5))) // +20% headroom
	tip := hexBig(tipHex)
	maxFee := new(big.Int).Add(new(big.Int).Mul(hexBig(baseHex), big.NewInt(2)), tip)
	tx := Tx{ChainID: big.NewInt(w.ChainID), Nonce: hexBig(nonceHex), MaxPriorityFee: tip, MaxFee: maxFee, Gas: gas, Value: new(big.Int), To: toB, Data: data}
	raw := tx.Sign(w.Key)
	var hash string
	if err := w.RPC(ctx, "eth_sendRawTransaction", []any{"0x" + hex.EncodeToString(raw)}, &hash); err != nil {
		return nil, err
	}
	for {
		var r *struct {
			Status            string `json:"status"`
			GasUsed           string `json:"gasUsed"`
			EffectiveGasPrice string `json:"effectiveGasPrice"`
			Logs              []Log  `json:"logs"`
		}
		if err := w.RPC(ctx, "eth_getTransactionReceipt", []any{hash}, &r); err == nil && r != nil {
			rc := &Receipt{Hash: hash, Status: r.Status == "0x1", GasUsed: hexBig(r.GasUsed), Logs: r.Logs}
			rc.FeeWei = new(big.Int).Mul(rc.GasUsed, hexBig(r.EffectiveGasPrice))
			if !rc.Status {
				return rc, fmt.Errorf("evm: transaction %s reverted", hash)
			}
			return rc, nil
		}
		select {
		case <-ctx.Done():
			return &Receipt{Hash: hash}, fmt.Errorf("evm: %s sent but not mined yet: %w", hash, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}
