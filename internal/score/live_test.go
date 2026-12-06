package score

import (
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestPublicIP(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.0.0.5", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::1"} {
		if PublicIP(net.ParseIP(ip)) {
			t.Errorf("%s must not be reachable from a live check", ip)
		}
	}
	if !PublicIP(net.ParseIP("8.8.8.8")) {
		t.Error("8.8.8.8 is public")
	}
}

func TestSafeTransportRefusesLocal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(402) }))
	defer srv.Close()
	s := &Store{Path: filepath.Join(t.TempDir(), "none.json"), Prober: NewLiveProber()}
	if _, err := s.Check(context.Background(), srv.URL+"/admin"); err != ErrPrivate {
		t.Errorf("local address must be refused: %v", err)
	}
	if _, err := s.Check(context.Background(), "file:///etc/passwd"); err != ErrBadURL {
		t.Errorf("non-http URL: %v", err)
	}
}

func TestCheckUnlisted(t *testing.T) {
	quote := base64.StdEncoding.EncodeToString([]byte(`{"x402Version":2,"resource":{"description":"Tide tables"},"accepts":[{"network":"eip155:8453","payTo":"0xabc","asset":"0xusdc"}]}`))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("PAYMENT-REQUIRED", quote)
		w.WriteHeader(http.StatusPaymentRequired)
	}))
	defer srv.Close()
	p := NewLiveProber()
	p.Client = &http.Client{Timeout: 5 * time.Second} // the test server is on localhost
	s := &Store{Path: filepath.Join(t.TempDir(), "none.json"), Prober: p}
	r, err := s.Check(context.Background(), srv.URL+"/tides")
	if err != nil || !r.Probe.Payable || r.PayTo != "0xabc" || r.Grade != "B" || !has(r, "not in any x402 directory") {
		t.Errorf("unlisted service: %+v %v", r, err)
	}
	acc, err := s.Accepts(context.Background(), srv.URL+"/tides")
	if err != nil || len(acc) != 1 || acc[0].Asset != "0xusdc" {
		t.Errorf("accepts: %+v %v", acc, err)
	}
}

func TestFeedback(t *testing.T) {
	f := &FeedbackLog{Path: filepath.Join(t.TempDir(), "reports.jsonl")}
	svc := "https://a.example/x"
	add := func(tx, payer, res string) error {
		return f.Add(Feedback{Service: svc, Tx: tx, Payer: payer, Result: res})
	}
	if err := add("0x1", "0xp1", "delivered"); err != nil {
		t.Fatal(err)
	}
	if add("0X1", "0xp9", "tricked") == nil {
		t.Error("one payment, one report")
	}
	_ = add("0x2", "0xp1", "failed") // same payer: latest report counts
	_ = add("0x3", "0xp2", "tricked")
	tl := (&FeedbackLog{Path: f.Path}).Tally(svc) // reload from disk
	if tl.Payers != 2 || tl.Failed != 1 || tl.Tricked != 1 || tl.Delivered != 0 {
		t.Errorf("tally: %+v", tl)
	}
	r := ApplyTally(Report{Score: 100, Grade: "A"}, tl)
	if r.Score != 45 || r.Grade != "D" || len(r.Flags) != 2 {
		t.Errorf("applied: %d %s %v", r.Score, r.Grade, r.Flags)
	}
	up := ApplyTally(Report{Score: 80, Grade: "B"}, Tally{Delivered: 4, Payers: 4})
	if up.Score != 95 || up.Grade != "A" {
		t.Errorf("delivered reports should lift a score, capped: %d", up.Score)
	}
}
