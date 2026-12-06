// Command credits-mcp is the Credits MCP server over stdio, for MCP clients
// that run local servers. It asks the public Credits API, so it needs no
// keys. Clients that support remote servers can use
// https://creditspay.duckdns.org/mcp directly instead.
//
//	go install github.com/RudranshG07/some/cmd/credits-mcp@latest
//	claude mcp add credits -- credits-mcp
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/RudranshG07/some/internal/mcp"
)

type api struct {
	base string
	hc   *http.Client
}

func (a api) get(ctx context.Context, path string) (any, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.base+path, nil)
	resp, err := a.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("credits answered %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		if m, ok := v.(map[string]any); ok && m["error"] != nil {
			return nil, fmt.Errorf("%v", m["error"])
		}
		return nil, fmt.Errorf("credits answered %d", resp.StatusCode)
	}
	return v, nil
}

func (a api) Check(ctx context.Context, u string) (any, error) {
	return a.get(ctx, "/api/score?url="+url.QueryEscape(u))
}

func (a api) Search(ctx context.Context, q string, n int) (any, error) {
	v, err := a.get(ctx, "/api/score?q="+url.QueryEscape(q))
	if err != nil {
		return nil, err
	}
	if m, ok := v.(map[string]any); ok {
		if rs, ok := m["results"].([]any); ok && len(rs) > n {
			m["results"] = rs[:n]
		}
	}
	return v, nil
}

func (a api) Stats(ctx context.Context) (any, error) {
	v, err := a.get(ctx, "/api/scores")
	if err != nil {
		return nil, err
	}
	if m, ok := v.(map[string]any); ok {
		return map[string]any{"summary": m["summary"], "monitor": m["monitor"]}, nil
	}
	return v, nil
}

func main() {
	base := flag.String("base", "https://creditspay.duckdns.org", "Credits server")
	flag.Parse()
	log.SetOutput(os.Stderr) // stdout carries the protocol
	s := &mcp.Server{Backend: api{*base, &http.Client{Timeout: 30 * time.Second}}, Version: "1.0"}
	if err := s.ServeStdio(context.Background(), os.Stdin, os.Stdout); err != nil {
		log.Fatal(err)
	}
}
