package score

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Results an agent can report after paying a service, the way a lender
// reports to a credit bureau.
var Results = map[string]string{
	"delivered": "paid and got what was promised",
	"failed":    "paid and got nothing back, or an error",
	"wrong":     "paid and got wrong or useless data",
	"tricked":   "the answer tried to manipulate the agent",
}

// Feedback is one outcome report, tied to a verified payment.
type Feedback struct {
	Time    time.Time `json:"time"`
	Service string    `json:"service"`
	Network string    `json:"network"`
	Tx      string    `json:"tx"`
	Payer   string    `json:"payer"`
	Amount  string    `json:"amount"`
	Paid    time.Time `json:"paid"`
	Result  string    `json:"result"`
	Note    string    `json:"note,omitempty"`
	HCSSeq  uint64    `json:"hcsSeq,omitempty"`
}

// Tally counts a service's reports. Each payer counts once, by its latest report.
type Tally struct {
	Delivered int `json:"delivered"`
	Failed    int `json:"failed"`
	Wrong     int `json:"wrong"`
	Tricked   int `json:"tricked"`
	Payers    int `json:"payers"`
}

// FeedbackLog keeps reports in a JSON-lines file.
type FeedbackLog struct {
	Path string

	mu     sync.Mutex
	loaded bool
	byTx   map[string]bool
	bySvc  map[string][]Feedback
	recent []Feedback
}

func (f *FeedbackLog) load() {
	if f.loaded {
		return
	}
	f.loaded = true
	f.byTx, f.bySvc = map[string]bool{}, map[string][]Feedback{}
	file, err := os.Open(f.Path)
	if err != nil {
		return
	}
	defer file.Close()
	sc := bufio.NewScanner(file)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var fb Feedback
		if json.Unmarshal(sc.Bytes(), &fb) == nil {
			f.index(fb)
		}
	}
}

func (f *FeedbackLog) index(fb Feedback) {
	f.byTx[txKey(fb.Tx)] = true
	k := key(fb.Service)
	f.bySvc[k] = append(f.bySvc[k], fb)
	f.recent = append(f.recent, fb)
	if len(f.recent) > 200 {
		f.recent = f.recent[len(f.recent)-200:]
	}
}

func txKey(tx string) string { return strings.ToLower(strings.TrimSpace(tx)) }

// Has reports whether a payment was already used for a report.
func (f *FeedbackLog) Has(tx string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.load()
	return f.byTx[txKey(tx)]
}

// Add stores a report; one report per payment.
func (f *FeedbackLog) Add(fb Feedback) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.load()
	if f.byTx[txKey(fb.Tx)] {
		return fmt.Errorf("this payment was already reported")
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(f.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	b, _ := json.Marshal(fb)
	if _, err := file.Write(append(b, '\n')); err != nil {
		return err
	}
	f.index(fb)
	return nil
}

// For returns a service's reports, newest first.
func (f *FeedbackLog) For(service string) []Feedback {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.load()
	src := f.bySvc[key(service)]
	out := make([]Feedback, len(src))
	for i := range src {
		out[i] = src[len(src)-1-i]
	}
	return out
}

// Recent returns the latest reports across all services, newest first.
func (f *FeedbackLog) Recent(n int) []Feedback {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.load()
	var out []Feedback
	for i := len(f.recent) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, f.recent[i])
	}
	return out
}

// Tally counts a service's reports, one per payer.
func (f *FeedbackLog) Tally(service string) Tally {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.load()
	latest := map[string]string{}
	for _, fb := range f.bySvc[key(service)] {
		latest[strings.ToLower(fb.Payer)] = fb.Result
	}
	var t Tally
	for _, res := range latest {
		switch res {
		case "delivered":
			t.Delivered++
		case "failed":
			t.Failed++
		case "wrong":
			t.Wrong++
		case "tricked":
			t.Tricked++
		}
	}
	t.Payers = len(latest)
	return t
}

// ApplyTally adjusts a score by its verified reports. Each paying agent
// counts once, and the effect is capped, so one payer cannot sink or lift a
// service on its own.
func ApplyTally(r Report, t Tally) Report {
	if t.Payers == 0 {
		return r
	}
	r.Flags = append([]string(nil), r.Flags...)
	s := r.Score
	if t.Tricked > 0 {
		s -= 40
		r.Flags = append(r.Flags, fmt.Sprintf("%d paying agent(s) report it tried to manipulate them", t.Tricked))
	}
	if t.Failed > 0 {
		s -= 15 * min(3, t.Failed)
		r.Flags = append(r.Flags, fmt.Sprintf("%d paying agent(s) report they paid and got nothing back", t.Failed))
	}
	if t.Wrong > 0 {
		s -= 10 * min(3, t.Wrong)
		r.Flags = append(r.Flags, fmt.Sprintf("%d paying agent(s) report wrong or useless data", t.Wrong))
	}
	if t.Delivered > 0 {
		s += 5 * min(3, t.Delivered)
		r.Flags = append(r.Flags, fmt.Sprintf("verified: %d paying agent(s) report it delivered", t.Delivered))
	}
	tt := t
	r.Reports = &tt
	r.Score = min(100, max(0, s))
	r.Grade = GradeOf(r.Score)
	return r
}

// Count is the number of accepted reports.
func (f *FeedbackLog) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.load()
	return len(f.recent)
}
