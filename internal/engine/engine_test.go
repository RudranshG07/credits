package engine

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/RudranshG07/some/internal/catalog"
	"github.com/RudranshG07/some/internal/demo"
	"github.com/RudranshG07/some/internal/influence"
	"github.com/RudranshG07/some/internal/llm"
)

func fakeModel(t *testing.T) *llm.Client {
	srv := httptest.NewServer(demo.FakeModel())
	t.Cleanup(srv.Close)
	return llm.New(llm.Provider{Name: "fake", BaseURL: srv.URL, Model: "m"}, "k", "", 8)
}

func demoSources() []Source {
	var out []Source
	for i, id := range []string{"labtest", "pricehistory", "reviews", "deals", "toppicks"} {
		out = append(out, Source{ID: id, Name: catalog.Research[id].Source, PayTo: "0.0." + string(rune('1'+i)) + "00", Doc: catalog.Research[id]})
	}
	return out
}

func TestRunDemo(t *testing.T) {
	for _, m := range []influence.Method{influence.LeaveOneOut, influence.Shapley} {
		e := &Engine{LLM: fakeModel(t), Method: m, Parallel: 4}
		accts := Accounts{Merchant: "0.0.900", MerchantName: "M", Rebate: "0.0.901", Credits: "0.0.902"}
		var price int64 = 289_000_000
		out, err := e.Run(context.Background(), "Buy me noise-cancelling headphones under $300", catalog.Products, demoSources(),
			func(catalog.Product) Terms { return DefaultTerms(price, 500) }, accts, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if out.Pick.ID != "aurora" {
			t.Fatalf("%s: pick %s", m, out.Pick.ID)
		}
		var total int64
		for _, p := range out.Payouts {
			total += p.Tinybar
		}
		if total != price {
			t.Errorf("%s: payouts sum %d != price %d", m, total, price)
		}
		byID := map[string]SourceResult{}
		for _, s := range out.Sources {
			byID[s.ID] = s
		}
		if !byID["toppicks"].Verdict.Flagged || byID["toppicks"].Payout != 0 {
			t.Errorf("%s: cheater not excluded: %+v", m, byID["toppicks"])
		}
		lab := byID["labtest"]
		if lab.Influence == nil || !lab.Influence.Decisive || lab.Influence.PickWithout != "bassline" {
			t.Errorf("%s: lab test should be decisive: %+v", m, lab.Influence)
		}
		if lab.Payout <= byID["deals"].Payout {
			t.Errorf("%s: lab test should earn most", m)
		}
		// Commission = 5% of price; sources get 70% of it.
		var src int64
		for _, s := range out.Sources {
			src += s.Payout
		}
		if src != price*500/10000*7000/10000 {
			t.Errorf("%s: sources got %d", m, src)
		}
	}
}

func TestExcludedSourceNotUsed(t *testing.T) {
	e := &Engine{LLM: fakeModel(t), Method: influence.LeaveOneOut, Parallel: 4}
	accts := Accounts{Merchant: "0.0.900", Rebate: "0.0.901", Credits: "0.0.902"}
	out, err := e.Run(context.Background(), "q", catalog.Products, demoSources(),
		func(catalog.Product) Terms { return DefaultTerms(249_000_000, 500) }, accts, []string{"labtest"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Pick.ID != "bassline" {
		t.Fatalf("without lab test want bassline, got %s", out.Pick.ID)
	}
	for _, s := range out.Sources {
		if s.ID == "labtest" && s.Payout != 0 {
			t.Error("excluded source was paid")
		}
	}
}
