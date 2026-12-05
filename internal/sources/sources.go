// Package sources serves the demo storefront and the house research agents,
// each behind an x402 paywall that pays its own Hedera account. Products and
// research are built per request, so the agent can shop for anything.
package sources

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/RudranshG07/some/internal/market"
	"github.com/RudranshG07/some/internal/x402"
)

type Entry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Title   string `json:"title"`
	PayTo   string `json:"payTo"`
	Tinybar int64  `json:"priceTinybar"`
	Path    string `json:"path"`
}

// AccountEnv is the env var holding a source's payout account.
func AccountEnv(id string) string { return "SOURCE_" + strings.ToUpper(id) + "_ACCOUNT" }

// Handler serves GET /market?q= (the free storefront), GET /{id}?q= (paid
// research) for every source with an account, and a free directory at GET /.
func Handler(pw *x402.Paywall, price int64, accountFor func(id string) string, mk *market.Maker) (http.Handler, []Entry) {
	var dir []Entry
	mux := http.NewServeMux()
	mux.HandleFunc("GET /market", func(w http.ResponseWriter, r *http.Request) {
		m, err := mk.For(r.Context(), r.URL.Query().Get("q"))
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, m)
	})
	for _, s := range market.Sources {
		id, name, title := s.ID, s.Name, s.Title
		payTo := accountFor(id)
		if payTo == "" {
			continue
		}
		offer := func(*http.Request) x402.Offer {
			return x402.Offer{Amount: price, PayTo: payTo, Description: title, ServiceName: name}
		}
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m, err := mk.For(r.Context(), r.URL.Query().Get("q"))
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
				return
			}
			if !m.Shoppable {
				writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": m.Reply})
				return
			}
			writeJSON(w, 200, m.Docs[id])
		})
		mux.Handle("GET /"+id, pw.Protect(offer, h))
		dir = append(dir, Entry{id, name, title, payTo, price, "/" + id})
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"network": pw.Network, "facilitator": pw.Facilitator.URL, "sources": dir})
	})
	return x402.CORS(mux), dir
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
