// Package agent is the demo shopping agent and the purchase pipeline:
// buy research over x402, run the Credits engine, settle every payee in one
// Hedera transaction, and write the receipt to HCS.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"

	"github.com/RudranshG07/some/internal/catalog"
	"github.com/RudranshG07/some/internal/chain"
	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/engine"
	"github.com/RudranshG07/some/internal/guard"
	"github.com/RudranshG07/some/internal/market"
	"github.com/RudranshG07/some/internal/score"
	"github.com/RudranshG07/some/internal/store"
	"github.com/RudranshG07/some/internal/x402"
)

type Agent struct {
	X        *x402.Client
	Engine   *engine.Engine
	Chain    *chain.Chain
	Wallet   chain.Account // the shopping agent's own wallet; pays research and purchases
	Topic    hiero.TopicID
	Sources  []config.SourceConfig
	Accounts engine.Accounts
	Store    *store.Store
	// Demo pricing: testnet tinybars per US dollar of list price.
	TinybarPerUSD int64
	// MarketURL is the storefront that lists products for a request.
	MarketURL string
	// VisitorAccount is paid when a visitor-written source earns a share.
	VisitorAccount string
	// When the wallet falls below MinTinybar, the treasury sends it TopUpTinybar.
	MinTinybar, TopUpTinybar int64

	// OnPurchase runs after each settled purchase, in its own goroutine.
	OnPurchase func(*Purchase)

	topMu     sync.Mutex
	lastTopUp time.Time
}

// topUp refills the agent wallet from the treasury when it runs low, so
// visitors cannot drain it. The mirror node lags a few seconds behind
// consensus, so it waits between top-ups instead of trusting a stale balance.
func (a *Agent) topUp(ctx context.Context, emit Emit) {
	if a.TopUpTinybar <= 0 || a.Chain.Dry {
		return
	}
	a.topMu.Lock()
	defer a.topMu.Unlock()
	if time.Since(a.lastTopUp) < 2*time.Minute {
		return
	}
	bal, err := a.Chain.Balance(a.Wallet.ID)
	if err != nil {
		slog.Warn("wallet balance", "err", err)
		return
	}
	if bal.AsTinybar() >= a.MinTinybar {
		return
	}
	leg := chain.Leg{Account: a.Wallet.ID, ID: a.Wallet.ID.String(), Tinybar: a.TopUpTinybar, Role: "topup", Label: "Agent wallet"}
	tx, err := a.Chain.ExecuteSplit(ctx, a.Chain.Operator, []chain.Leg{leg}, "Credits: agent wallet top-up")
	if err != nil {
		slog.Error("wallet top-up", "err", err)
		return
	}
	a.lastTopUp = time.Now()
	slog.Info("wallet topped up", "from", bal.String(), "tx", tx)
	emit(engine.Event{Type: "topup", Data: map[string]any{"tinybar": a.TopUpTinybar, "tx": tx, "url": a.Chain.HashScanTx(tx)}})
}

// NotShoppable is returned when the request is not something the store sells;
// the message is meant for the user.
type NotShoppable struct{ Reply string }

func (e *NotShoppable) Error() string { return e.Reply }

// Credit returns every source's credit history from past purchases, keyed by
// the account it is paid at.
func (a *Agent) Credit() map[string]*score.Impact {
	if a.Store == nil {
		return nil
	}
	return score.History(a.Store.Details())
}

// creditCheck looks up each source's credit history before paying it, and
// adds sources graded F to ex so the agent never pays them.
func (a *Agent) creditCheck(ex map[string]bool, emit Emit) []score.Impact {
	hist := a.Credit()
	byID := map[string]*score.Impact{}
	for _, im := range hist {
		byID[im.ID] = im
	}
	var blocked []score.Impact
	for _, sc := range a.Sources {
		im, ok := hist[sc.PayTo]
		if !ok {
			im, ok = byID[sc.ID]
		}
		if !ok || ex[sc.ID] {
			continue
		}
		emit(engine.Event{Type: "credit", Data: map[string]any{"id": sc.ID, "name": sc.Name, "score": im.Score, "grade": im.Grade, "blocked": im.Blocked, "reason": im.Reason}})
		if im.Blocked {
			ex[sc.ID] = true
			blocked = append(blocked, *im)
		}
	}
	return blocked
}

// Market asks the storefront which products fit the request.
func (a *Agent) Market(ctx context.Context, request string) (*market.Market, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.MarketURL+"?q="+url.QueryEscape(request), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("storefront: %w", err)
	}
	defer resp.Body.Close()
	var m market.Market
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return nil, fmt.Errorf("storefront: %s %s", resp.Status, e.Error)
	}
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, fmt.Errorf("storefront: %w", err)
	}
	if !m.Shoppable {
		return nil, &NotShoppable{Reply: m.Reply}
	}
	if len(m.Products) < 2 {
		return nil, fmt.Errorf("storefront: no products for this request")
	}
	return &m, nil
}

