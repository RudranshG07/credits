package main

import (
	"net/http"
)

// handleOpenAPI describes the public score API, so agent frameworks and
// API tools can import it.
func (s *server) handleOpenAPI(w http.ResponseWriter, _ *http.Request) {
	str := map[string]any{"type": "string"}
	urlParam := map[string]any{"name": "url", "in": "query", "required": true, "schema": str, "description": "The x402 service URL"}
	errResp := map[string]any{"description": "Error", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Error"}}}}
	scoreResp := map[string]any{"description": "The service's grade and the reasons", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Score"}}}}
	writeJSON(w, 200, map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       "Credits",
			"version":     "1.0.0",
			"description": "The credit score for paid AI agent services (x402). Check a service before your agent pays it, and report how a paid call went.",
		},
		"servers": []any{map[string]any{"url": publicURL()}},
		"paths": map[string]any{
			"/api/score": map[string]any{"get": map[string]any{
				"summary":     "Grade one service, or search by name",
				"description": "With url, returns the grade of one service; services that are not in the scan are called live. With q, searches the scan. Free, 60 a minute per address.",
				"parameters": []any{
					map[string]any{"name": "url", "in": "query", "schema": str, "description": "The x402 service URL"},
					map[string]any{"name": "q", "in": "query", "schema": str, "description": "Search by name, URL or description"},
				},
				"responses": map[string]any{"200": scoreResp, "400": errResp, "429": errResp},
			}},
			"/v1/score": map[string]any{"get": map[string]any{
				"summary":     "Grade one service, paid per call over x402",
				"description": "The same as /api/score?url=, paid with x402 v2 (exact scheme): $0.01 USDC on Base (eip155:8453) or 0.01 HBAR on Hedera. Without payment it answers 402 with both payment options.",
				"parameters":  []any{urlParam},
				"responses":   map[string]any{"200": scoreResp, "402": map[string]any{"description": "Payment required (x402)"}},
			}},
			"/api/agent": map[string]any{"get": map[string]any{
				"summary":     "Grade an ERC-8004 agent on Base",
				"description": "Reads the agent's registration file from the ERC-8004 Identity Registry on Base, calls every endpoint it lists, and grades it from A to F with reasons. Free, 20 a minute per address.",
				"parameters":  []any{map[string]any{"name": "id", "in": "query", "required": true, "schema": str, "description": "The agent id in the Identity Registry, e.g. 1"}},
				"responses":   map[string]any{"200": map[string]any{"description": "Agent grade, registration, endpoints and Credits' on-chain post"}, "400": errResp, "404": errResp, "429": errResp},
			}},
			"/api/service": map[string]any{"get": map[string]any{
				"summary":    "Everything known about one service: grade, verified reports, disputes, badge",
				"parameters": []any{urlParam},
				"responses":  map[string]any{"200": map[string]any{"description": "Service record"}, "400": errResp},
			}},
			"/v1/report": map[string]any{"post": map[string]any{
				"summary":     "Report how a paid call went",
				"description": "Counts only if the transaction paid that service, on a network and to an address it quoted, in the last 30 days, and the paying wallet signed the report text. A 403 response includes the exact text to sign.",
				"requestBody": map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{
					"type":     "object",
					"required": []string{"service", "tx", "result", "signature"},
					"properties": map[string]any{
						"service":   str,
						"tx":        map[string]any{"type": "string", "description": "Transaction hash (EVM), signature (Solana) or transaction id (Hedera)"},
						"network":   map[string]any{"type": "string", "description": "Optional, e.g. base, solana, hedera:testnet"},
						"result":    map[string]any{"type": "string", "enum": []string{"delivered", "failed", "wrong", "tricked"}},
						"signature": map[string]any{"type": "string", "description": "The paying wallet's signature over the report text (hex, base58 or base64)"},
						"note":      str,
					},
				}}}},
				"responses": map[string]any{"201": map[string]any{"description": "Report accepted and published to HCS"}, "403": errResp, "409": errResp, "422": errResp},
			}},
			"/api/reports": map[string]any{"get": map[string]any{
				"summary":    "Recent verified reports, or one service's reports",
				"parameters": []any{map[string]any{"name": "url", "in": "query", "schema": str}},
				"responses":  map[string]any{"200": map[string]any{"description": "Reports"}},
			}},
			"/api/dispute": map[string]any{"post": map[string]any{
				"summary":     "Ask for a grade to be looked at again",
				"description": "Calls the service again at once and records the dispute on the service's page and on HCS. Contact details are never published.",
				"requestBody": map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{
					"type": "object", "required": []string{"url", "reason"},
					"properties": map[string]any{"url": str, "reason": str, "contact": str},
				}}}},
				"responses": map[string]any{"201": map[string]any{"description": "Dispute recorded, with the new grade"}, "400": errResp, "429": errResp},
			}},
			"/badge": map[string]any{"get": map[string]any{
				"summary":    "SVG badge with the current grade",
				"parameters": []any{urlParam},
				"responses":  map[string]any{"200": map[string]any{"description": "SVG image", "content": map[string]any{"image/svg+xml": map[string]any{}}}},
			}},
			"/api/status": map[string]any{"get": map[string]any{
				"summary":   "Last scan, last monitor pass, report and dispute counts",
				"responses": map[string]any{"200": map[string]any{"description": "Status"}},
			}},
			"/mcp": map[string]any{"post": map[string]any{
				"summary":   "Model Context Protocol (Streamable HTTP, JSON responses)",
				"responses": map[string]any{"200": map[string]any{"description": "JSON-RPC response"}},
			}},
		},
		"components": map[string]any{"schemas": map[string]any{
			"Error": map[string]any{"type": "object", "properties": map[string]any{"error": str}},
			"Score": map[string]any{"type": "object", "properties": map[string]any{
				"resource": str, "service": str, "description": str,
				"grade":    map[string]any{"type": "string", "enum": []string{"A", "B", "C", "D", "F"}},
				"score":    map[string]any{"type": "integer", "minimum": 0, "maximum": 100},
				"flags":    map[string]any{"type": "array", "items": str, "description": "The reasons behind the grade"},
				"priceUsd": map[string]any{"type": "number"},
				"networks": map[string]any{"type": "array", "items": str},
				"payers30": map[string]any{"type": "integer", "description": "Distinct payers in the last 30 days, from the directory"},
				"probe":    map[string]any{"type": "object", "description": "What Credits saw when it called the service without paying"},
				"reports":  map[string]any{"type": "object", "description": "Verified outcome reports, one per payer"},
				"uptime":   map[string]any{"type": "object", "description": "Recent monitor checks"},
				"checked":  str,
			}},
		}},
	})
}
