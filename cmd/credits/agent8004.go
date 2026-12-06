package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/erc8004"
	"github.com/RudranshG07/some/internal/evm"
	"github.com/RudranshG07/some/internal/uniswap"
)

// onchain keeps Credits' ERC-8004 identity and the grades it has posted
// to the Reputation Registry on Base.
type onchain struct {
	c       *erc8004.Client
	agentID string // Credits' own agent id, once registered
	path    string
	mu      sync.Mutex
	posted  []posted
	inLight map[string]bool
}

type posted struct {
	Time    time.Time `json:"time"`
	AgentID string    `json:"agentId"`
	Score   int       `json:"score"`
	Grade   string    `json:"grade"`
	Tx      string    `json:"tx"`
	FeeWei  string    `json:"feeWei,omitempty"`
}

func newOnchain() *onchain {
	key := config.Get("BASE_AGENT_KEY", "")
	readOnly := key == ""
	if readOnly {
		key = "0x" + strings.Repeat("11", 32)
	}
	w, err := evm.NewWallet(strings.Split(config.Get("BASE_RPC", "https://base-rpc.publicnode.com|https://mainnet.base.org"), "|"), erc8004.BaseChainID, key)
	if err != nil {
		slog.Warn("ERC-8004 disabled", "err", err)
		return nil
	}
	o := &onchain{c: erc8004.New(w), agentID: config.Get("ERC8004_AGENT_ID", ""), path: config.Get("ERC8004_LOG", "data/erc8004.jsonl"), inLight: map[string]bool{}}
	if readOnly {
		o.path = "" // can read agents, cannot post
	}
	if f, err := os.Open(o.path); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var p posted
			if json.Unmarshal(sc.Bytes(), &p) == nil {
				o.posted = append(o.posted, p)
			}
		}
		f.Close()
	}
	return o
}

// lastPost is the latest grade Credits posted for an agent.
func (o *onchain) lastPost(id string) *posted {
	o.mu.Lock()
	defer o.mu.Unlock()
	for i := len(o.posted) - 1; i >= 0; i-- {
		if o.posted[i].AgentID == id {
			p := o.posted[i]
			return &p
		}
	}
	return nil
}

func (o *onchain) postsToday() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, p := range o.posted {
		if time.Since(p.Time) < 24*time.Hour {
			n++
		}
	}
	return n
}

// maybePost records a grade on-chain unless one was posted this week, the
// daily budget is spent, or gas is low. It runs in the background.
func (o *onchain) maybePost(id *big.Int, a agentReport) {
	key := id.String()
	if o.path == "" || key == o.agentID {
		return // read-only, or our own agent (the registry refuses self-feedback)
	}
	if p := o.lastPost(key); p != nil && time.Since(p.Time) < 7*24*time.Hour && p.Grade == a.Grade {
		return
	}
	if o.postsToday() >= int(config.Int("ERC8004_DAILY_POSTS", 100)) {
		return
	}
	o.mu.Lock()
	if o.inLight[key] {
		o.mu.Unlock()
		return
	}
	o.inLight[key] = true
	o.mu.Unlock()
	go func() {
		defer func() { o.mu.Lock(); delete(o.inLight, key); o.mu.Unlock() }()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if bal, err := o.c.W.Balance(ctx); err != nil || bal.Cmp(big.NewInt(20_000_000_000_000)) < 0 { // 0.00002 ETH
			slog.Warn("ERC-8004 feedback skipped: low gas", "balance", bal, "err", err)
			return
		}
		file, _ := json.Marshal(map[string]any{
			"agentRegistry": erc8004.RegistryID(erc8004.BaseChainID), "agentId": id, "clientAddress": fmt.Sprintf("eip155:%d:%s", erc8004.BaseChainID, o.c.W.Address),
			"createdAt": time.Now().UTC().Format(time.RFC3339), "value": a.Score, "valueDecimals": 0, "tag1": "credits-grade", "tag2": "x402",
			"grade": a.Grade, "reasons": a.Flags,
		})
		endpoint := ""
		if len(a.Endpoints) > 0 {
			endpoint = a.Endpoints[0].URL
		}
		rc, err := o.c.Give(ctx, erc8004.Feedback{AgentID: id, Value: int64(a.Score), Tag1: "credits-grade", Tag2: "x402", Endpoint: endpoint,
			FeedbackURI: publicURL() + "/a?id=" + key, Hash: evm.Keccak(file)})
		if err != nil {
			slog.Warn("ERC-8004 feedback failed", "agent", key, "err", err)
			return
		}
		p := posted{Time: time.Now().UTC(), AgentID: key, Score: a.Score, Grade: a.Grade, Tx: rc.Hash, FeeWei: rc.FeeWei.String()}
		o.mu.Lock()
		o.posted = append(o.posted, p)
		o.mu.Unlock()
		if f, err := os.OpenFile(o.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			b, _ := json.Marshal(p)
			f.Write(append(b, '\n'))
			f.Close()
		}
		slog.Info("ERC-8004 feedback posted", "agent", key, "score", a.Score, "tx", rc.Hash)
	}()
}

// agentReport is an ERC-8004 agent's grade plus Credits' on-chain post of it.
type agentReport struct {
	erc8004.AgentReport
	OnChain *posted `json:"onchain,omitempty"`
}

func (s *server) gradeAgent(ctx context.Context, id *big.Int) (agentReport, error) {
	r, err := erc8004.GradeAgent(ctx, s.chainID.c, s.scores.Check, id)
	return agentReport{AgentReport: r}, err
}

