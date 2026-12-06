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
	"encoding/hex"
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
	"sort"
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
	"github.com/RudranshG07/some/internal/score"
	"github.com/RudranshG07/some/internal/sources"
	"github.com/RudranshG07/some/internal/store"
	"github.com/RudranshG07/some/internal/telegram"
	"github.com/RudranshG07/some/internal/x402"
	"github.com/RudranshG07/some/web"
)

type server struct {
	verifier  *score.Verifier
	limits    *limiter
	scores    *score.Store
	disputes  *score.DisputeLog
	chainID   *onchain      // ERC-8004 on Base
	registry  *registryScan // latest ERC-8004 registry sample
	books     *bookkeeper
	started   time.Time
	scoreFee  int64
	agent     *agent.Agent
	chain     *chain.Chain
	engine    *engine.Engine
	llm       *llm.Client
	store     *store.Store
	paywall   *x402.Paywall
	basePay   *x402.Paywall // USDC on Base, nil if not configured
	scoreUSDC int64         // price of a paid lookup in USDC atomic units
	topic     hiero.TopicID
	apiFee    int64
	own       map[string]bool // our own accounts, to tell outside revenue apart
	shopMu    sync.Mutex
	pending   sync.Map // txID -> *pendingSplit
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
	mux.HandleFunc("GET /docs", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, static, "docs.html") })
	mux.HandleFunc("GET /s", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, static, "service.html") })
	mux.HandleFunc("GET /api/service", s.handleService)
	mux.HandleFunc("GET /api/agent", s.handleAgent)
	mux.HandleFunc("GET /agent.json", s.handleRegistration)
	mux.HandleFunc("GET /.well-known/agent-registration.json", s.handleRegistration)
	mux.HandleFunc("GET /agent", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, static, "agent.html") })
	mux.HandleFunc("GET /a", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, static, "service.html") })
	mux.HandleFunc("POST /api/dispute", s.handleDispute)
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("GET /openapi.json", s.handleOpenAPI)
	mux.HandleFunc("GET /api/shop", s.handleShop)
	mux.HandleFunc("GET /api/ledger", s.handleLedger)
	mux.HandleFunc("GET /api/market", s.handleMarket)
	mux.HandleFunc("GET /api/scores", s.handleScores)
	mux.HandleFunc("GET /api/books", s.handleBooks)
	mux.HandleFunc("GET /api/score", s.handleScore)
	mux.HandleFunc("POST /v1/report", s.handleReport)
	mux.Handle("POST /mcp", s.mcpHandler())
	mux.Handle("GET /mcp", s.mcpHandler())
	mux.HandleFunc("GET /badge", s.handleBadge)
	mux.HandleFunc("GET /api/reports", s.handleReports)
	mux.Handle("GET /v1/score", x402.ProtectAny(http.HandlerFunc(s.handlePaidScore), s.scoreChoices()...))
	mux.HandleFunc("GET /api/config", s.handleConfig)
	mux.HandleFunc("GET /api/audit", s.handleAudit)
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]any{"ok": true}) })
	mux.HandleFunc("GET /v1", s.handleAPIDoc)
	mux.Handle("POST /v1/attribute", s.paywall.Protect(func(*http.Request) x402.Offer {
		return x402.Offer{Amount: s.apiFee, PayTo: s.chain.Operator.ID.String(), Description: "Credits attribution: score sources by influence and prepare the payout split", ServiceName: "Credits"}
	}, http.HandlerFunc(s.handleAttribute)))
	mux.HandleFunc("POST /v1/submit", s.handleSubmit)

	if tok := config.Get("TELEGRAM_BOT_TOKEN", ""); tok != "" {
		bot := &telegram.Bot{Token: tok, API: config.Get("TELEGRAM_API", ""), Shop: s.agent.Shop, Lock: &s.shopMu, Sources: s.agent.Sources, SiteURL: config.Get("PUBLIC_URL", ""), Scores: s.scores}
		go func() {
			if err := bot.Run(context.Background()); err != nil {
				slog.Error("telegram bot stopped", "err", err)
			}
		}()
	}

	// The monitor rechecks the services agents use, every few hours, and
	// records each pass on HCS.
	if every := config.Int("MONITOR_HOURS", 6); every > 0 && !s.chain.Dry {
		go s.scores.Monitor(context.Background(), time.Duration(every)*time.Hour, 24, func(msg []byte) (uint64, error) {
			_, seq, err := s.chain.Publish(s.topic, msg)
			return seq, err
		})
	}

	// Credits buys its own gas on Uniswap when its Base wallet runs low.
	if !s.chain.Dry {
		go s.chainID.refuelLoop()
	}

	// The books (revenue and costs) go on HCS once a day.
	if hours := config.Int("BOOKS_HOURS", 24); hours > 0 && !s.chain.Dry {
		go s.books.run(time.Duration(hours) * time.Hour)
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
		Merchant: must("MERCHANT_ID"), MerchantName: "Test Store",
		Rebate: must("USER_ID"), Credits: op.ID.String(),
	}
	ag := &agent.Agent{
		X:      x402.NewClient(payer, config.Int("MAX_RESEARCH_TINYBAR", 50_000_000)),
		Engine: eng, Chain: ch, Wallet: wallet, Topic: topic, Sources: srcs, Accounts: accounts, Store: st,
		TinybarPerUSD:  config.Int("TINYBAR_PER_USD", 1_000_000),          // $1 = 0.01 test HBAR
		MinTinybar:     config.Int("AGENT_MIN_TINYBAR", 6_000_000_000),    // 60 HBAR covers the largest purchase
		TopUpTinybar:   config.Int("AGENT_TOPUP_TINYBAR", 10_000_000_000), // 100 HBAR
		VisitorAccount: config.Get("VISITOR_SOURCE_ACCOUNT", ""),
		MarketURL:      config.Get("MARKET_URL", strings.TrimSuffix(config.Get("SOURCES_URL", "http://localhost:8402"), "/")+"/market"),
	}
	own := map[string]bool{op.ID.String(): true, wallet.ID.String(): true, accounts.Rebate: true, accounts.Merchant: true}
	for _, sc := range srcs {
		if !sc.External && sc.PayTo != "" {
			own[sc.PayTo] = true
		}
	}
	scores := &score.Store{Path: config.Get("SCORES_PATH", "data/scores.json"), Prober: score.NewLiveProber(),
		Feedback: &score.FeedbackLog{Path: config.Get("REPORTS_PATH", "data/reports.jsonl")}}
	srv := &server{scores: scores, disputes: score.OpenDisputes(config.Get("DISPUTES_PATH", "data/disputes.jsonl")), started: time.Now(), verifier: score.NewVerifier(), limits: newLimiter(), scoreFee: config.Int("SCORE_FEE_TINYBAR", 1_000_000), agent: ag, chain: ch, engine: eng, llm: model, store: st, paywall: pw, topic: topic,
		apiFee: config.Int("API_FEE_TINYBAR", 5_000_000), own: own}
	ag.OnPurchase = srv.houseReports
	pw.OnSettled = srv.bookFee
	srv.chainID = newOnchain()
	srv.books = newBookkeeper(srv)
	srv.registry = &registryScan{path: config.Get("AGENT_SCAN_PATH", "data/agents-scan.json")}
	if ch.Dry && srv.chainID != nil {
		srv.chainID.path = "" // a dry run reads agents but never posts to Base
	}
	if to := config.Get("BASE_PAY_TO", ""); to != "" {
		bctx, bcancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer bcancel()
		bp, err := x402.NewEVMPaywall(bctx, x402.NewFacilitator(config.Get("BASE_FACILITATOR_URL", "https://facilitator.payai.network")), "eip155:8453", usdcBase, "USD Coin", "2")
		if err != nil {
			slog.Warn("USDC on Base disabled", "err", err)
		} else {
			bp.OnSettled = srv.bookFee
			srv.basePay, srv.scoreUSDC = bp, config.Int("SCORE_FEE_USDC", 10_000) // $0.01
			for _, a := range []string{to, config.Get("BASE_AGENT_ADDRESS", "")} {
				if a != "" {
					own[strings.ToLower(a)] = true
				}
			}
		}
	}
	return srv, nil
}

