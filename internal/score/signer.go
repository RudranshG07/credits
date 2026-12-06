package score

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"golang.org/x/crypto/sha3"
)

// ReportMessage is the text a payer signs to file a report, so only the
// wallet that paid can report on its payment.
func ReportMessage(service, tx, result string) string {
	return fmt.Sprintf("Credits report\nservice: %s\ntx: %s\nresult: %s", service, strings.TrimSpace(tx), result)
}

// VerifySigner checks that sig is payer's signature over msg: an Ethereum
// personal_sign signature on EVM chains, ed25519 on Solana, and the
// account's own key on Hedera (ed25519, or ECDSA secp256k1 over keccak256).
func (v *Verifier) VerifySigner(ctx context.Context, network, payer, msg, sig string) error {
	n := Network(network)
	raw, err := decodeSig(sig)
	if err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(n, "eip155:"):
		addr, err := recoverEVM(msg, raw)
		if err != nil {
			return err
		}
		if !strings.EqualFold(addr, payer) {
			return errors.New("the signature is not from the wallet that paid")
		}
		return nil
	case strings.HasPrefix(n, "solana:"):
		pub, err := base58Decode(payer)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			return errors.New("bad Solana payer address")
		}
		if len(raw) != ed25519.SignatureSize || !ed25519.Verify(pub, []byte(msg), raw) {
			return errors.New("the signature is not from the wallet that paid")
		}
		return nil
	case strings.HasPrefix(n, "hedera:"):
		return v.verifyHedera(ctx, n, payer, msg, raw)
	}
	return fmt.Errorf("signatures on %s cannot be checked yet", network)
}

func keccak(b ...[]byte) []byte {
	h := sha3.NewLegacyKeccak256()
	for _, x := range b {
		h.Write(x)
	}
	return h.Sum(nil)
}

// recoverEVM returns the address that made an Ethereum personal_sign
// signature (r || s || v).
func recoverEVM(msg string, sig []byte) (string, error) {
	if len(sig) != 65 {
		return "", errors.New("an EVM signature is 65 bytes (r, s, v)")
	}
	v := sig[64]
	if v >= 27 {
		v -= 27
	}
	if v > 1 {
		return "", errors.New("bad signature recovery id")
	}
	hash := keccak([]byte(fmt.Sprintf("\x19Ethereum Signed Message:\n%d%s", len(msg), msg)))
	compact := append([]byte{27 + v}, sig[:64]...)
	pub, _, err := ecdsa.RecoverCompact(compact, hash)
	if err != nil {
		return "", errors.New("the signature does not match the message")
	}
	return "0x" + hex.EncodeToString(keccak(pub.SerializeUncompressed()[1:])[12:]), nil
}

func (v *Verifier) verifyHedera(ctx context.Context, n, account, msg string, sig []byte) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, v.Mirror[n]+"/api/v1/accounts/"+account, nil)
	resp, err := v.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach the mirror node: %v", short(err))
	}
	defer resp.Body.Close()
	var acct struct {
		Key struct {
			Type string `json:"_type"`
			Key  string `json:"key"`
		} `json:"key"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&acct) != nil {
		return errors.New("payer account not found")
	}
	key, err := hex.DecodeString(acct.Key.Key)
	if err != nil {
		return errors.New("payer account key unreadable")
	}
	switch acct.Key.Type {
	case "ED25519":
		if len(key) > ed25519.PublicKeySize {
			key = key[len(key)-ed25519.PublicKeySize:] // DER prefix
		}
		if len(sig) == ed25519.SignatureSize && ed25519.Verify(key, []byte(msg), sig) {
			return nil
		}
	case "ECDSA_SECP256K1":
		pub, err := secp256k1.ParsePubKey(key[len(key)-33:])
		if err != nil || len(sig) < 64 {
			return errors.New("payer account key unreadable")
		}
		var r, s secp256k1.ModNScalar
		r.SetByteSlice(sig[:32])
		s.SetByteSlice(sig[32:64])
		if ecdsa.NewSignature(&r, &s).Verify(keccak([]byte(msg)), pub) {
			return nil
		}
	default:
		return errors.New("payer account uses a key type that cannot be checked (threshold or key list)")
	}
	return errors.New("the signature is not from the account that paid")
}

// decodeSig accepts hex (with or without 0x), base58 or base64.
func decodeSig(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("sign the report message with the paying wallet and send the signature")
	}
	if h := strings.TrimPrefix(s, "0x"); len(h)%2 == 0 {
		if b, err := hex.DecodeString(h); err == nil {
			return b, nil
		}
	}
	if b, err := base58Decode(s); err == nil && len(b) == 64 {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return nil, errors.New("signature must be hex, base58 or base64")
}

const b58 = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

func base58Decode(s string) ([]byte, error) {
	n := new(big.Int)
	for _, c := range s {
		i := strings.IndexRune(b58, c)
		if i < 0 {
			return nil, errors.New("not base58")
		}
		n.Mul(n, big.NewInt(58)).Add(n, big.NewInt(int64(i)))
	}
	out := n.Bytes()
	for _, c := range s {
		if c != '1' {
			break
		}
		out = append([]byte{0}, out...)
	}
	return out, nil
}

func base58Encode(b []byte) string {
	n := new(big.Int).SetBytes(b)
	var out []byte
	mod := new(big.Int)
	for n.Sign() > 0 {
		n.DivMod(n, big.NewInt(58), mod)
		out = append([]byte{b58[mod.Int64()]}, out...)
	}
	for _, c := range b {
		if c != 0 {
			break
		}
		out = append([]byte{'1'}, out...)
	}
	return string(out)
}
