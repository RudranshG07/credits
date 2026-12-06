.PHONY: test setup sources credits dev dry audit public

test:            ## run all tests
	go test ./...

setup:           ## create testnet accounts + HCS topic into .env.local
	go run ./cmd/setup

sources:         ## house research agents (x402) on :8402
	go run ./cmd/sources

credits:         ## Credits server + UI on :8080
	go run ./cmd/credits

dev:             ## sources and Credits together
	trap 'kill 0' EXIT; go run ./cmd/sources & go run ./cmd/credits

dry:             ## UI with simulated chain, facilitator and model
	go run ./cmd/credits --dry-run

audit:           ## verify every HCS receipt against the ledger
	go run ./cmd/audit

public:          ## temporary public URL for other teams' agents (no account needed)
	cloudflared tunnel --url http://localhost:8080
