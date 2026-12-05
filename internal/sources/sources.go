// Package sources serves the house research agents, each behind an x402
// paywall that pays its own Hedera account.
package sources

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/RudranshG07/some/internal/catalog"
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

// Handler serves GET /{id} (paid) for every source with an account, and a
// free directory at GET /.
func Handler(pw *x402.Paywall, price int64, accountFor func(id string) string) (http.Handler, []Entry) {
	ids := make([]string, 0, len(catalog.Research))
	for id := range catalog.Research {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var dir []Entry
	mux := http.NewServeMux()
	for _, id := range ids {
		doc := catalog.Research[id]
		payTo := accountFor(id)
		if payTo == "" {
			continue
		}
		offer := func(*http.Request) x402.Offer {
			return x402.Offer{Amount: price, PayTo: payTo, Description: doc.Title, ServiceName: doc.Source}
		}
		h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(doc)
		})
		mux.Handle("GET /"+id, pw.Protect(offer, h))
		dir = append(dir, Entry{id, doc.Source, doc.Title, payTo, price, "/" + id})
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"network": pw.Network, "facilitator": pw.Facilitator.URL, "sources": dir})
	})
	return x402.CORS(mux), dir
}
