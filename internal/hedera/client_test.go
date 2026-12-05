package hedera

import "testing"

func TestClientHasNodes(t *testing.T) {
	for _, n := range []string{"testnet", "mainnet"} {
		c, err := Client(n)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(c.GetNetwork()); got == 0 {
			t.Errorf("%s: no consensus nodes", n)
		}
		if len(c.GetMirrorNetwork()) == 0 {
			t.Errorf("%s: no mirror node", n)
		}
		t.Logf("%s: %d nodes, mirror %v, ledger %v", n, len(c.GetNetwork()), c.GetMirrorNetwork(), c.GetLedgerID())
	}
}
