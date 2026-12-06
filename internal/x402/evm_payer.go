package x402

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"golang.org/x/crypto/sha3"
)

// EVMPayer pays x402 "exact" offers in an EIP-3009 token (USDC) on an EVM
// network by signing a transferWithAuthorization. The facilitator submits
// it, so the payer needs no ETH.
type EVMPayer struct {
	Net     string // CAIP-2, e.g. eip155:8453
	ChainID int64
	key     *secp256k1.PrivateKey
	Address string
	// Max is the most this payer will sign for one call, in token units.
	Max int64
}

// NewEVMPayer takes a hex private key (with or without 0x).
func NewEVMPayer(network string, hexKey string, max int64) (*EVMPayer, error) {
	var chain int64
	if _, err := fmt.Sscanf(network, "eip155:%d", &chain); err != nil {
		return nil, fmt.Errorf("x402: %q is not an eip155 network", network)
	}
	b, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(hexKey), "0x"))
	if err != nil || len(b) != 32 {
		return nil, errors.New("x402: EVM key must be 32 bytes of hex")
	}
	k := secp256k1.PrivKeyFromBytes(b)
	return &EVMPayer{Net: network, ChainID: chain, key: k, Address: EVMAddress(k.PubKey()), Max: max}, nil
}

func keccak256(b ...[]byte) []byte {
	h := sha3.NewLegacyKeccak256()
	for _, x := range b {
		h.Write(x)
	}
	return h.Sum(nil)
}

// EVMAddress is the checksum-free 0x address of a public key.
func EVMAddress(pub *secp256k1.PublicKey) string {
	return "0x" + hex.EncodeToString(keccak256(pub.SerializeUncompressed()[1:])[12:])
}

func (p *EVMPayer) Accepts(r Requirements) bool {
	if r.Scheme != SchemeExact || r.Network != p.Net || r.Extra == nil {
		return false
	}
	amt, ok := new(big.Int).SetString(r.Amount, 10)
	return ok && amt.Sign() > 0 && (p.Max <= 0 || amt.Cmp(big.NewInt(p.Max)) <= 0)
}

func word(b []byte) []byte { // left-pad to 32 bytes
	out := make([]byte, 32)
	copy(out[32-len(b):], b)
	return out
}

func addrWord(a string) ([]byte, error) {
	b, err := hex.DecodeString(strings.TrimPrefix(strings.ToLower(a), "0x"))
	if err != nil || len(b) != 20 {
		return nil, fmt.Errorf("x402: bad address %q", a)
	}
	return word(b), nil
}

// CreatePayload signs an EIP-712 TransferWithAuthorization for the offer.
func (p *EVMPayer) CreatePayload(r Requirements) (map[string]any, error) {
	name, _ := r.Extra["name"].(string)
	version, _ := r.Extra["version"].(string)
	if name == "" || version == "" {
		return nil, errors.New("x402: offer lacks the token's EIP-712 name and version")
	}
	value, ok := new(big.Int).SetString(r.Amount, 10)
	if !ok {
		return nil, errors.New("x402: bad amount")
	}
	token, err := addrWord(r.Asset)
	if err != nil {
		return nil, err
	}
	from, _ := addrWord(p.Address)
	to, err := addrWord(r.PayTo)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	timeout := int64(r.MaxTimeoutSeconds)
	if timeout <= 0 {
		timeout = 60
	}
	validAfter, validBefore := big.NewInt(now-600), big.NewInt(now+timeout)
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	sig := signTransferAuth(p.key, name, version, p.ChainID, token, from, to, value, validAfter, validBefore, nonce)

	return map[string]any{
		"signature": "0x" + hex.EncodeToString(sig),
		"authorization": map[string]any{
			"from":        p.Address,
			"to":          strings.ToLower(r.PayTo),
			"value":       value.String(),
			"validAfter":  validAfter.String(),
			"validBefore": validBefore.String(),
			"nonce":       "0x" + hex.EncodeToString(nonce),
		},
	}, nil
}

// signTransferAuth signs EIP-3009 TransferWithAuthorization under the
// token's EIP-712 domain and returns r || s || v.
func signTransferAuth(key *secp256k1.PrivateKey, name, version string, chainID int64, token, from, to []byte, value, validAfter, validBefore *big.Int, nonce []byte) []byte {
	domainType := keccak256([]byte("EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)"))
	domain := keccak256(domainType, keccak256([]byte(name)), keccak256([]byte(version)), word(big.NewInt(chainID).Bytes()), token)
	authType := keccak256([]byte("TransferWithAuthorization(address from,address to,uint256 value,uint256 validAfter,uint256 validBefore,bytes32 nonce)"))
	structHash := keccak256(authType, from, to, word(value.Bytes()), word(validAfter.Bytes()), word(validBefore.Bytes()), nonce)
	digest := keccak256([]byte{0x19, 0x01}, domain, structHash)
	compact := ecdsa.SignCompact(key, digest, false) // [27+v][r][s]
	return append(append([]byte{}, compact[1:]...), compact[0])
}