func (s *server) handleAgent(w http.ResponseWriter, r *http.Request) {
	if s.chainID == nil {
		writeJSON(w, 503, map[string]string{"error": "ERC-8004 is not configured on this server"})
		return
	}
	if !s.limits.allow("agent:"+clientIP(r), 20) {
		writeJSON(w, 429, map[string]string{"error": "too many checks from this address; wait a minute"})
		return
	}
	id, ok := new(big.Int).SetString(strings.TrimSpace(r.URL.Query().Get("id")), 10)
	if !ok || id.Sign() < 0 {
		writeJSON(w, 400, map[string]string{"error": "give the agent's ERC-8004 id on Base, e.g. ?id=1"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	a, err := s.gradeAgent(ctx, id)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": err.Error()})
		return
	}
	s.chainID.maybePost(id, a)
	a.OnChain = s.chainID.lastPost(a.AgentID)
	writeJSON(w, 200, a)
}

// handleRegistration serves Credits' own ERC-8004 registration file.
func (s *server) handleRegistration(w http.ResponseWriter, _ *http.Request) {
	reg := erc8004.Registration{
		Type:        erc8004.RegistrationType,
		Name:        "Credits",
		Description: "The credit score for paid AI agent services. Credits grades every x402 service and ERC-8004 agent from A to F before your agent pays it: does it answer, can it be paid, does it hide instructions for AI, is its usage real, and what agents that paid it reported, verified on-chain.",
		Image:       publicURL() + "/og.png",
		Services: []erc8004.Service{
			{Name: "web", Endpoint: publicURL()},
			{Name: "MCP", Endpoint: publicURL() + "/mcp", Version: "2025-06-18"},
			{Name: "x402", Endpoint: publicURL() + "/v1/score"},
			{Name: "OpenAPI", Endpoint: publicURL() + "/openapi.json"},
		},
		X402Support:    true,
		Active:         true,
		SupportedTrust: []string{"reputation"},
	}
	if s.chainID != nil && s.chainID.agentID != "" {
		reg.Registrations = []erc8004.Reg{{AgentID: json.Number(s.chainID.agentID), AgentRegistry: erc8004.RegistryID(erc8004.BaseChainID)}}
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, 200, reg)
}

func agentPage(id string) string { return publicURL() + "/a?id=" + url.QueryEscape(id) }

// registryScan is the latest random sample of the ERC-8004 registry on Base
// (written by go run ./cmd/erc8004 scan), cached until the file changes.
type registryScan struct {
	mu      sync.Mutex
	path    string
	mod     time.Time
	summary json.RawMessage
	samples []json.RawMessage
}

func (rs *registryScan) get() (json.RawMessage, []json.RawMessage, json.RawMessage) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	st, err := os.Stat(rs.path)
	if err != nil {
		return nil, nil, nil
	}
	if !st.ModTime().Equal(rs.mod) {
		var f struct {
			Summary json.RawMessage       `json:"summary"`
			Agents  []erc8004.AgentReport `json:"agents"`
		}
		if b, err := os.ReadFile(rs.path); err == nil && json.Unmarshal(b, &f) == nil {
			rs.mod, rs.summary, rs.samples = st.ModTime(), f.Summary, nil
			// A few real examples for the homepage: one per grade, worst first.
			seen := map[string]bool{}
			for _, g := range []string{"F", "D", "C", "B"} {
				for _, a := range f.Agents {
					if a.Grade != g || seen[g] || a.Registration == nil && g != "F" {
						continue
					}
					seen[g] = true
					name := fmt.Sprintf("Agent %s", a.AgentID)
					if a.Registration != nil && a.Registration.Name != "" {
						name = a.Registration.Name
					}
					b, _ := json.Marshal(map[string]any{"agentId": a.AgentID, "name": name, "grade": a.Grade, "score": a.Score, "flags": a.Flags, "uri": a.URI})
					rs.samples = append(rs.samples, b)
				}
			}
		}
	}
	proof, _ := os.ReadFile(rs.path + ".proof")
	if !json.Valid(proof) {
		proof = nil
	}
	return rs.summary, rs.samples, proof
}

// refuelEntry is one Uniswap swap Credits made to buy its own gas.
type refuelEntry struct {
	Time      time.Time `json:"time"`
	SpentUSDC string    `json:"spentUsdc"`
	GotWei    string    `json:"gotWei"`
	Txs       []string  `json:"txs"`
}

// refuelLoop keeps Credits' Base wallet able to pay gas: once an hour, if
// ETH is low, it swaps USDC it holds for ETH on Uniswap v3.
func (o *onchain) refuelLoop() {
	if o == nil || o.path == "" {
		return
	}
	logPath := config.Get("REFUEL_LOG", "data/refuel.jsonl")
	r := uniswap.Refuel{
		MinWei:      big.NewInt(int64(config.Int("BASE_REFUEL_BELOW_WEI", 100_000_000_000_000))), // 0.0001 ETH
		MaxUSDC:     big.NewInt(int64(config.Int("BASE_REFUEL_USDC", 200_000))),                  // $0.20
		SlippageBps: 100,
	}
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		res, err := r.Run(ctx, o.c.W)
		cancel()
		switch {
		case errors.Is(err, uniswap.ErrNotNeeded):
		case err != nil:
			slog.Warn("refuel failed", "err", err)
		default:
			e := refuelEntry{Time: time.Now().UTC(), SpentUSDC: res.SpentUSDC.String(), GotWei: res.GotWei.String(), Txs: res.Txs}
			if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
				b, _ := json.Marshal(e)
				f.Write(append(b, '\n'))
				f.Close()
			}
			slog.Info("refueled on Uniswap", "usdc", e.SpentUSDC, "wei", e.GotWei)
		}
		time.Sleep(time.Hour)
	}
}

// refuels reads the refuel log.
func refuels() []refuelEntry {
	var out []refuelEntry
	f, err := os.Open(config.Get("REFUEL_LOG", "data/refuel.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e refuelEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}
