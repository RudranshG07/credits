package score

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestMonitorDocksDownService(t *testing.T) {
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Write([]byte(`{"x402Version":1,"accepts":[{"payTo":"0xabc","network":"base"}]}`))
	}))
	defer srv.Close()
	// Hand-built scan file with one used service.
	l := Listing{Directory: "coinbase", Resource: srv.URL + "/api", Description: "Data", Method: "GET", Calls30: 90, Payers30: 40, PriceUSD: 0.01}
	rep := Grade(l, Probe{Status: 402, Alive: true, Payable: true}, Context{Now: time.Now()})
	path := filepath.Join(t.TempDir(), "scores.json")
	b, _ := json.Marshal(map[string]any{"summary": Summary{Scanned: 1}, "reports": []Report{rep}})
	os.WriteFile(path, b, 0o644)

	p := NewLiveProber()
	p.Client = &http.Client{Timeout: 3 * time.Second}
	s := &Store{Path: path, Prober: p}
	if r, _ := s.Lookup(l.Resource); r.Grade != "A" {
		t.Fatalf("starts healthy: %+v", r)
	}
	down.Store(true)
	for i := 0; i < 3; i++ {
		s.monitorOnce(context.Background(), 2)
	}
	r, _ := s.Lookup(l.Resource)
	if r.Uptime == nil || r.Uptime.Checks != 3 || r.Uptime.Up != 0 || r.Grade == "A" || !has(r, "down in 3 of the last 3 checks") {
		t.Errorf("after 3 failed checks: %s %d %v %+v", r.Grade, r.Score, r.Flags, r.Uptime)
	}
	s.saveUptime()
	s2 := &Store{Path: path}
	s2.loadUptime()
	if r2, _ := s2.Lookup(l.Resource); r2.Uptime == nil || r2.Uptime.Checks != 3 {
		t.Errorf("uptime must survive a restart: %+v", r2.Uptime)
	}
}
