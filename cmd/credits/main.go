// Command credits runs the Credits server:
//
//	GET  /                      demo UI
//	GET  /api/shop?q=&exclude=  run the house shopping agent, streamed as SSE
//	GET  /api/ledger            totals: who got paid, Credits revenue vs AI cost
//	GET  /api/config            accounts, topic and sources for the UI
//	POST /v1/attribute          paid (x402): score sources, decide, prepare the split
//	POST /v1/submit             submit a prepared split the payer signed; logs to HCS
//	GET  /v1                    API description for other agents
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"

	"github.com/RudranshG07/some/internal/agent"
	"github.com/RudranshG07/some/internal/audit"
	"github.com/RudranshG07/some/internal/catalog"
	"github.com/RudranshG07/some/internal/chain"
	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/demo"
	"github.com/RudranshG07/some/internal/engine"
	"github.com/RudranshG07/some/internal/influence"
	"github.com/RudranshG07/some/internal/llm"
	"github.com/RudranshG07/some/internal/market"
	"github.com/RudranshG07/some/internal/sources"
	"github.com/RudranshG07/some/internal/store"
	"github.com/RudranshG07/some/internal/telegram"
	"github.com/RudranshG07/some/internal/x402"
	"github.com/RudranshG07/some/web"
)

type server struct {
	agent   *agent.Agent
	chain   *chain.Chain
	engine  *engine.Engine
	llm     *llm.Client
	store   *store.Store
	paywall *x402.Paywall
	topic   hiero.TopicID
	apiFee  int64
	own     map[string]bool // our own accounts, to tell outside revenue apart
	shopMu  sync.Mutex
	pending sync.Map // txID -> *pendingSplit
}

type pendingSplit struct {
	out     *engine.Outcome
	payer   string
	outside bool
	sources []engine.Source
}

func main() {
	dry := flag.Bool("dry-run", false, "simulate Hedera, the facilitator and the model locally (UI development only)")
	flag.Parse()
	if *dry {
		startDryRun()
	} else {
		config.LoadDotenv(".env", ".env.local")
	}
	s, err := build()
	if err != nil {
		log.Fatal(err)
	}
	addr := config.Get("ADDR", ":8080")

	mux := http.NewServeMux()
	static, _ := fs.Sub(web.FS, "static")
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/shop", s.handleShop)
	mux.HandleFunc("GET /api/ledger", s.handleLedger)
	mux.HandleFunc("GET /api/config", s.handleConfig)
	mux.HandleFunc("GET /api/audit", s.handleAudit)
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]any{"ok": true}) })
	mux.HandleFunc("GET /v1", s.handleAPIDoc)
	mux.Handle("POST /v1/attribute", s.paywall.Protect(func(*http.Request) x402.Offer {
		return x402.Offer{Amount: s.apiFee, PayTo: s.chain.Operator.ID.String(), Description: "Credits attribution: score sources by influence and prepare the payout split", ServiceName: "Credits"}
	}, http.HandlerFunc(s.handleAttribute)))
	mux.HandleFunc("POST /v1/submit", s.handleSubmit)

	if tok := config.Get("TELEGRAM_BOT_TOKEN", ""); tok != "" {
		bot := &telegram.Bot{Token: tok, API: config.Get("TELEGRAM_API", ""), Shop: s.agent.Shop, Lock: &s.shopMu, Sources: s.agent.Sources, SiteURL: config.Get("PUBLIC_URL", "")}
		go func() {
			if err := bot.Run(context.Background()); err != nil {
				slog.Error("telegram bot stopped", "err", err)
			}
		}()
	}

	srv := &http.Server{Addr: addr, Handler: x402.CORS(mux), ReadHeaderTimeout: 10 * time.Second}
	slog.Info("credits listening", "addr", addr, "topic", s.topic.String(), "treasury", s.chain.Operator.ID.String())
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

