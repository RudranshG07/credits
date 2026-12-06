package main

import (
	"fmt"
	"html"
	"net/http"
)

var gradeColor = map[string]string{"A": "#1a7f37", "B": "#4c8f0a", "C": "#b08800", "D": "#c4511b", "F": "#d1242f"}

// handleBadge draws a small "credits | A 95" badge that a service can put
// in its README or docs, linking back to its score.
func (s *server) handleBadge(w http.ResponseWriter, r *http.Request) {
	right, color := "not scored", "#8c959f"
	if !s.limits.allow("badge:"+clientIP(r), 120) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	if rep, err := s.scores.Check(r.Context(), r.URL.Query().Get("url")); err == nil {
		right, color = fmt.Sprintf("%s %d", rep.Grade, rep.Score), gradeColor[rep.Grade]
	}
	const left = "credits score"
	lw, rw := 7*len(left)+12, 7*len(right)+12
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	fmt.Fprintf(w, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="20" role="img" aria-label="%s: %s">`+
		`<rect width="%d" height="20" fill="#24292f"/><rect x="%d" width="%d" height="20" fill="%s"/>`+
		`<g fill="#fff" font-family="Verdana,DejaVu Sans,sans-serif" font-size="11">`+
		`<text x="6" y="14">%s</text><text x="%d" y="14">%s</text></g></svg>`,
		lw+rw, left, html.EscapeString(right), lw, lw, rw, color, left, lw+6, html.EscapeString(right))
}
