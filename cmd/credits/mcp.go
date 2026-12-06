package main

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"net/url"

	"github.com/RudranshG07/some/internal/mcp"
	"github.com/RudranshG07/some/internal/score"
)

// scoreBackend answers MCP tools from the server's own score store.
type scoreBackend struct{ s *server }

// brief is a search result without the long description.
type brief struct {
	Resource string   `json:"resource"`
	Service  string   `json:"service,omitempty"`
	Grade    string   `json:"grade"`
	Score    int      `json:"score"`
	Payers30 int      `json:"payers30"`
	Flags    []string `json:"flags"`
	Report   string   `json:"report"` // credit report page
}

func reportPage(resource string) string { return publicURL() + "/s?url=" + url.QueryEscape(resource) }

func (b scoreBackend) Check(ctx context.Context, u string) (any, error) {
	r, err := b.s.scores.Check(ctx, u)
	if err != nil {
		return nil, err
	}
	return struct {
		score.Report
		ReportPage string `json:"reportPage"`
	}{r, reportPage(r.Resource)}, nil
}

func (b scoreBackend) Search(_ context.Context, q string, n int) (any, error) {
	var out []brief
	for _, r := range b.s.scores.Search(q, n) {
		out = append(out, brief{r.Resource, r.Service, r.Grade, r.Score, r.Payers30, r.Flags, reportPage(r.Resource)})
	}
	return out, nil
}

func (b scoreBackend) Stats(context.Context) (any, error) {
	sum := b.s.scores.Summary()
	if len(sum.Farms) > 5 {
		sum.Farms = sum.Farms[:5]
	}
	return map[string]any{"summary": sum, "monitor": b.s.scores.LastRun()}, nil
}

func (b scoreBackend) CheckAgent(ctx context.Context, id string) (any, error) {
	if b.s.chainID == nil {
		return nil, fmt.Errorf("ERC-8004 checks are not set up on this server")
	}
	n, ok := new(big.Int).SetString(id, 10)
	if !ok {
		return nil, fmt.Errorf("bad agent id %q", id)
	}
	a, err := b.s.gradeAgent(ctx, n)
	if err != nil {
		return nil, err
	}
	b.s.chainID.maybePost(n, a)
	a.OnChain = b.s.chainID.lastPost(a.AgentID)
	return struct {
		agentReport
		ReportPage string `json:"reportPage"`
	}{a, agentPage(id)}, nil
}

var (
	_ mcp.Backend      = scoreBackend{}
	_ mcp.AgentChecker = scoreBackend{}
)

// mcpHandler serves MCP over HTTP, limited per caller.
func (s *server) mcpHandler() http.Handler {
	m := &mcp.Server{Backend: scoreBackend{s}, Version: "1.0"}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.limits.allow("mcp:"+clientIP(r), 60) {
			http.Error(w, `{"error":"too many requests; wait a minute"}`, http.StatusTooManyRequests)
			return
		}
		m.ServeHTTP(w, r)
	})
}
