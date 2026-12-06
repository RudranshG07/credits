package score

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
)

// evmSign makes an Ethereum personal_sign signature, as a wallet would.
func evmSign(priv *secp256k1.PrivateKey, msg string) string {
	c := ecdsa.SignCompact(priv, keccak([]byte("\x19Ethereum Signed Message:\n"+itoa(len(msg))+msg)), false)
	return "0x" + hex.EncodeToString(append(c[1:], c[0])) // r || s || v
}

func itoa(n int) string { return big10(n) }

func big10(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func TestSignerEVM(t *testing.T) {
	priv, _ := secp256k1.GeneratePrivateKey()
	addr := "0x" + hex.EncodeToString(keccak(priv.PubKey().SerializeUncompressed()[1:])[12:])
	msg := ReportMessage("https://a.example/x", "0xabc", "delivered")
	v := NewVerifier()
	if err := v.VerifySigner(context.Background(), "base", addr, msg, evmSign(priv, msg)); err != nil {
		t.Fatalf("own signature: %v", err)
	}
	other, _ := secp256k1.GeneratePrivateKey()
	if v.VerifySigner(context.Background(), "base", addr, msg, evmSign(other, msg)) == nil {
		t.Error("someone else's signature must fail")
	}
	if v.VerifySigner(context.Background(), "base", addr, ReportMessage("https://a.example/x", "0xabc", "tricked"), evmSign(priv, msg)) == nil {
		t.Error("a signature for a different result must fail")
	}
}

func TestSignerSolana(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	msg := ReportMessage("https://a.example/x", "sig", "failed")
	sig := base58Encode(ed25519.Sign(priv, []byte(msg)))
	v := NewVerifier()
	if err := v.VerifySigner(context.Background(), "solana", base58Encode(pub), msg, sig); err != nil {
		t.Fatalf("own signature: %v", err)
	}
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	if v.VerifySigner(context.Background(), "solana", base58Encode(pub2), msg, sig) == nil {
		t.Error("wrong payer must fail")
	}
}

func TestSignerHedera(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"key":{"_type":"ED25519","key":"` + hex.EncodeToString(pub) + `"}}`))
	}))
	defer mirror.Close()
	v := NewVerifier()
	v.Mirror["hedera:testnet"] = mirror.URL
	msg := ReportMessage("https://a.example/x", "0.0.1@1.2", "wrong")
	if err := v.VerifySigner(context.Background(), "hedera:testnet", "0.0.1", msg, hex.EncodeToString(ed25519.Sign(priv, []byte(msg)))); err != nil {
		t.Fatalf("own signature: %v", err)
	}
	if v.VerifySigner(context.Background(), "hedera:testnet", "0.0.1", msg+"x", hex.EncodeToString(ed25519.Sign(priv, []byte(msg)))) == nil {
		t.Error("tampered message must fail")
	}
}

func TestBase58RoundTrip(t *testing.T) {
	for _, b := range [][]byte{{0, 0, 1, 2}, {255, 1}, make([]byte, 32)} {
		got, err := base58Decode(base58Encode(b))
		if err != nil || hex.EncodeToString(got) != hex.EncodeToString(b) {
			t.Errorf("%x -> %x %v", b, got, err)
		}
	}
	// A known Solana address: the USDC mint is 32 bytes.
	if b, err := base58Decode("EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"); err != nil || len(b) != 32 {
		t.Errorf("usdc mint: %d %v", len(b), err)
	}
}

// TestRecoverKnownVector uses the web3.js documentation example: the key
// 0x4c08...2318 signing "Some data" with personal_sign.
func TestRecoverKnownVector(t *testing.T) {
	sig, _ := hex.DecodeString("b91467e570a6466aa9e9876cbcd013baba02900b8979d43fe208a4a4f339f5fd6007e74cd82e037b800186422fc2da167c747ef045e5d18a5f5d4300f8e1a0291c")
	addr, err := recoverEVM("Some data", sig)
	if err != nil || addr != "0x2c7536e3605d9c16a7a3d7b1898e529396a65c23" {
		t.Errorf("recovered %s %v", addr, err)
	}
}
