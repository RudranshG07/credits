// Package mcp serves the Credits score to AI agents over the Model Context
// Protocol, over HTTP (one JSON response per request) or stdio.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Backend answers the tools.
type Backend interface {
	Check(ctx context.Context, url string) (any, error)
	Search(ctx context.Context, query string, limit int) (any, error)
	Stats(ctx context.Context) (any, error)
}

// AgentChecker is an optional Backend extension: grade an ERC-8004 agent by id.
type AgentChecker interface {
	CheckAgent(ctx context.Context, id string) (any, error)
}

var agentTool = tool{"check_erc8004_agent", "Credit-check an ERC-8004 agent",
	"Credit-check an agent registered in the ERC-8004 Identity Registry on Base, by its agent id, before trusting or paying it. Reads its registration file, calls every endpoint it lists, and returns a grade from A to F with the reasons: is the registration readable, do the endpoints answer, does it really ask for x402 payments if it says it takes them, does anything hide instructions for AI agents.",
	obj(map[string]any{"agentId": map[string]any{"type": "string", "description": "The agent's id in the ERC-8004 Identity Registry on Base (0x8004A169FB4a3325136EB29fA0ceB6D2e539a432), e.g. \"1\""}}, "agentId"), readOnly}

// Server is an MCP server for one backend.
type Server struct {
	Backend Backend
	Version string
}

var versions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const instructions = "Credits is the credit score for paid AI agent services (x402). Before your agent pays an x402 service it has not used, call check_x402_service with the service URL. To check an ERC-8004 agent on Base by its id, call check_erc8004_agent. Grades: A and B are fine to pay; C is caution; D and F mean do not pay. The reasons say why: does not answer, cannot be paid, hides instructions for AI agents, listing farm, reports from agents that paid it."

type tool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations"`
}

func obj(props map[string]any, required ...string) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": required}
}

var readOnly = map[string]any{"readOnlyHint": true, "openWorldHint": true}

var tools = []tool{
	{"check_x402_service", "Credit-check an x402 service",
		"Credit-check a paid x402 AI agent service before paying it. Returns a grade from A to F, a score out of 100, and the reasons: whether it answers, whether it can actually be paid, whether its listing hides instructions for AI agents, whether its usage looks real, its uptime, and verified reports from agents that paid it. Services not in the latest directory scan are called live.",
		obj(map[string]any{"url": map[string]any{"type": "string", "description": "The service's full http(s) URL, as listed in an x402 directory or returned in a 402 response"}}, "url"), readOnly},
	{"search_x402_services", "Search scored x402 services",
		"Search the scored x402 directories (Coinbase Bazaar and PayAI, about 108,000 services) by name, URL or description. Results are ordered by how many different agents paid them in the last 30 days, with each one's grade.",
		obj(map[string]any{
			"query": map[string]any{"type": "string", "description": "Words to look for, such as weather, web search or a domain"},
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "default": 8},
		}, "query"), readOnly},
	{"x402_directory_stats", "x402 directory health",
		"Headline results of the latest scan of the x402 directories: how many services were checked, how many do not answer or cannot be paid, how many hide instructions for AI agents, and the wallets flooding the directory with listings.",
		obj(map[string]any{}), readOnly},
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Handle answers one JSON-RPC message, or a batch. It returns nil for
// notifications, which get no reply.
func (s *Server) Handle(ctx context.Context, raw []byte) []byte {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) > 0 && raw[0] == '[' {
		var batch []json.RawMessage
		if json.Unmarshal(raw, &batch) != nil {
			return reply(nil, nil, &rpcError{-32700, "parse error"})
		}
		var out []json.RawMessage
		for _, m := range batch {
			if r := s.Handle(ctx, m); r != nil {
				out = append(out, r)
			}
		}
		if len(out) == 0 {
			return nil
		}
		b, _ := json.Marshal(out)
		return b
	}
	var req request
	if err := json.Unmarshal(raw, &req); err != nil {
		return reply(nil, nil, &rpcError{-32700, "parse error"})
	}
	if len(req.ID) == 0 {
		return nil // notification
	}
	res, rerr := s.call(ctx, req)
	return reply(req.ID, res, rerr)
}

