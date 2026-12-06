// Package uniswap lets Credits pay its own way on Base: when its wallet runs
// low on ETH for gas, it swaps USDC it holds for ETH through Uniswap v3.
package uniswap

import (
	"context"
	"errors"
	"fmt"
	"math/big"

	"github.com/RudranshG07/some/internal/evm"
)

// Uniswap v3 on Base mainnet.
const (
	SwapRouter02 = "0x2626664c2603336E57B271c5C0b26F421741e481"
	QuoterV2     = "0x3d4e44Eb1374240CE5F1B871ab261CD16335B76a"
	WETH         = "0x4200000000000000000000000000000000000006"
	USDC         = "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913"
	FeeTier      = 500 // the 0.05% USDC/WETH pool, the deepest on Base
)

func addr(s string) evm.Arg {
	b, err := evm.Address(s)
	if err != nil {
		panic(err)
	}
	return evm.Addr(b)
}

// QuoteCall is the QuoterV2 call for an exact-input single-pool swap.
func QuoteCall(in, out string, amount *big.Int) []byte {
	return evm.Call("quoteExactInputSingle((address,address,uint256,uint24,uint160))",
		addr(in), addr(out), evm.Uint(amount), evm.Uint64(FeeTier), evm.Uint64(0))
}

// SwapCall is SwapRouter02.exactInputSingle, paying out to recipient.
func SwapCall(in, out, recipient string, amount, minOut *big.Int) []byte {
	return evm.Call("exactInputSingle((address,address,uint24,address,uint256,uint256,uint160))",
		addr(in), addr(out), evm.Uint64(FeeTier), addr(recipient), evm.Uint(amount), evm.Uint(minOut), evm.Uint64(0))
}

// Quote asks the Uniswap quoter how much out a swap of amount in would give.
func Quote(ctx context.Context, w *evm.Wallet, in, out string, amount *big.Int) (*big.Int, error) {
	res, err := w.EthCall(ctx, QuoterV2, QuoteCall(in, out, amount))
	if err != nil || len(res) < 32 {
		return nil, fmt.Errorf("uniswap quote: %v", err)
	}
	return new(big.Int).SetBytes(res[:32]), nil
}

func uintCall(ctx context.Context, w *evm.Wallet, to string, data []byte) (*big.Int, error) {
	res, err := w.EthCall(ctx, to, data)
	if err != nil || len(res) < 32 {
		return nil, fmt.Errorf("read %s: %v", to, err)
	}
	return new(big.Int).SetBytes(res[:32]), nil
}

// Refuel is the gas policy: below MinWei of ETH, swap up to MaxUSDC of
// USDC (6 decimals) for ETH, accepting at most SlippageBps less than quoted.
type Refuel struct {
	MinWei      *big.Int
	MaxUSDC     *big.Int
	SlippageBps int64
}

// Result is one refuel: what it spent, what it got, and the transactions.
type Result struct {
	SpentUSDC *big.Int `json:"spentUsdc"`
	GotWei    *big.Int `json:"gotWei"`
	QuotedWei *big.Int `json:"quotedWei"`
	Txs       []string `json:"txs"` // approve (if needed), swap, unwrap
}

// ErrNotNeeded means the wallet still has enough ETH.
var ErrNotNeeded = errors.New("gas tank is full enough")

// Run checks the wallet and swaps USDC for ETH if it needs gas.
func (r Refuel) Run(ctx context.Context, w *evm.Wallet) (*Result, error) {
	eth, err := w.Balance(ctx)
	if err != nil {
		return nil, err
	}
	if eth.Cmp(r.MinWei) >= 0 {
		return nil, ErrNotNeeded
	}
	self := w.Address
	usdc, err := uintCall(ctx, w, USDC, evm.Call("balanceOf(address)", addr(self)))
	if err != nil {
		return nil, err
	}
	spend := new(big.Int).Set(r.MaxUSDC)
	if usdc.Cmp(spend) < 0 {
		spend.Set(usdc)
	}
	if spend.Cmp(big.NewInt(1000)) < 0 { // under $0.001: nothing worth swapping
		return nil, fmt.Errorf("needs gas but holds only %s USDC units", usdc)
	}
	quoted, err := Quote(ctx, w, USDC, WETH, spend)
	if err != nil {
		return nil, err
	}
	minOut := new(big.Int).Mul(quoted, big.NewInt(10000-r.SlippageBps))
	minOut.Div(minOut, big.NewInt(10000))
	res := &Result{SpentUSDC: spend, QuotedWei: quoted}
	allowed, err := uintCall(ctx, w, USDC, evm.Call("allowance(address,address)", addr(self), addr(SwapRouter02)))
	if err != nil {
		return nil, err
	}
	if allowed.Cmp(spend) < 0 {
		rc, err := w.Send(ctx, USDC, evm.Call("approve(address,uint256)", addr(SwapRouter02), evm.Uint(spend)))
		if err != nil {
			return res, fmt.Errorf("approve: %w", err)
		}
		res.Txs = append(res.Txs, rc.Hash)
	}
	before, err := uintCall(ctx, w, WETH, evm.Call("balanceOf(address)", addr(self)))
	if err != nil {
		return res, err
	}
	rc, err := w.Send(ctx, SwapRouter02, SwapCall(USDC, WETH, self, spend, minOut))
	if err != nil {
		return res, fmt.Errorf("swap: %w", err)
	}
	res.Txs = append(res.Txs, rc.Hash)
	after, err := uintCall(ctx, w, WETH, evm.Call("balanceOf(address)", addr(self)))
	if err != nil {
		return res, err
	}
	got := new(big.Int).Sub(after, before)
	if got.Sign() <= 0 {
		return res, errors.New("swap returned no WETH")
	}
	rc, err = w.Send(ctx, WETH, evm.Call("withdraw(uint256)", evm.Uint(got)))
	if err != nil {
		return res, fmt.Errorf("unwrap: %w", err)
	}
	res.Txs = append(res.Txs, rc.Hash)
	res.GotWei = got
	return res, nil
}
