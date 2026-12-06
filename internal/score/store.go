package score

import (
	"bufio"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Store serves the latest scan from disk, reloading it when the file changes.
type Store struct {
	Path string
	// Prober runs live checks for services not called in the scan; nil
	// turns live checks off.
	Prober *Prober
	// Feedback holds verified outcome reports from paying agents.
	Feedback *FeedbackLog

	mu      sync.RWMutex
	mod     time.Time
	checked time.Time
	sum     Summary
	reports []Report
	byURL   map[string]int
	ctx     Context
	live    map[string]liveEntry
	uptime  map[string]*Uptime
	changed int
	lastRun MonitorRun
}

type file struct {
	Summary Summary  `json:"summary"`
	Reports []Report `json:"reports"`
}

func key(u string) string { return strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/")) }

func (s *Store) refresh() {
	s.mu.RLock()
	fresh := time.Since(s.checked) < 30*time.Second
	s.mu.RUnlock()
	if fresh {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checked = time.Now()
	st, err := os.Stat(s.Path)
	if err != nil || !st.ModTime().After(s.mod) {
		return
	}
	f, err := os.Open(s.Path)
	if err != nil {
		return
	}
	defer f.Close()
	data, err := decode(f)
	if err != nil {
		return
	}
	s.mod, s.sum, s.reports = st.ModTime(), data.Summary, data.Reports
	ls := make([]Listing, len(data.Reports))
	for i, r := range data.Reports {
		ls[i] = r.Listing
	}
	s.ctx = NewContext(ls, time.Now())
	s.live = nil
	s.byURL = make(map[string]int, len(data.Reports))
	for i, r := range data.Reports {
		s.byURL[key(r.Resource)] = i
	}
}

// decode reads a scores file one report at a time, sharing repeated strings,
// so loading 100k reports does not need the whole file in memory at once.
func decode(r io.Reader) (file, error) {
	var out file
	dec := json.NewDecoder(bufio.NewReaderSize(r, 1<<20))
	if _, err := dec.Token(); err != nil { // {
		return out, err
	}
	intern := map[string]string{}
	share := func(s string) string {
		if v, ok := intern[s]; ok {
			return v
		}
		intern[s] = s
		return s
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return out, err
		}
		switch t {
		case "summary":
			if err := dec.Decode(&out.Summary); err != nil {
				return out, err
			}
		case "reports":
			if _, err := dec.Token(); err != nil { // [
				return out, err
			}
			for dec.More() {
				var rep Report
				if err := dec.Decode(&rep); err != nil {
					return out, err
				}
				for i, f := range rep.Flags {
					rep.Flags[i] = share(f)
				}
				rep.Checked, rep.Directory, rep.PayTo, rep.Method = share(rep.Checked), share(rep.Directory), share(rep.PayTo), share(rep.Method)
				out.Reports = append(out.Reports, rep)
			}
			if _, err := dec.Token(); err != nil { // ]
				return out, err
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

// Summary returns the headline of the latest scan.
func (s *Store) Summary() Summary {
	s.refresh()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sum
}

// Lookup finds the report for an exact service URL.
func (s *Store) Lookup(u string) (Report, bool) {
	s.refresh()
	s.mu.RLock()
	i, ok := s.byURL[key(u)]
	var r Report
	if ok {
		r = s.reports[i]
	}
	s.mu.RUnlock()
	if !ok {
		return Report{}, false
	}
	return s.withFeedback(r), true
}

// withFeedback applies verified outcome reports to a scan result.
func (s *Store) withFeedback(r Report) Report {
	s.mu.RLock()
	u := s.uptime[key(r.Resource)]
	var cp *Uptime
	if u != nil {
		c := *u
		c.Last = append([]bool(nil), u.Last...)
		cp = &c
	}
	s.mu.RUnlock()
	r = applyUptime(r, cp)
	if s.Feedback == nil {
		return r
	}
	return ApplyTally(r, s.Feedback.Tally(r.Resource))
}

// Search matches the query against service URLs, names and descriptions.
func (s *Store) Search(q string, limit int) []Report {
	s.refresh()
	s.mu.RLock()
	q = strings.ToLower(strings.TrimSpace(q))
	var out []Report
	if q == "" {
		s.mu.RUnlock()
		return out
	}
	for _, r := range s.reports {
		if strings.Contains(strings.ToLower(r.Resource), q) || strings.Contains(strings.ToLower(r.Service), q) || strings.Contains(strings.ToLower(r.Description), q) {
			out = append(out, r)
		}
	}
	// Most used first, so the services people actually pay show on top.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Payers30 > out[j].Payers30 })
	if len(out) > limit {
		out = out[:limit]
	}
	s.mu.RUnlock()
	for i := range out {
		out[i] = s.withFeedback(out[i])
	}
	return out
}

// Worst lists the lowest-scored services that have real users, so the list
// shows problems that cost agents money rather than abandoned experiments.
func (s *Store) Worst(limit int) []Report {
	s.refresh()
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Report
	for _, r := range s.reports {
		if r.Score < 50 && r.Payers30 >= 3 {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score < out[j].Score
		}
		return out[i].Payers30 > out[j].Payers30
	})
	return onePerHost(out, limit)
}

// onePerHost keeps the first report of each host, up to limit, so one
// provider with many endpoints does not fill a list.
func onePerHost(rs []Report, limit int) []Report {
	seen := map[string]bool{}
	var out []Report
	for _, r := range rs {
		h := r.Resource
		if u, err := url.Parse(r.Resource); err == nil {
			h = u.Host
		}
		if seen[h] {
			continue
		}
		seen[h] = true
		out = append(out, r)
		if len(out) == limit {
			break
		}
	}
	return out
}

// Best lists top-graded services with the widest real use.
func (s *Store) Best(limit int) []Report {
	s.refresh()
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Report
	for _, r := range s.reports {
		if r.Grade == "A" && r.Probe.Payable {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Payers30 > out[j].Payers30 })
	return onePerHost(out, limit)
}
