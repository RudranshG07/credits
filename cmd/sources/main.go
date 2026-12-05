// Command sources runs the demo storefront and the house research agents,
// each paid per call over x402 on Hedera: LabBench, PriceTrail, ReviewDigest,
// DealPulse, and TopPicks Daily (the dishonest one, for the cheat-guard demo).
//
//	GET /market?q=... free storefront: three products that fit the request
//	GET /{id}?q=...   paid research about those products (402 until paid)
//	GET /             free directory of sources and prices
package main

import (
	"context"
	"log"
	"log/slog"
	"net/http"
	"time"

	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/llm"
	"github.com/RudranshG07/some/internal/market"
	"github.com/RudranshG07/some/internal/sources"
	"github.com/RudranshG07/some/internal/x402"
)

func main() {
	config.LoadDotenv(".env", ".env.local")
	network := "hedera:" + config.Get("HEDERA_NETWORK", "testnet")
	price := config.Int("SOURCE_PRICE_TINYBAR", 2_000_000) // 0.02 HBAR
	addr := config.Get("SOURCES_ADDR", ":8402")
	fac := x402.NewFacilitator(config.Get("FACILITATOR_URL", "https://api.testnet.blocky402.com"))

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	pw, err := x402.NewPaywall(ctx, fac, network, x402.AssetHBAR)
	cancel()
	if err != nil {
		log.Fatalf("facilitator: %v", err)
	}
	slog.Info("facilitator ready", "url", fac.URL, "feePayer", pw.FeePayer)

	model, err := llm.FromEnv(config.Get)
	if err != nil {
		log.Fatal(err)
	}
	h, dir := sources.Handler(pw, price, func(id string) string {
		v := config.Get(sources.AccountEnv(id), "")
		if v == "" {
			slog.Warn("no account for source; skipping", "id", id, "env", sources.AccountEnv(id))
		}
		return v
	}, &market.Maker{LLM: model})
	srv := &http.Server{Addr: addr, Handler: logRequests(h), ReadHeaderTimeout: 10 * time.Second}
	slog.Info("sources listening", "addr", addr, "count", len(dir))
	log.Fatal(srv.ListenAndServe())
}

func logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		h.ServeHTTP(w, r)
		slog.Info("req", "method", r.Method, "path", r.URL.Path, "paid", r.Header.Get(x402.HeaderSignature) != "", "dur", time.Since(start).Round(time.Millisecond))
	})
}
