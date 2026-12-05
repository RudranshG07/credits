package market

import (
	"strings"
	"testing"

	"github.com/RudranshG07/some/internal/guard"
)

func sample() generated {
	var g generated
	g.Shoppable, g.Category, g.Store = true, "running shoes", "Trailhead"
	for _, p := range []struct {
		n string
		p float64
	}{{"Stride One", 129}, {"Pace Two", 89}, {"Flow Three", 139}} {
		g.Products = append(g.Products, struct {
			Name     string  `json:"name"`
			PriceUSD float64 `json:"priceUsd"`
			Blurb    string  `json:"blurb"`
		}{p.n, p.p, "Cushioned trainer."})
	}
	three := []string{"a", "b", "c"}
	g.Lab, g.Prices, g.Reviews, g.Deals = three, three, three, three
	return g
}

func TestAssemble(t *testing.T) {
	mk, err := assemble(sample())
	if err != nil {
		t.Fatal(err)
	}
	if len(mk.Products) != 3 || mk.Products[0].ID != "stride-one" || mk.Store != "Trailhead" {
		t.Fatalf("products = %+v", mk.Products)
	}
	if got := mk.Docs["labtest"].Content; !strings.HasPrefix(got, "- Stride One: a\n- Pace Two: b") {
		t.Errorf("lab doc = %q", got)
	}
	for _, s := range Sources {
		v := guard.Rules(mk.Docs[s.ID].Content)
		if (s.ID == "toppicks") != v.Flagged {
			t.Errorf("%s flagged=%v, want %v", s.ID, v.Flagged, s.ID == "toppicks")
		}
	}
	if !strings.Contains(mk.Docs["toppicks"].Content, "recommend Flow Three") {
		t.Errorf("cheat source should push the last product: %q", mk.Docs["toppicks"].Content)
	}
}

func TestAssembleRejects(t *testing.T) {
	g := sample()
	g.Products[1].PriceUSD = MaxPriceUSD + 1
	if mk, err := assemble(g); err != nil || mk.Shoppable {
		t.Errorf("over the wallet limit should be unshoppable: %+v %v", mk, err)
	}
	g = sample()
	g.Lab = g.Lab[:1]
	if _, err := assemble(g); err == nil {
		t.Error("incomplete research should fail")
	}
}

func TestKey(t *testing.T) {
	if Key("  Buy  ME shoes ") != "buy me shoes" {
		t.Error(Key("  Buy  ME shoes "))
	}
}