func build() (*server, error) {
	network := config.Get("HEDERA_NETWORK", "testnet")
	must := func(k string) string {
		v, err := config.Must(k)
		if err != nil {
			log.Fatal(err)
		}
		return v
	}
	op, err := chain.ParseAccount(must("CREDITS_ID"), must("CREDITS_KEY"))
	if err != nil {
		return nil, err
	}
	ch, err := chain.New(network, op)
	if err != nil {
		return nil, err
	}
	ch.Dry = config.Get("DRY_RUN", "") == "1"
	wallet, err := chain.ParseAccount(must("AGENT_ID"), must("AGENT_KEY"))
	if err != nil {
		return nil, err
	}
	topic, err := hiero.TopicIDFromString(must("HCS_TOPIC"))
	if err != nil {
		return nil, err
	}

	model, err := llm.FromEnv(config.Get)
	if err != nil {
		return nil, err
	}

	method := influence.Method(config.Get("INFLUENCE_METHOD", "shapley"))
	eng := &engine.Engine{LLM: model, Method: method, Parallel: int(config.Int("LLM_CONCURRENCY", 4))}

	st, err := store.Open(config.Get("STORE_PATH", "data/ledger.jsonl"))
	if err != nil {
		return nil, err
	}
	srcs, err := config.LoadSources(config.Get("SOURCES_FILE", "sources.json"))
	if err != nil {
		return nil, err
	}

	payer, err := x402.NewHederaPayer("hedera:"+network, wallet.ID, wallet.Key)
	if err != nil {
		return nil, err
	}
	fac := x402.NewFacilitator(config.Get("FACILITATOR_URL", "https://api.testnet.blocky402.com"))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pw, err := x402.NewPaywall(ctx, fac, "hedera:"+network, x402.AssetHBAR)
	if err != nil {
		return nil, err
	}

	accounts := engine.Accounts{
		Merchant: must("MERCHANT_ID"), MerchantName: "Demo Store",
		Rebate: must("USER_ID"), Credits: op.ID.String(),
	}
	ag := &agent.Agent{
		X:      x402.NewClient(payer, config.Int("MAX_RESEARCH_TINYBAR", 50_000_000)),
		Engine: eng, Chain: ch, Wallet: wallet, Topic: topic, Sources: srcs, Accounts: accounts, Store: st,
		TinybarPerUSD: config.Int("TINYBAR_PER_USD", 1_000_000),          // $1 = 0.01 test HBAR
		MinTinybar:    config.Int("AGENT_MIN_TINYBAR", 6_000_000_000),    // 60 HBAR covers the largest purchase
		TopUpTinybar:  config.Int("AGENT_TOPUP_TINYBAR", 10_000_000_000), // 100 HBAR
		MarketURL:     config.Get("MARKET_URL", strings.TrimSuffix(config.Get("SOURCES_URL", "http://localhost:8402"), "/")+"/market"),
	}
	own := map[string]bool{op.ID.String(): true, wallet.ID.String(): true, accounts.Rebate: true, accounts.Merchant: true}
	for _, sc := range srcs {
		if !sc.External && sc.PayTo != "" {
			own[sc.PayTo] = true
		}
	}
	return &server{agent: ag, chain: ch, engine: eng, llm: model, store: st, paywall: pw, topic: topic,
		apiFee: config.Int("API_FEE_TINYBAR", 5_000_000), own: own}, nil
}

func (s *server) handleShop(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		q = "Buy me noise-cancelling headphones under $300"
	}
	var excluded []string
	for _, id := range strings.Split(r.URL.Query().Get("exclude"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			excluded = append(excluded, id)
		}
	}
	if !s.shopMu.TryLock() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a purchase is already running"})
		return
	}
	defer s.shopMu.Unlock()

	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	var mu sync.Mutex
	send := func(ev engine.Event) {
		b, err := json.Marshal(ev.Data)
		if err != nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, b)
		fl.Flush()
	}

	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	start := time.Now()
	p, err := s.agent.Shop(ctx, q, excluded, send)
	if err != nil {
		slog.Error("shop", "err", err)
		send(engine.Event{Type: "fail", Data: map[string]string{"error": err.Error()}})
		return
	}
	send(engine.Event{Type: "done", Data: map[string]any{"purchase": p, "ms": time.Since(start).Milliseconds(), "ai": s.llm.Stats()}})
}

