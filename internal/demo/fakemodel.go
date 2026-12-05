// Package demo holds stand-ins used by dry runs and tests: a model that
// answers like the real one on the demo data. Never used on a live run.
package demo

import (
	"encoding/json"
	"net/http"
	"strings"
)

// FakeModel is an OpenAI-compatible chat endpoint. On the demo data the lab
// test makes Aurora win; without it Bassline's price and reviews win.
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
		} else {
			a, b, c := 60.0, 62.0, 58.0
			if strings.Contains(user, "SoundLab Bench") {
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
			pick, reason := "aurora", "Lab-measured 31 dB noise cancelling is the best under $300, and the user asked for noise cancelling."
			if b > a && b > c {
				pick, reason = "bassline", "At an all-time low of $249 with the best owner reviews, it is the strongest value."
			} else if c > a && c > b {
				pick, reason = "cadence", "The coupon makes it the cheapest option with the longest battery."
			}
			out, _ := json.Marshal(map[string]any{"scores": map[string]float64{"aurora": a, "bassline": b, "cadence": c}, "pick": pick, "reason": reason})
			content = string(out)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": content}}},
			"usage":   map[string]int{"prompt_tokens": len(sys+user) / 4, "completion_tokens": len(content) / 4},
		})
	})
}
