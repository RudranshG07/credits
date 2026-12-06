package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/score"
	"github.com/RudranshG07/some/internal/store"
	"github.com/RudranshG07/some/internal/x402"
)

func publicURL() string {
	return strings.TrimSuffix(config.Get("PUBLIC_URL", "https://creditspay.duckdns.org"), "/")
}

// handleService is everything the service page shows: the grade, the
// verified reports and the disputes.
func (s *server) handleService(w http.ResponseWriter, r *http.Request) {
	if !s.limits.allow("score:"+clientIP(r), 60) {
		writeJSON(w, 429, map[string]string{"error": "too many checks from this address; wait a minute"})
		return
	}
	rep, err := s.scores.Check(r.Context(), r.URL.Query().Get("url"))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	page := publicURL() + "/s?url=" + url.QueryEscape(rep.Resource)
	badge := publicURL() + "/badge?url=" + url.QueryEscape(rep.Resource)
	writeJSON(w, 200, map[string]any{
		"score":    rep,
		"accepts":  rep.Probe.Accepts,
		"reports":  s.scores.Feedback.For(rep.Resource),
		"disputes": s.disputes.For(rep.Resource),
		"page":     page,
		"badge":    badge,
		"markdown": fmt.Sprintf("[![Credits score](%s)](%s)", badge, page),
		"topicUrl": s.chain.HashScanTopic(s.topic.String()),
	})
}

// handleDispute takes a request to look at a grade again. The service is
// called again at once, and the dispute is published to HCS without the
// filer's contact details.
func (s *server) handleDispute(w http.ResponseWriter, r *http.Request) {
	if !s.limits.allow("dispute:"+clientIP(r), 3) {
		writeJSON(w, 429, map[string]string{"error": "too many disputes from this address; wait a minute"})
		return
	}
	var in struct {
		URL     string `json:"url"`
		Reason  string `json:"reason"`
		Contact string `json:"contact"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&in); err != nil {
		writeJSON(w, 400, map[string]string{"error": "send JSON: {url, reason, contact?}"})
		return
	}
	in.Reason, in.Contact = strings.TrimSpace(in.Reason), strings.TrimSpace(in.Contact)
	if n := utf8.RuneCountInString(in.Reason); n < 10 || n > 1000 {
		writeJSON(w, 400, map[string]string{"error": "explain what the grade gets wrong, in 10 to 1,000 characters"})
		return
	}
	if utf8.RuneCountInString(in.Contact) > 200 {
		writeJSON(w, 400, map[string]string{"error": "contact is too long"})
		return
	}
	before, err := s.scores.Check(r.Context(), in.URL)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	after, err := s.scores.Recheck(r.Context(), in.URL)
	if err != nil {
		if errors.Is(err, score.ErrPrivate) {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		after = before
	}
	d := score.Dispute{Time: time.Now().UTC(), Service: before.Resource, Reason: in.Reason, Contact: in.Contact,
		Before: fmt.Sprintf("%s %d", before.Grade, before.Score), After: fmt.Sprintf("%s %d", after.Grade, after.Score)}
	if after.Grade != before.Grade || after.Score != before.Score {
		d.Resolved = "regraded after a fresh check"
	}
	if err := s.disputes.Add(d); err != nil {
		writeJSON(w, 500, map[string]string{"error": "could not save the dispute; try again"})
		return
	}
	if !s.chain.Dry {
		msg, _ := json.Marshal(map[string]any{"v": 1, "kind": "dispute", "service": d.Service, "before": d.Before, "after": d.After})
		go func() { _, _, _ = s.chain.Publish(s.topic, msg) }()
	}
	writeJSON(w, 201, map[string]any{"dispute": d.Public(), "score": after})
}

// handleStatus is a small health summary for the status line.
func (s *server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	sum := s.scores.Summary()
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"upSince":  s.started.UTC().Format(time.RFC3339),
		"scan":     map[string]any{"finished": sum.Finished, "services": sum.Scanned, "probed": sum.Probed},
		"monitor":  s.scores.LastRun(),
		"reports":  s.scores.Feedback.Count(),
		"disputes": s.disputes.Count(),
		"network":  s.chain.Network,
		"topic":    s.topic.String(),
	})
}

const usdcBase = "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913"

// scoreChoices are the ways to pay for one score: USDC on Base first, as
// most x402 agents pay that way, then HBAR on Hedera.
func (s *server) scoreChoices() []x402.Choice {
	desc := "Credit check one paid AI agent service (x402) before paying it: grade A to F with the reasons, uptime and payment-verified reports"
	bazaar := map[string]any{"bazaar": map[string]any{
		"info": map[string]any{
			"input":  map[string]any{"type": "http", "method": "GET", "queryParams": map[string]any{"url": "https://api.exa.ai/search"}},
			"output": map[string]any{"type": "json", "example": map[string]any{"resource": "https://api.exa.ai/search", "grade": "A", "score": 100, "flags": []string{}, "payers30": 139}},
		},
		"schema": map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object",
			"properties": map[string]any{
				"input": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":        map[string]any{"type": "string", "const": "http"},
						"method":      map[string]any{"type": "string", "enum": []string{"GET"}},
						"queryParams": map[string]any{"type": "object", "properties": map[string]any{"url": map[string]any{"type": "string", "description": "URL of the x402 service to check"}}, "required": []string{"url"}},
					},
					"required":             []string{"type", "method"},
					"additionalProperties": false,
				},
				"output": map[string]any{"type": "object", "properties": map[string]any{"type": map[string]any{"type": "string"}, "example": map[string]any{"type": "object"}}, "required": []string{"type"}},
			},
			"required": []string{"input"},
		},
	}}
	var out []x402.Choice
	if s.basePay != nil {
		out = append(out, x402.Choice{Wall: s.basePay, Offer: func(*http.Request) x402.Offer {
			return x402.Offer{Amount: s.scoreUSDC, PayTo: config.Get("BASE_PAY_TO", ""), Description: desc, ServiceName: "Credits", Extensions: bazaar, ResourceURL: publicURL() + "/v1/score"}
		}})
	}
	out = append(out, x402.Choice{Wall: s.paywall, Offer: func(*http.Request) x402.Offer {
		return x402.Offer{Amount: s.scoreFee, PayTo: s.chain.Operator.ID.String(), Description: desc, ServiceName: "Credits", Extensions: bazaar, ResourceURL: publicURL() + "/v1/score"}
	}})
	return out
}

// bookFee records a settled API fee in the ledger, in the token it was paid in.
func (s *server) bookFee(r *http.Request, payer string, req x402.Requirements, sr x402.SettleResponse) {
	if r.URL.Path != "/v1/score" {
		return // /v1/attribute books its own fee with the purchase details
	}
	amt, _ := strconv.ParseInt(req.Amount, 10, 64)
	rec := store.Record{Kind: "api_fee", Payer: payer, Network: req.Network, Outside: !s.own[payer] && !s.own[strings.ToLower(payer)],
		Tx: sr.Transaction, Request: strings.TrimPrefix(r.URL.Path, "/v1/") + " " + r.URL.Query().Get("url")}
	if sr.Transaction == "" {
		rec.Tx = sr.TransactionID
	}
	if strings.HasPrefix(req.Network, "eip155:") {
		rec.FeeUSDC = amt
	} else {
		rec.FeeTinybar = amt
	}
	if err := s.store.Add(rec); err != nil {
		slog.Warn("could not book fee", "err", err)
	}
}
