package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RudranshG07/some/internal/agent"
	"github.com/RudranshG07/some/internal/catalog"
	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/engine"
	"github.com/RudranshG07/some/internal/guard"
	"github.com/RudranshG07/some/internal/influence"
	"github.com/RudranshG07/some/internal/score"
)

// fakeAPI is a minimal Telegram Bot API: it hands out queued updates and records sent messages.
type fakeAPI struct {
	mu      sync.Mutex
	updates []map[string]any
	next    int64
	sent    []map[string]any
	edits   []map[string]any
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var p map[string]any
	json.NewDecoder(r.Body).Decode(&p)
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	reply := func(v any) { json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": v}) }
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "getMe":
		reply(map[string]any{"username": "credits_test_bot"})
	case "getUpdates":
		ups := f.updates
		f.updates = nil
		if len(ups) == 0 {
			f.mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			f.mu.Lock()
		}
		if ups == nil {
			ups = []map[string]any{}
		}
		reply(ups)
	case "sendMessage":
		f.next++
		p["message_id"] = f.next
		f.sent = append(f.sent, p)
		reply(map[string]any{"message_id": f.next, "chat": map[string]any{"id": p["chat_id"]}})
	case "editMessageText":
		f.edits = append(f.edits, p)
		reply(true)
	default:
		reply(true)
	}
}

func (f *fakeAPI) push(u map[string]any) {
	f.mu.Lock()
	u["update_id"] = len(f.sent)*10 + 1
	f.updates = append(f.updates, u)
	f.mu.Unlock()
}

// waitFor returns the first sent message containing want.
func (f *fakeAPI) waitFor(t *testing.T, want string) map[string]any {
	t.Helper()
	for i := 0; i < 300; i++ {
		f.mu.Lock()
		for _, m := range f.sent {
			if strings.Contains(m["text"].(string), want) {
				f.mu.Unlock()
				return m
			}
		}
		f.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no message containing %q", want)
	return nil
}

// waitForEdit waits for an edited message whose text is exactly want.
func (f *fakeAPI) waitForEdit(t *testing.T, want string) {
	t.Helper()
	for i := 0; i < 300; i++ {
		f.mu.Lock()
		for _, m := range f.edits {
			if m["text"] == want {
				f.mu.Unlock()
				return
			}
		}
		f.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no edit with text %q", want)
}

func fakeShop(calls *[][]string) ShopFunc {
	return func(_ context.Context, request string, excluded []string, emit agent.Emit) (*agent.Purchase, error) {
		if request == "hi" {
			return nil, &agent.NotShoppable{Reply: "What would you like to buy?"}
		}
		*calls = append(*calls, excluded)
		for _, ev := range []string{"paying", "guard", "thinking", "settling", "settled"} {
			emit(engine.Event{Type: ev})
		}
		pick := catalog.Product{Name: "Aurora ANC 700", PriceUSD: 289}
		lab := &influence.SourceInfluence{Share: 1, Decisive: true}
		srcs := []engine.SourceResult{
			{Source: engine.Source{ID: "labtest", Name: "LabBench"}, Influence: lab, Payout: 10_100_000},
			{Source: engine.Source{ID: "toppicks", Name: "TopPicks Daily"}, Verdict: guard.Verdict{Flagged: true}},
		}
		if len(excluded) > 0 {
			pick = catalog.Product{Name: "Bassline QC Pro", PriceUSD: 249}
			srcs = srcs[1:]
		}
		out := &engine.Outcome{Request: request, Pick: pick, Reason: "Best measured noise cancelling.", Sources: srcs,
			Payouts: []engine.Payout{{Role: "merchant", Label: "Northwind Audio", Tinybar: 275_000_000}}}
		blocked := []score.Impact{{Name: "SpamWire", Grade: "F", Reason: "caught trying to trick the agent in 3 of 3 purchases"}}
		return &agent.Purchase{Blocked: blocked, Outcome: out, SettleTx: "0.0.1@1.2", SettleURL: "https://hashscan.io/testnet/transaction/x", HCSSeq: 7, HCSURL: "https://hashscan.io/testnet/topic/0.0.2"}, nil
	}
}

func TestPurchaseAndRemoveFlow(t *testing.T) {
	api := &fakeAPI{}
	srv := httptest.NewServer(api)
	defer srv.Close()
	var calls [][]string
	bot := &Bot{Token: "T", API: srv.URL, Shop: fakeShop(&calls), Lock: &sync.Mutex{}, Cooldown: time.Minute,
		Sources: []config.SourceConfig{{ID: "labtest", Name: "LabBench"}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go bot.Run(ctx)

	api.push(map[string]any{"message": map[string]any{"message_id": 1, "chat": map[string]any{"id": 42}, "text": "Buy me headphones under $300"}})
	res := api.waitFor(t, "Bought Aurora ANC 700 for $289")
	text := res["text"].(string)
	for _, want := range []string{"LabBench: 100%, decisive, earned 0.101 ℏ", "TopPicks Daily: caught cheating", "Northwind Audio +2.75 ℏ", "Receipt #7 on HCS", "Split per call, every source would get", "including TopPicks Daily, which cheated", "Not paid:</b> SpamWire, grade F"} {
		if !strings.Contains(text, want) {
			t.Errorf("result missing %q:\n%s", want, text)
		}
	}
	kb, _ := json.Marshal(res["reply_markup"])
	if !strings.Contains(string(kb), `"rm:labtest"`) {
		t.Fatalf("no remove button: %s", kb)
	}

	api.push(map[string]any{"callback_query": map[string]any{"id": "cb", "data": "rm:labtest",
		"message": map[string]any{"message_id": res["message_id"], "chat": map[string]any{"id": 42}}}})
	api.waitFor(t, "Without LabBench, the agent bought Bassline QC Pro instead of Aurora ANC 700.")
	if len(calls) != 2 || len(calls[1]) != 1 || calls[1][0] != "labtest" {
		t.Errorf("shop calls = %v", calls)
	}
}

func TestBusyLockRefuses(t *testing.T) {
	api := &fakeAPI{}
	srv := httptest.NewServer(api)
	defer srv.Close()
	lock := &sync.Mutex{}
	lock.Lock()
	var calls [][]string
	bot := &Bot{Token: "T", API: srv.URL, Shop: fakeShop(&calls), Lock: lock}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go bot.Run(ctx)
	api.push(map[string]any{"message": map[string]any{"message_id": 1, "chat": map[string]any{"id": 1}, "text": "buy headphones"}})
	api.waitFor(t, "Another purchase is running")
	if len(calls) != 0 {
		t.Errorf("shop ran while locked")
	}
}

func TestNotShoppableReply(t *testing.T) {
	api := &fakeAPI{}
	srv := httptest.NewServer(api)
	defer srv.Close()
	var calls [][]string
	bot := &Bot{Token: "T", API: srv.URL, Shop: fakeShop(&calls), Lock: &sync.Mutex{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go bot.Run(ctx)
	api.push(map[string]any{"message": map[string]any{"message_id": 1, "chat": map[string]any{"id": 5}, "text": "/buy hi"}})
	api.waitForEdit(t, "What would you like to buy?")
}