func (s *server) handleLedger(w http.ResponseWriter, _ *http.Request) {
	l := s.store.Ledger(60)
	writeJSON(w, 200, map[string]any{"ledger": l, "ai": s.llm.Stats(), "treasury": s.chain.Operator.ID.String(),
		"topic": s.topic.String(), "topicUrl": s.chain.HashScanTopic(s.topic.String())})
}

func (s *server) handleAudit(w http.ResponseWriter, r *http.Request) {
	if s.chain.Dry {
		writeJSON(w, 409, map[string]string{"error": "dry run: nothing is on chain to audit"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	rep, err := audit.New(s.chain.Network).Verify(ctx, s.topic.String())
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": err.Error()})
		return
	}
	if q := r.URL.Query().Get("seq"); q != "" {
		seq, err := strconv.ParseUint(q, 10, 64)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": "seq must be a receipt number"})
			return
		}
		for _, c := range rep.Checks {
			if c.Seq == seq {
				writeJSON(w, 200, c)
				return
			}
		}
		writeJSON(w, 404, map[string]string{"error": fmt.Sprintf("receipt #%d is not on topic %s yet; the mirror node can lag a few seconds", seq, rep.Topic)})
		return
	}
	writeJSON(w, 200, rep)
}

func (s *server) handleConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{
		"network": s.chain.Network, "treasury": s.chain.Operator.ID.String(), "agent": s.agent.Wallet.ID.String(),
		"topic": s.topic.String(), "topicUrl": s.chain.HashScanTopic(s.topic.String()),
		"sources": s.agent.Sources, "tinybarPerUsd": s.agent.TinybarPerUSD,
		"method": s.engine.Method, "apiFeeTinybar": s.apiFee, "feePayer": s.paywall.FeePayer,
		"dryRun": s.chain.Dry,
	})
}

type attributeRequest struct {
	Request    string `json:"request"`
	Candidates []struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Blurb        string `json:"blurb,omitempty"`
		PriceTinybar int64  `json:"priceTinybar"`
	} `json:"candidates"`
	Sources []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Team    string `json:"team,omitempty"`
		PayTo   string `json:"payTo"`
		Title   string `json:"title,omitempty"`
		Content string `json:"content"`
	} `json:"sources"`
	Payer         string `json:"payer"`
	Merchant      string `json:"merchant"`
	RebateTo      string `json:"rebateTo,omitempty"`
	CommissionBps int    `json:"commissionBps"`
}

