package x402

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"github.com/RudranshG07/some/internal/hedera"
	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"
)

// HederaPayer builds the partially signed TransferTransaction that the Hedera
// exact scheme carries in payload.transaction. The facilitator named in
// extra.feePayer co-signs as fee payer and submits it, so the payer needs no
// HBAR for fees, only for the payment itself.
type HederaPayer struct {
	Account hiero.AccountID
	Key     hiero.PrivateKey
	Net     string // hedera:testnet or hedera:mainnet

	client *hiero.Client // node list only; never used as an operator
}

func NewHederaPayer(network string, account hiero.AccountID, key hiero.PrivateKey) (*HederaPayer, error) {
	c, err := hedera.Client(strings.TrimPrefix(network, "hedera:"))
	if err != nil {
		return nil, fmt.Errorf("x402: %w", err)
	}
	return &HederaPayer{Account: account, Key: key, Net: network, client: c}, nil
}

func (p *HederaPayer) Network() string { return p.Net }

// Accepts reports whether this payer can pay r.
func (p *HederaPayer) Accepts(r Requirements) bool {
	return r.Scheme == SchemeExact && r.Network == p.Net && r.FeePayer() != "" &&
		(r.Extra["assetTransferMethod"] == nil || r.Extra["assetTransferMethod"] == "cryptoTransfer")
}

// CreatePayload returns the scheme payload {"transaction": base64}.
func (p *HederaPayer) CreatePayload(r Requirements) (map[string]any, error) {
	amount, err := strconv.ParseInt(r.Amount, 10, 64)
	if err != nil || amount <= 0 {
		return nil, fmt.Errorf("x402: bad amount %q", r.Amount)
	}
	payTo, err := hiero.AccountIDFromString(r.PayTo)
	if err != nil {
		return nil, fmt.Errorf("x402: bad payTo %q: %w", r.PayTo, err)
	}
	feePayer, err := hiero.AccountIDFromString(r.FeePayer())
	if err != nil {
		return nil, fmt.Errorf("x402: bad feePayer %q: %w", r.FeePayer(), err)
	}

	tx := hiero.NewTransferTransaction()
	if r.Asset == AssetHBAR || r.Asset == "" {
		tx.AddHbarTransfer(p.Account, hiero.HbarFromTinybar(-amount)).
			AddHbarTransfer(payTo, hiero.HbarFromTinybar(amount))
	} else {
		token, err := hiero.TokenIDFromString(r.Asset)
		if err != nil {
			return nil, fmt.Errorf("x402: bad asset %q: %w", r.Asset, err)
		}
		tx.AddTokenTransfer(token, p.Account, -amount).
			AddTokenTransfer(token, payTo, amount)
	}
	// The fee payer, not us, is the transaction-id account: that is what makes
	// the facilitator pay the network fee.
	tx.SetTransactionID(hiero.TransactionIDGenerate(feePayer))

	frozen, err := tx.FreezeWith(p.client)
	if err != nil {
		return nil, fmt.Errorf("x402: freeze: %w", err)
	}
	frozen.Sign(p.Key)
	b, err := frozen.ToBytes()
	if err != nil {
		return nil, fmt.Errorf("x402: serialize: %w", err)
	}
	return map[string]any{"transaction": base64.StdEncoding.EncodeToString(b)}, nil
}
