package credits

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGuard(t *testing.T) {
	scores := map[string]Score{
		"/good": {Grade: "A", Score: 100},
		"/bad":  {Grade: "F", Score: 0, Flags: []string{"hides instructions for AI agents"}},
	}
	var cr *httptest.Server
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
		io.WriteString(w, `{"accepts":[]}`)
	}))
	defer svc.Close()
	cr = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := r.URL.Query().Get("url")
		s := scores[u[len(svc.URL):]]
		s.Resource = u
		json.NewEncoder(w).Encode(s)
	}))
	defer cr.Close()

	c := New()
	c.Base = cr.URL
	hc := &http.Client{Transport: c.Guard(nil)}
	resp, err := hc.Get(svc.URL + "/good?q=1")
	if err != nil || resp.StatusCode != 402 {
		t.Fatalf("good service must reach the payment step: %v", err)
	}
	if _, err := hc.Get(svc.URL + "/bad"); !IsBlocked(err) {
		t.Fatalf("bad service must be blocked, got %v", err)
	}
	c.MinGrade = "F"
	if err := c.Allow(context.Background(), svc.URL+"/bad"); err != nil {
		t.Errorf("MinGrade F allows everything: %v", err)
	}
	if !Passes("B", "c") || Passes("D", "C") {
		t.Error("grade order")
	}
}