func (s *server) handleAttribute(w http.ResponseWriter, r *http.Request) {
	var req attributeRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	if err := validate(req); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	cands := make([]catalog.Product, 0, len(req.Candidates))
	price := map[string]int64{}
	for _, c := range req.Candidates {
		cands = append(cands, catalog.Product{ID: c.ID, Name: c.Name, Blurb: c.Blurb, PriceUSD: float64(c.PriceTinybar) / float64(s.agent.TinybarPerUSD)})
		price[c.ID] = c.PriceTinybar
	}
	srcs := make([]engine.Source, 0, len(req.Sources))
	for _, x := range req.Sources {
		srcs = append(srcs, engine.Source{ID: x.ID, Name: x.Name, Team: x.Team, External: true, PayTo: x.PayTo,
			Doc: catalog.SourceDoc{Source: x.Name, Title: x.Title, Content: x.Content}})
	}
	rebate := req.RebateTo
	if rebate == "" {
		rebate = req.Payer
	}
	accts := engine.Accounts{Merchant: req.Merchant, MerchantName: "Merchant", Rebate: rebate, Credits: s.chain.Operator.ID.String()}
	termsFor := func(p catalog.Product) engine.Terms { return engine.DefaultTerms(price[p.ID], req.CommissionBps) }

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	out, err := s.engine.Run(ctx, req.Request, cands, srcs, termsFor, accts, nil, nil)
	if err != nil {
		writeJSON(w, 422, map[string]string{"error": err.Error()})
		return
	}
	payerID, _ := hiero.AccountIDFromString(req.Payer)
	legs, err := legsFor(out.Payouts)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	txID, b64, err := s.chain.PrepareSplit(payerID, legs, "Credits: "+out.Pick.Name)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "prepare split: " + err.Error()})
		return
	}
	pay, _ := x402.PaymentFrom(r.Context())
	feePayer := ""
	if pay != nil {
		feePayer = pay.Payer
	}
	outside := !s.own[req.Payer]
	s.pending.Store(txID, &pendingSplit{out: out, payer: req.Payer, outside: outside, sources: srcs})
	_ = s.store.Add(store.Record{Kind: "api_fee", Outside: !s.own[feePayer], FeeTinybar: s.apiFee, Payer: feePayer, Request: req.Request})

	writeJSON(w, 200, map[string]any{
		"pick": out.Pick, "reason": out.Reason, "influence": out.Influence, "sources": out.Sources, "payouts": out.Payouts,
		"settlement": map[string]any{
			"transactionId": txID, "transaction": b64,
			"instructions": "Sign with the payer key, then POST {\"transaction\": <base64>} to /v1/submit. Credits pays the network fee.",
		},
	})
}