func (s *server) handleShop(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		q = "A mechanical keyboard for coding under $120"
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
	p, err := s.agent.ShopWith(ctx, q, excluded, r.URL.Query().Get("mine"), send)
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

// handleMarket lists the products the store has for a request, so a visitor
// can write a source about them before buying.
func (s *server) handleMarket(w http.ResponseWriter, r *http.Request) {
	m, err := s.agent.Market(r.Context(), r.URL.Query().Get("q"))
	var no *agent.NotShoppable
	if errors.As(err, &no) {
		writeJSON(w, 422, map[string]string{"error": no.Reply})
		return
	}
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, m)
}

// handleScores is the headline of the latest scan plus the best and worst services.
func (s *server) handleScores(w http.ResponseWriter, _ *http.Request) {
	var agents []*score.Impact
	for _, im := range s.agent.Credit() {
		agents = append(agents, im)
	}
	sort.Slice(agents, func(i, j int) bool { return agents[i].Score > agents[j].Score })
	var proof json.RawMessage
	if b, err := os.ReadFile(s.scores.Path + ".proof"); err == nil && json.Valid(b) {
		proof = b
	}
	reg, samples, regProof := s.registry.get()
	writeJSON(w, 200, map[string]any{"summary": s.scores.Summary(), "worst": s.scores.Worst(12), "best": s.scores.Best(12), "feeTinybar": s.scoreFee, "agents": agents, "proof": proof, "reports": s.scores.Feedback.Recent(8), "monitor": s.scores.LastRun(),
		"registry": map[string]any{"summary": reg, "examples": samples, "proof": regProof}})
}

