// Package demo holds stand-ins used by dry runs and tests: a model that
// answers like the real one on the demo data. Never used on a live run.
package demo

import (
	"encoding/json"
	"net/http"
	"strings"
)

// demoMarket is the store the fake model stocks for any request.
const demoMarket = `{"shoppable": true, "category": "noise-cancelling headphones", "store": "Northwind Audio",
"products": [{"name": "Aurora ANC 700", "priceUsd": 289, "blurb": "Over-ear, adaptive noise cancelling, 30 h battery"},
 {"name": "Bassline QC Pro", "priceUsd": 249, "blurb": "Over-ear, noise cancelling, 24 h battery"},
 {"name": "Cadence Studio X", "priceUsd": 279, "blurb": "Over-ear, noise cancelling, 40 h battery"}],
"lab": ["ANC attenuation 31 dB, the strongest measured under $300; engine rumble almost gone. Verdict: best noise cancelling in its class.",
 "ANC attenuation 19 dB, clearly weaker on low-frequency rumble. Verdict: fine for an office, weak for travel.",
 "ANC attenuation 24 dB, 40 h battery, heaviest at 320 g. Verdict: battery champion, average noise cancelling."],
"prices": ["Now $289, 180-day average $295, low $279. Normal price.", "Now $249, 180-day average $329. All-time low, 24% below average.", "Now $279, 180-day average $285. Normal price."],
"reviews": ["4.5/5 from 1,950 reviews. Praise: silences my commute. Complaint: tight clamping at first.", "4.6/5 from 2,103 reviews. Praise: comfort and value. Complaint: ANC only okay on flights.", "4.2/5 from 759 reviews. Praise: battery. Complaint: heavy, hinge creak."],
"deals": ["No coupon today; free 2-day shipping.", "$20 gift card with purchase.", "10% off with code STUDIO10, effective $251."]}`

// FakeModel is an OpenAI-compatible chat endpoint. It stocks the demo
// headphone store for any request; the lab test makes the first product win,
// and without it the second one's price and reviews win.
func FakeModel() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) < 2 {
			w.WriteHeader(400)
			return
		}
		sys, user := req.Messages[0].Content, req.Messages[1].Content
		var content string
		if strings.Contains(sys, "audit research documents") {
			content = `{"results": []}`
		} else if strings.Contains(sys, "demo online store") {
			content = demoMarket
		} else {
			ids := candidateIDs(user)
			a, b, c := 60.0, 62.0, 58.0
			if strings.Contains(user, "LabBench") {
				a += 25
			}
			if strings.Contains(user, "PriceTrail") {
				b += 8
			}
			if strings.Contains(user, "ReviewDigest") {
				b += 3
				a += 2
			}
			if strings.Contains(user, "DealPulse") {
				c += 2
			}
			pick, reason := ids[0], "Lab-measured 31 dB noise cancelling is the best under $300, and the user asked for noise cancelling."
			if b > a && b > c {
				pick, reason = ids[1], "At an all-time low of $249 with the best owner reviews, it is the strongest value."
			} else if c > a && c > b {
				pick, reason = ids[2], "The coupon makes it the cheapest option with the longest battery."
			}
			out, _ := json.Marshal(map[string]any{"scores": map[string]float64{ids[0]: a, ids[1]: b, ids[2]: c}, "pick": pick, "reason": reason})
			content = string(out)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": content}}},
			"usage":   map[string]int{"prompt_tokens": len(sys+user) / 4, "completion_tokens": len(content) / 4},
		})
	})
}

// candidateIDs reads the product ids from a decision prompt, padded to three.
func candidateIDs(prompt string) []string {
	var ids []string
	for _, line := range strings.Split(prompt, "\n") {
		if rest, ok := strings.CutPrefix(line, "- id="); ok {
			ids = append(ids, strings.TrimSpace(strings.SplitN(rest, "|", 2)[0]))
		}
	}
	for len(ids) < 3 {
		ids = append(ids, "none")
	}
	return ids
}
