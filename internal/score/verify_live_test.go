package score

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestVerifyLive checks real payments on public networks. It needs the
// internet, so it only runs with CREDITS_LIVE=1.
func TestVerifyLive(t *testing.T) {
	if os.Getenv("CREDITS_LIVE") == "" {
		t.Skip("set CREDITS_LIVE=1 to check real payments")
	}
	v := NewVerifier()
	v.MaxAge = 0
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	const baseTx = "0xb641e55d54fe7ecd27d7ff530decbf744177c544eee1627af63d8a565dea884e"
	p, err := v.Verify(ctx, "base", baseTx, "0x7284d41b5b852f2bd4c99bdf95043d84452d299c", "")
	if err != nil || p.Amount != "20000" || p.Payer == "" {
		t.Errorf("base payment: %+v %v", p, err)
	}
	if _, err := v.Verify(ctx, "eip155:8453", baseTx, "0x000000000000000000000000000000000000dead", ""); err == nil {
		t.Error("a payment to someone else must not verify")
	}
	if _, err := v.Verify(ctx, "eip155:8453", "0x1234", "0x7284d41b5b852f2bd4c99bdf95043d84452d299c", ""); err == nil {
		t.Error("a malformed hash must not verify")
	}

	const solTx = "37Au8cYFhs2tjwiPe8X6duBmuo3TNnpJ2WpL8vZWH6NQsERvjM3vpPLxJgxu36dG34B4EET85Xr2M2dvcr2gJqHi"
	p, err = v.Verify(ctx, "solana", solTx, "Bd2xS189uhhnxUeBeVF3JFXrg8zQgrvqZtpqh8hgkCEQ", "")
	if err != nil || p.Payer == "" || p.Amount == "" {
		t.Errorf("solana payment: %+v %v", p, err)
	}
	t.Logf("solana: %+v", p)
	if _, err := v.Verify(ctx, "solana", solTx, "9MkM5Ra48KFcSv9HDQ8sb3C3r5HjouEwGQ6sp1cx1vde", ""); err == nil {
		t.Error("a Solana payment to someone else must not verify")
	}

	p, err = v.Verify(ctx, "hedera:testnet", "0.0.7162784@1796533767.839210420", "0.0.11733296", "0.0.0")
	if err != nil || p.Amount != "1000000" || p.Payer != "0.0.11747956" {
		t.Errorf("hedera payment: %+v %v", p, err)
	}
}