// handleScore checks one service by URL (calling it live when the scan did
// not), or searches the scan by name.
func (s *server) handleScore(w http.ResponseWriter, r *http.Request) {
	if u := r.URL.Query().Get("url"); u != "" {
		if !s.limits.allow("score:"+clientIP(r), 60) {
			writeJSON(w, 429, map[string]string{"error": "too many checks from this address; wait a minute"})
			return
		}
		rep, err := s.scores.Check(r.Context(), u)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, rep)
		return
	}
	writeJSON(w, 200, map[string]any{"results": s.scores.Search(r.URL.Query().Get("q"), 20)})
}

// handlePaidScore is the agent-facing check, paid over x402.
func (s *server) handlePaidScore(w http.ResponseWriter, r *http.Request) {
	rep, err := s.scores.Check(r.Context(), r.URL.Query().Get("url"))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, rep) // the fee is booked by bookFee once payment settles
}

// handleReport takes an outcome report from an agent that paid a service.
// The report counts only if the transaction really paid that service, on
// a network the service quoted, in the last 30 days. Each payment can be
// reported once, and every accepted report is published to HCS.
func (s *server) handleReport(w http.ResponseWriter, r *http.Request) {
	if !s.limits.allow("report:"+clientIP(r), 10) {
		writeJSON(w, 429, map[string]string{"error": "too many reports from this address; wait a minute"})
		return
	}
	var in struct {
		Service string `json:"service"`
		Tx      string `json:"tx"`
		Network string `json:"network"`
		Result  string `json:"result"`
		Note    string `json:"note"`
		// Signature by the paying wallet over score.ReportMessage.
		Signature string `json:"signature"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&in); err != nil {
		writeJSON(w, 400, map[string]string{"error": "send JSON: {service, tx, result, signature, network?, note?}"})
		return
	}
	if _, ok := score.Results[in.Result]; !ok {
		writeJSON(w, 400, map[string]any{"error": "result must be one of delivered, failed, wrong, tricked", "results": score.Results})
		return
	}
	service, err := score.CleanURL(in.Service)
	if err != nil || strings.TrimSpace(in.Tx) == "" {
		writeJSON(w, 400, map[string]string{"error": "need the service URL and the transaction that paid it"})
		return
	}
	if s.scores.Feedback.Has(in.Tx) {
		writeJSON(w, 409, map[string]string{"error": "this payment was already reported"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	fb, rep, code, err := s.acceptReport(ctx, service, in.Tx, in.Network, in.Result, in.Note, in.Signature)
	if err != nil {
		out := map[string]string{"error": err.Error()}
		if code == 403 {
			out["sign"] = score.ReportMessage(service, in.Tx, in.Result)
			out["payer"] = fb.Payer
		}
		writeJSON(w, code, out)
		return
	}
	writeJSON(w, 201, map[string]any{"report": fb, "score": rep, "hcsUrl": s.chain.HashScanTopic(s.topic.String())})
}

// acceptReport verifies and records one outcome report. It returns the
// HTTP status to use when the report is refused.
func (s *server) acceptReport(ctx context.Context, service, tx, network, result, note, signature string) (score.Feedback, score.Report, int, error) {
	var fb score.Feedback
	if s.scores.Feedback.Has(tx) {
		return fb, score.Report{}, 409, errors.New("this payment was already reported")
	}
	accepts, err := s.scores.Accepts(ctx, service)
	if err != nil {
		return fb, score.Report{}, 422, err
	}
	var paid score.Payment
	var lastErr error
	tried := false
	for _, a := range accepts {
		if network != "" && score.Network(network) != score.Network(a.Network) {
			continue
		}
		if !s.verifier.Supports(a.Network) {
			continue
		}
		tried = true
		if paid, lastErr = s.verifier.Verify(ctx, a.Network, tx, a.PayTo, a.Asset); lastErr == nil {
			break
		}
	}
	if !tried {
		return fb, score.Report{}, 422, errors.New("payments on this service's networks cannot be checked yet (supported: Base, Polygon, Arbitrum, Optimism, Solana, Hedera)")
	}
	if lastErr != nil {
		return fb, score.Report{}, 422, errors.New("payment not verified: " + lastErr.Error())
	}
	fb.Payer = paid.Payer
	// Payments are public, so the report must be signed by the wallet that paid.
	if err := s.verifier.VerifySigner(ctx, paid.Network, paid.Payer, score.ReportMessage(service, tx, result), signature); err != nil {
		return fb, score.Report{}, 403, err
	}
	fb = score.Feedback{Time: time.Now().UTC(), Service: service, Network: paid.Network, Tx: strings.TrimSpace(tx), Payer: paid.Payer,
		Amount: paid.Amount, Paid: paid.Time.UTC(), Result: result, Note: clip(strings.TrimSpace(note), 280)}
	msg, _ := json.Marshal(map[string]any{"v": 1, "kind": "report", "service": fb.Service, "network": fb.Network, "tx": fb.Tx,
		"payer": fb.Payer, "amount": fb.Amount, "result": fb.Result})
	if _, seq, err := s.chain.Publish(s.topic, msg); err == nil {
		fb.HCSSeq = seq
	} else {
		slog.Warn("report not published to HCS", "err", err)
	}
	if err := s.scores.Feedback.Add(fb); err != nil {
		return fb, score.Report{}, 409, err
	}
	rep, _ := s.scores.Check(ctx, service)
	return fb, rep, 201, nil
}

// houseReports files our own agent's reports after a purchase, like any
// other agent would: delivered for each source it paid, tricked for one the
// guard caught. Sources are reported at their public URL.
func (s *server) houseReports(p *agent.Purchase) {
	base := strings.TrimRight(config.Get("PUBLIC_URL", ""), "/")
	if base == "" || s.chain.Dry || p == nil || p.Outcome == nil {
		return
	}
	for _, src := range p.Outcome.Sources {
		if src.ResearchTx == "" || src.ID == agent.VisitorID {
			continue
		}
		result := "delivered"
		if src.Verdict.Flagged {
			result = "tricked"
		}
		service := base + "/sources/" + src.ID
		sig := s.agent.Wallet.Key.Sign([]byte(score.ReportMessage(service, src.ResearchTx, result)))
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		_, _, _, err := s.acceptReport(ctx, service, src.ResearchTx, "", result, "filed by the Credits shopping agent", hex.EncodeToString(sig))
		cancel()
		if err != nil {
			slog.Warn("house report refused", "source", src.ID, "err", err)
		}
	}
}

// handleReports lists verified reports for one service, or the latest overall.
func (s *server) handleReports(w http.ResponseWriter, r *http.Request) {
	if u := r.URL.Query().Get("url"); u != "" {
		writeJSON(w, 200, map[string]any{"reports": s.scores.Feedback.For(u), "tally": s.scores.Feedback.Tally(u)})
		return
	}
	writeJSON(w, 200, map[string]any{"reports": s.scores.Feedback.Recent(20)})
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
		"USER_ID": "0.0.1003", "MERCHANT_ID": "0.0.1004", "VISITOR_SOURCE_ACCOUNT": "0.0.1005", "HCS_TOPIC": "0.0.2001",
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