func reply(id json.RawMessage, result any, e *rpcError) []byte {
	if id == nil {
		id = json.RawMessage("null")
	}
	m := map[string]any{"jsonrpc": "2.0", "id": id}
	if e != nil {
		m["error"] = e
	} else {
		m["result"] = result
	}
	b, _ := json.Marshal(m)
	return b
}

func (s *Server) call(ctx context.Context, req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := versions[0]
		for _, x := range versions {
			if x == p.ProtocolVersion {
				v = x
			}
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "credits", "title": "Credits: the credit score for AI agents", "version": s.Version},
			"instructions":    instructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		list := tools
		if _, ok := s.Backend.(AgentChecker); ok {
			list = append(append([]tool{}, tools...), agentTool)
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, &rpcError{-32602, "invalid params"}
		}
		out, err := s.tool(ctx, p.Name, p.Arguments)
		if err != nil {
			if _, unknown := err.(unknownTool); unknown {
				return nil, &rpcError{-32602, err.Error()}
			}
			return map[string]any{"content": []map[string]any{{"type": "text", "text": err.Error()}}, "isError": true}, nil
		}
		b, _ := json.MarshalIndent(out, "", " ")
		return map[string]any{"content": []map[string]any{{"type": "text", "text": string(b)}}, "structuredContent": wrap(out)}, nil
	}
	return nil, &rpcError{-32601, "method not found: " + req.Method}
}

// wrap makes sure structured content is a JSON object.
func wrap(v any) any {
	b, _ := json.Marshal(v)
	if len(b) > 0 && b[0] == '{' {
		return v
	}
	return map[string]any{"results": v}
}

type unknownTool string

func (u unknownTool) Error() string { return "unknown tool: " + string(u) }

func (s *Server) tool(ctx context.Context, name string, args json.RawMessage) (any, error) {
	var a struct {
		URL     string          `json:"url"`
		Query   string          `json:"query"`
		Limit   int             `json:"limit"`
		AgentID json.RawMessage `json:"agentId"`
	}
	_ = json.Unmarshal(args, &a)
	switch name {
	case "check_x402_service":
		if strings.TrimSpace(a.URL) == "" {
			return nil, fmt.Errorf("pass the service URL in url")
		}
		return s.Backend.Check(ctx, a.URL)
	case "search_x402_services":
		if a.Limit <= 0 || a.Limit > 20 {
			a.Limit = 8
		}
		return s.Backend.Search(ctx, a.Query, a.Limit)
	case "x402_directory_stats":
		return s.Backend.Stats(ctx)
	case agentTool.Name:
		ac, ok := s.Backend.(AgentChecker)
		if !ok {
			break
		}
		id := strings.Trim(strings.TrimSpace(string(a.AgentID)), `"`)
		if id == "" || strings.Trim(id, "0123456789") != "" {
			return nil, fmt.Errorf("pass the agent's numeric id in agentId")
		}
		return ac.CheckAgent(ctx, id)
	}
	return nil, unknownTool(name)
}

// ServeHTTP is the Streamable HTTP transport, answering each POST with JSON.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "this MCP endpoint takes JSON-RPC over POST", http.StatusMethodNotAllowed)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	out := s.Handle(r.Context(), raw)
	if out == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(out)
}

// ServeStdio reads one JSON-RPC message per line and writes replies.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		if len(strings.TrimSpace(sc.Text())) == 0 {
			continue
		}
		if r := s.Handle(ctx, sc.Bytes()); r != nil {
			if _, err := out.Write(append(r, '\n')); err != nil {
				return err
			}
		}
	}
	return sc.Err()
}
