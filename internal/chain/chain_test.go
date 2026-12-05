package chain

import (
	"testing"

	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"
)

func id(s string) hiero.AccountID {
	a, _ := hiero.AccountIDFromString(s)
	return a
}

func TestBuildSplitBalances(t *testing.T) {
	payer := id("0.0.100")
	legs := []Leg{
		{Account: id("0.0.200"), Tinybar: 274_550_000},
		{Account: id("0.0.300"), Tinybar: 6_000_000},
		{Account: id("0.0.301"), Tinybar: 4_115_000},
		{Account: id("0.0.300"), Tinybar: 1_000}, // duplicate account merges
		{Account: id("0.0.400"), Tinybar: 0},     // zero legs dropped
	}
	tx, err := buildSplit(payer, legs, "m")
	if err != nil {
		t.Fatal(err)
	}
	tr := tx.GetHbarTransfers()
	var sum int64
	for _, v := range tr {
		sum += v.AsTinybar()
	}
	if sum != 0 {
		t.Errorf("transfers do not net to zero: %d", sum)
	}
	if tr[payer].AsTinybar() != -284_666_000 {
		t.Errorf("payer debit %d", tr[payer].AsTinybar())
	}
	if tr[id("0.0.300")].AsTinybar() != 6_001_000 {
		t.Errorf("merge failed: %d", tr[id("0.0.300")].AsTinybar())
	}
	if _, ok := tr[id("0.0.400")]; ok {
		t.Error("zero leg present")
	}
}

func TestPayerRebateNetsOut(t *testing.T) {
	payer := id("0.0.100")
	tx, err := buildSplit(payer, []Leg{{Account: id("0.0.200"), Tinybar: 90}, {Account: payer, Tinybar: 10}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := tx.GetHbarTransfers()[payer].AsTinybar(); got != -90 {
		t.Errorf("payer net %d, want -90", got)
	}
}

func TestMirrorTxID(t *testing.T) {
	if got := MirrorTxID("0.0.9000@1700000000.000000001"); got != "0.0.9000-1700000000-000000001" {
		t.Error(got)
	}
}
