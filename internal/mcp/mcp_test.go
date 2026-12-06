package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fake struct{}

func (fake) Check(_ context.Context, u string) (any, error) {
	if u == "bad" {
		return nil, errors.New("not a service URL")
	}
	return map[string]any{"resource": u, "grade": "F"}, nil
}
func (fake) Search(_ context.Context, q string, n int) (any, error) {
	return []map[string]any{{"resource": q, "grade": "A"}}, nil
}
func (fake) Stats(context.Context) (any, error) { return map[string]any{"scanned": 3}, nil }

func TestProtocol(t *testing.T) {
	s := &Server{Backend: fake{}, Version: "test"}
	srv := httptest.NewServer(s)
	defer srv.Close()
	post := func(body string) (int, map[string]any) {
		resp, err := http.Post(srv.URL, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}
	_, m := post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if m["result"].(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Errorf("version negotiation: %v", m)
	}
	if code, _ := post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != 202 {
		t.Errorf("notification: %d", code)
	}
	_, m = post(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if n := len(m["result"].(map[string]any)["tools"].([]any)); n != 3 {
		t.Errorf("tools: %d", n)
	}
	_, m = post(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"check_x402_service","arguments":{"url":"https://x"}}}`)
	if sc := m["result"].(map[string]any)["structuredContent"].(map[string]any); sc["grade"] != "F" {
		t.Errorf("check: %v", m)
	}
	_, m = post(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"check_x402_service","arguments":{"url":"bad"}}}`)
	if m["result"].(map[string]any)["isError"] != true {
		t.Errorf("tool errors are results with isError: %v", m)
	}
	_, m = post(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nope"}}`)
	if m["error"] == nil {
		t.Errorf("unknown tool is a protocol error: %v", m)
	}
	_, m = post(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"search_x402_services","arguments":{"query":"weather"}}}`)
	if _, ok := m["result"].(map[string]any)["structuredContent"].(map[string]any)["results"]; !ok {
		t.Errorf("arrays are wrapped in an object: %v", m)
	}
	var out strings.Builder
	s.ServeStdio(context.Background(), strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\n{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n"), &out)
	if strings.Count(out.String(), "\n") != 1 {
		t.Errorf("stdio: one reply for one request: %q", out.String())
	}
}

type fakeAgents struct{ fake }

func (fakeAgents) CheckAgent(_ context.Context, id string) (any, error) {
	return map[string]any{"agentId": id, "grade": "B"}, nil
}

func TestAgentTool(t *testing.T) {
	ask := func(s *Server, body string) string { return string(s.Handle(context.Background(), []byte(body))) }
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if strings.Contains(ask(&Server{Backend: fake{}}, list), "check_erc8004_agent") {
		t.Fatal("agent tool listed for a backend that cannot check agents")
	}
	s := &Server{Backend: fakeAgents{}}
	if !strings.Contains(ask(s, list), "check_erc8004_agent") {
		t.Fatal("agent tool missing")
	}
	for _, id := range []string{`"42"`, `42`} {
		out := ask(s, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"check_erc8004_agent","arguments":{"agentId":`+id+`}}}`)
		if !strings.Contains(out, `\"agentId\": \"42\"`) || strings.Contains(out, "isError") {
			t.Fatalf("id %s: %s", id, out)
		}
	}
	out := ask(s, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"check_erc8004_agent","arguments":{"agentId":"0xabc"}}}`)
	if !strings.Contains(out, `"isError":true`) {
		t.Fatalf("bad id accepted: %s", out)
	}
}