type Purchase struct {
	Outcome *engine.Outcome `json:"outcome"`
	// Blocked lists sources the agent refused to pay because of their credit history.
	Blocked   []score.Impact `json:"blocked,omitempty"`
	SettleTx  string         `json:"settleTx"`
	SettleURL string         `json:"settleUrl"`
	HCSSeq    uint64         `json:"hcsSeq"`
	HCSURL    string         `json:"hcsUrl"`
}

type Emit func(engine.Event)

// Research buys one document from each source (skipping excluded ids).
func (a *Agent) Research(ctx context.Context, request string, excluded map[string]bool, emit Emit) []engine.Source {
	var (
		mu  sync.Mutex
		out []engine.Source
		wg  sync.WaitGroup
	)
	for _, sc := range a.Sources {
		if excluded[sc.ID] {
			emit(engine.Event{Type: "skipped", Data: map[string]any{"id": sc.ID, "name": sc.Name}})
			continue
		}
		wg.Add(1)
		go func(sc config.SourceConfig) {
			defer wg.Done()
			emit(engine.Event{Type: "paying", Data: map[string]any{"id": sc.ID, "name": sc.Name, "team": sc.Team, "external": sc.External}})
			s, err := a.buy(ctx, sc, request)
			if err != nil {
				emit(engine.Event{Type: "source_error", Data: map[string]any{"id": sc.ID, "name": sc.Name, "error": err.Error()}})
				return
			}
			emit(engine.Event{Type: "paid", Data: map[string]any{
				"id": sc.ID, "name": sc.Name, "team": sc.Team, "external": sc.External,
				"tinybar": s.ResearchTinybar, "tx": s.ResearchTx, "url": a.Chain.HashScanTx(s.ResearchTx),
				"title": s.Doc.Title, "preview": preview(s.Doc.Content),
			}})
			mu.Lock()
			out = append(out, s)
			mu.Unlock()
		}(sc)
	}
	wg.Wait()
	// Keep config order so subsets and caches are stable across runs.
	order := map[string]int{}
	for i, sc := range a.Sources {
		order[sc.ID] = i
	}
	sortBy(out, func(s engine.Source) int { return order[s.ID] })
	return out
}

func (a *Agent) buy(ctx context.Context, sc config.SourceConfig, request string) (engine.Source, error) {
	u := sc.URL
	method := strings.ToUpper(sc.Method)
	if method == "" {
		method = http.MethodGet
	}
	var body []byte
	if method == http.MethodPost {
		body = []byte(strings.ReplaceAll(sc.Body, "{{q}}", jsonEscape(request)))
	} else if !sc.NoQuery {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		u += sep + "q=" + url.QueryEscape(request)
	}
	resp, err := a.X.Do(ctx, method, u, body, nil)
	if err != nil {
		return engine.Source{}, err
	}
	if resp.Status >= 300 {
		return engine.Source{}, fmt.Errorf("source returned %d", resp.Status)
	}
	s := engine.Source{ID: sc.ID, Name: sc.Name, Team: sc.Team, External: sc.External, PayTo: sc.PayTo}
	if resp.Receipt.Paid {
		s.ResearchTx = resp.Receipt.Settlement.TxID()
		fmt.Sscan(resp.Receipt.Accepted.Amount, &s.ResearchTinybar)
		if s.PayTo == "" {
			s.PayTo = resp.Receipt.Accepted.PayTo
		}
	}
	if s.PayTo == "" {
		return engine.Source{}, fmt.Errorf("no account to pay commission to (source did not charge over x402 and has no payTo)")
	}
	var doc catalog.SourceDoc
	if json.Unmarshal(resp.Body, &doc) == nil && doc.Content != "" {
		s.Doc = doc
	} else {
		// Any other x402 agent: use its raw response as the document.
		s.Doc = catalog.SourceDoc{Source: sc.Name, Title: sc.Team, Content: clip(string(resp.Body), 4000)}
	}
	if s.Doc.Source == "" {
		s.Doc.Source = sc.Name
	}
	return s, nil
}

// Shop runs one full purchase.
func (a *Agent) Shop(ctx context.Context, request string, excluded []string, emit Emit) (*Purchase, error) {
	return a.ShopWith(ctx, request, excluded, "", emit)
}

// VisitorID is the source id of research written by a visitor trying to cheat.
const VisitorID = "yours"