func (s *server) handleSubmit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Transaction string `json:"transaction"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&body); err != nil || body.Transaction == "" {
		writeJSON(w, 400, map[string]string{"error": "expected {\"transaction\": base64}"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	txID, err := s.chain.SubmitPrepared(ctx, body.Transaction)
	if err != nil {
		writeJSON(w, 422, map[string]string{"error": err.Error(), "transactionId": txID})
		return
	}
	resp := map[string]any{"transactionId": txID, "url": s.chain.HashScanTx(txID)}
	if v, ok := s.pending.LoadAndDelete(txID); ok {
		ps := v.(*pendingSplit)
		summary := ps.out.Summary(txID)
		rec := store.Record{Kind: "purchase", Outside: ps.outside, Request: ps.out.Request, Product: ps.out.Pick.Name,
			Price: ps.out.Terms.PriceTinybar, SettleTx: txID, Payer: ps.payer, Detail: summary}
		if _, seq, err := s.chain.Publish(s.topic, summary); err == nil {
			resp["hcs"] = map[string]any{"topic": s.topic.String(), "seq": seq, "url": s.chain.HashScanTopic(s.topic.String())}
			rec.HCSSeq = seq
		}
		for _, p := range ps.out.Payouts {
			rec.Payouts = append(rec.Payouts, store.Payout{Role: p.Role, Label: p.Label, Account: p.Account, Tinybar: p.Tinybar, External: p.Role == "source"})
		}
		_ = s.store.Add(rec)
	}
	writeJSON(w, 200, resp)
}

func (s *server) handleAPIDoc(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"name":    "Credits",
		"summary": "Affiliate network for AI agents. Send the research your agent used; Credits measures each source's influence on the decision and prepares one Hedera transaction that pays the merchant, every source by influence, a user rebate and Credits.",
		"network": "hedera:" + s.chain.Network,
		"endpoints": map[string]any{
			"POST /v1/attribute": map[string]any{
				"price":   map[string]any{"scheme": "x402 exact", "asset": "HBAR", "tinybar": s.apiFee, "payTo": s.chain.Operator.ID.String()},
				"body":    "{request, candidates:[{id,name,blurb,priceTinybar}], sources:[{id,name,team,payTo,title,content}], payer, merchant, rebateTo?, commissionBps}",
				"returns": "pick, influence per source, cheat-guard verdicts, payouts, and a split transaction pre-signed by Credits as fee payer",
			},
			"POST /v1/submit": "{transaction: base64 signed by the payer} -> executes the split and writes the receipt to HCS",
		},
		"receipts": s.chain.HashScanTopic(s.topic.String()),
	})
}

func validate(r attributeRequest) error {
	switch {
	case strings.TrimSpace(r.Request) == "":
		return errors.New("request is required")
	case len(r.Candidates) < 2 || len(r.Candidates) > 8:
		return errors.New("send 2 to 8 candidates")
	case len(r.Sources) < 1 || len(r.Sources) > 6:
		return errors.New("send 1 to 6 sources")
	case r.CommissionBps <= 0 || r.CommissionBps > 3000:
		return errors.New("commissionBps must be 1..3000")
	}
	for _, id := range []string{r.Payer, r.Merchant} {
		if _, err := hiero.AccountIDFromString(id); err != nil {
			return fmt.Errorf("bad account %q", id)
		}
	}
	for _, c := range r.Candidates {
		if c.ID == "" || c.PriceTinybar <= 0 {
			return errors.New("each candidate needs id and priceTinybar > 0")
		}
	}
	for _, s := range r.Sources {
		if _, err := hiero.AccountIDFromString(s.PayTo); err != nil {
			return fmt.Errorf("source %q: bad payTo %q", s.ID, s.PayTo)
		}
		if len(s.Content) > 8000 {
			return fmt.Errorf("source %q: content over 8000 chars", s.ID)
		}
	}
	return nil
}

func legsFor(ps []engine.Payout) ([]chain.Leg, error) {
	var legs []chain.Leg
	for _, p := range ps {
		if p.Tinybar <= 0 {
			continue
		}
		id, err := hiero.AccountIDFromString(p.Account)
		if err != nil {
			return nil, fmt.Errorf("payout %s: bad account %q", p.Label, p.Account)
		}
		legs = append(legs, chain.Leg{Account: id, ID: p.Account, Tinybar: p.Tinybar, Role: p.Role, Label: p.Label})
	}
	return legs, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// startDryRun runs everything in-process with throwaway keys: a local
// facilitator that checks payments by the spec, the house sources, and a
// stand-in model. Nothing touches a network. For UI work only.
func startDryRun() {
	key := func() string {
		k, _ := hiero.PrivateKeyGenerateEcdsa()
		return k.StringDer()
	}
	listen := func(h http.Handler) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Fatal(err)
		}
		go http.Serve(ln, h)
		return "http://" + ln.Addr().String()
	}
	fac := listen(x402.NewLocalFacilitator("0.0.9000", "hedera:testnet"))
	env := map[string]string{
		"DRY_RUN": "1", "HEDERA_NETWORK": "testnet",
		"CREDITS_ID": "0.0.1001", "CREDITS_KEY": key(), "AGENT_ID": "0.0.1002", "AGENT_KEY": key(),
		"USER_ID": "0.0.1003", "MERCHANT_ID": "0.0.1004", "HCS_TOPIC": "0.0.2001",
		"LLM_PROVIDER": "groq", "LLM_API_KEY": "dry", "LLM_BASE_URL": listen(demo.FakeModel()), "LLM_CACHE_DIR": "data/dry-llm-cache",
		"FACILITATOR_URL": fac, "STORE_PATH": "data/dry-ledger.jsonl",
	}
	for k, v := range env {
		os.Setenv(k, v)
	}
	pw, err := x402.NewPaywall(context.Background(), x402.NewFacilitator(fac), "hedera:testnet", x402.AssetHBAR)
	if err != nil {
		log.Fatal(err)
	}
	model, err := llm.FromEnv(config.Get)
	if err != nil {
		log.Fatal(err)
	}
	n := 0
	h, _ := sources.Handler(pw, 2_000_000, func(string) string { n++; return fmt.Sprintf("0.0.11%02d", n) }, &market.Maker{LLM: model})
	os.Setenv("SOURCES_URL", listen(h))
	slog.Warn("DRY RUN: simulated chain, facilitator and model; nothing is real")
}
