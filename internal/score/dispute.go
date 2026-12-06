package score

import (
	"bufio"
	"encoding/json"
	"os"
	"sync"
	"time"
)

// Dispute is a request to look at a grade again. Filing one rechecks the
// service at once; the reason stays on the service's page.
type Dispute struct {
	Time     time.Time `json:"time"`
	Service  string    `json:"service"`
	Reason   string    `json:"reason"`
	Contact  string    `json:"contact,omitempty"` // kept private
	Before   string    `json:"before"`            // grade and score before the recheck
	After    string    `json:"after"`
	Resolved string    `json:"resolved,omitempty"`
}

// Public is the dispute without the filer's contact details.
func (d Dispute) Public() Dispute {
	d.Contact = ""
	return d
}

// DisputeLog keeps disputes in a JSON-lines file.
type DisputeLog struct {
	path  string
	mu    sync.RWMutex
	items []Dispute
}

func OpenDisputes(path string) *DisputeLog {
	l := &DisputeLog{path: path}
	f, err := os.Open(path)
	if err != nil {
		return l
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var d Dispute
		if json.Unmarshal(sc.Bytes(), &d) == nil {
			l.items = append(l.items, d)
		}
	}
	return l
}

func (l *DisputeLog) Add(d Dispute) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	l.items = append(l.items, d)
	return nil
}

// For returns a service's disputes, newest first, without contact details.
func (l *DisputeLog) For(service string) []Dispute {
	if l == nil {
		return nil
	}
	k := key(service)
	l.mu.RLock()
	defer l.mu.RUnlock()
	var out []Dispute
	for i := len(l.items) - 1; i >= 0; i-- {
		if key(l.items[i].Service) == k {
			out = append(out, l.items[i].Public())
		}
	}
	return out
}

// Count is the number of disputes filed.
func (l *DisputeLog) Count() int {
	if l == nil {
		return 0
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.items)
}