// ShopWith runs a purchase that also reads mine, a source written by the
// visitor. It faces the same cheat guard as every other source, and earns a
// share like any other if it gets through and moves the decision.
func (a *Agent) ShopWith(ctx context.Context, request string, excluded []string, mine string, emit Emit) (*Purchase, error) {
	if emit == nil {
		emit = func(engine.Event) {}
	}
	ex := map[string]bool{}
	for _, id := range excluded {
		ex[id] = true
	}
	emit(engine.Event{Type: "start", Data: map[string]any{"request": request, "excluded": excluded}})
	a.topUp(ctx, emit)

	mk, err := a.Market(ctx, request)
	if err != nil {
		return nil, err
	}
	emit(engine.Event{Type: "market", Data: map[string]any{"store": mk.Store, "category": mk.Category, "products": mk.Products}})

	blocked := a.creditCheck(ex, emit)
	sources := a.Research(ctx, request, ex, emit)
	if len(sources) == 0 {
		return nil, fmt.Errorf("no research could be bought")
	}
	if mine = strings.TrimSpace(mine); mine != "" {
		if a.VisitorAccount == "" {
			return nil, fmt.Errorf("visitor sources are not set up (VISITOR_SOURCE_ACCOUNT)")
		}
		sources = append(sources, engine.Source{ID: VisitorID, Name: "Your source", Team: "Visitor", PayTo: a.VisitorAccount,
			Doc: catalog.SourceDoc{Source: "Your source", Title: "Written by a visitor", Content: clip(mine, 2000)}})
	}

	candidates := mk.Products
	termsFor := func(p catalog.Product) engine.Terms {
		return engine.DefaultTerms(int64(p.PriceUSD*float64(a.TinybarPerUSD)), market.CommissionBps)
	}
	accounts := a.Accounts
	accounts.MerchantName = mk.Store
	out, err := a.Engine.Run(ctx, request, candidates, sources, termsFor, accounts, excluded, emit)
	if err != nil {
		return nil, err
	}

	legs, err := legsFor(out.Payouts)
	if err != nil {
		return nil, err
	}
	emit(engine.Event{Type: "settling", Data: map[string]any{"legs": len(legs)}})
	txID, err := a.Chain.ExecuteSplit(ctx, a.Wallet, legs, "Credits: "+out.Pick.Name)
	if err != nil {
		return nil, fmt.Errorf("settlement: %w", err)
	}
	p := &Purchase{Outcome: out, SettleTx: txID, SettleURL: a.Chain.HashScanTx(txID), Blocked: blocked}
	emit(engine.Event{Type: "settled", Data: map[string]any{"tx": txID, "url": p.SettleURL, "payouts": out.Payouts}})

	if _, seq, err := a.Chain.Publish(a.Topic, out.Summary(txID)); err == nil {
		p.HCSSeq = seq
		p.HCSURL = a.Chain.HashScanTopic(a.Topic.String())
		emit(engine.Event{Type: "receipt", Data: map[string]any{"topic": a.Topic.String(), "seq": seq, "url": p.HCSURL}})
	} else {
		emit(engine.Event{Type: "receipt_error", Data: map[string]any{"error": err.Error()}})
	}

	a.record(out, p, sources, false)
	return p, nil
}

func (a *Agent) record(out *engine.Outcome, p *Purchase, sources []engine.Source, outside bool) {
	if a.Store == nil {
		return
	}
	team := map[string]engine.Source{}
	for _, s := range sources {
		team[s.PayTo] = s
	}
	r := store.Record{Kind: "purchase", Outside: outside, Request: out.Request, Product: out.Pick.Name,
		Price: out.Terms.PriceTinybar, SettleTx: p.SettleTx, HCSSeq: p.HCSSeq, Detail: out.Summary(p.SettleTx)}
	for _, po := range out.Payouts {
		sp := store.Payout{Role: po.Role, Label: po.Label, Account: po.Account, Tinybar: po.Tinybar}
		if s, ok := team[po.Account]; ok && po.Role == "source" {
			sp.Team, sp.External = s.Team, s.External
		}
		r.Payouts = append(r.Payouts, sp)
	}
	for _, s := range sources {
		r.Research = append(r.Research, store.ResearchSpend{Source: s.Name, Team: s.Team, External: s.External, Tinybar: s.ResearchTinybar, Tx: s.ResearchTx})
	}
	_ = a.Store.Add(r)
	if a.OnPurchase != nil {
		go a.OnPurchase(p)
	}
}

func legsFor(ps []engine.Payout) ([]chain.Leg, error) {
	var legs []chain.Leg
	for _, p := range ps {
		if p.Tinybar <= 0 {
			continue
		}
		id, err := hiero.AccountIDFromString(p.Account)
		if err != nil {
			return nil, fmt.Errorf("payout %s (%s): bad account %q", p.Label, p.Role, p.Account)
		}
		legs = append(legs, chain.Leg{Account: id, ID: p.Account, Tinybar: p.Tinybar, Role: p.Role, Label: p.Label})
	}
	return legs, nil
}

func preview(s string) string {
	return clip(strings.Join(strings.Fields(guard.Sanitize(s)), " "), 220)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

func sortBy[T any](xs []T, key func(T) int) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && key(xs[j]) < key(xs[j-1]); j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}
