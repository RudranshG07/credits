package main

import (
	"bufio"
	"context"
	"encoding/json"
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
	"github.com/RudranshG07/some/internal/score"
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

type endpointGrade struct {
	Name   string        `json:"name"`
	URL    string        `json:"url"`
	Report *score.Report `json:"report,omitempty"`
	Error  string        `json:"error,omitempty"`
}

type agentReport struct {
	AgentID      string                `json:"agentId"`
	Registry     string                `json:"registry"`
	Owner        string                `json:"owner"`
	URI          string                `json:"uri"`
	Registration *erc8004.Registration `json:"registration,omitempty"`
	Endpoints    []endpointGrade       `json:"endpoints"`
	Score        int                   `json:"score"`
	Grade        string                `json:"grade"`
	Flags        []string              `json:"flags"`
	OnChain      *posted               `json:"onchain,omitempty"`
}

// gradeAgent checks an ERC-8004 agent: is its registration readable, do
// its endpoints answer, and does it really take x402 payments if it says so.
func (s *server) gradeAgent(ctx context.Context, id *big.Int) (agentReport, error) {
	a := agentReport{AgentID: id.String(), Registry: erc8004.RegistryID(erc8004.BaseChainID)}
	owner, err := s.chainID.c.Owner(ctx, id)
	if err != nil {
		return a, fmt.Errorf("no ERC-8004 agent %s on Base", id)
	}
	a.Owner = owner
	a.URI, _ = s.chainID.c.AgentURI(ctx, id)
	sc := 100
	flag := func(pts int, why string) { sc -= pts; a.Flags = append(a.Flags, why) }
	reg, err := s.chainID.c.Fetch(ctx, a.URI)
	if err != nil {
		flag(100, "registration file: "+err.Error())
	} else {
		a.Registration = reg
		if reg.Type != erc8004.RegistrationType {
			flag(10, "registration file does not declare the ERC-8004 registration type")
		}
		if !reg.Active {
			a.Flags = append(a.Flags, "marked inactive by its owner")
		}
		seen := map[string]bool{}
		for _, sv := range reg.AllServices() {
			u := strings.TrimSpace(sv.Endpoint)
			if strings.EqualFold(sv.Name, "OASF") { // points at the OASF schema, not the agent
				continue
			}
			if (!strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://")) || seen[u] || len(a.Endpoints) >= 4 {
				continue
			}
			seen[u] = true
			eg := endpointGrade{Name: sv.Name, URL: u}
			if r, err := s.scores.Check(ctx, u); err != nil {
				eg.Error = err.Error()
			} else {
				eg.Report = &r
			}
			a.Endpoints = append(a.Endpoints, eg)
		}
		alive, payable, tricky := 0, 0, false
		for _, e := range a.Endpoints {
			if e.Report == nil {
				continue
			}
			if e.Report.Probe.Alive || score.Answered(e.Report.Listing, e.Report.Probe) {
				alive++
			}
			if e.Report.Probe.Payable {
				payable++
			}
			for _, f := range e.Report.Flags {
				if strings.HasPrefix(f, "hides instructions") {
					tricky = true
				}
			}
		}
		switch {
		case tricky:
			sc = 0
			a.Flags = append(a.Flags, "an endpoint hides instructions for AI agents")
		case len(a.Endpoints) == 0:
			flag(40, "lists no web endpoint to check")
		case alive == 0:
			flag(60, "none of its endpoints answer")
		case alive < len(a.Endpoints):
			flag(15, fmt.Sprintf("%d of %d endpoints do not answer", len(a.Endpoints)-alive, len(a.Endpoints)))
		}
		if reg.X402Support && payable == 0 && len(a.Endpoints) > 0 {
			flag(25, "says it takes x402 payments, but no endpoint asks for one")
		}
		if payable == 0 {
			sc = min(sc, 80) // an A needs a payment request we could see
		}
	}
	a.Score = max(0, min(100, sc))
	a.Grade = score.GradeOf(a.Score)
	return a, nil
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
