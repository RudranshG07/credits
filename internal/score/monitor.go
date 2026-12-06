package score

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

// Uptime is a service's recent check history from the monitor.
type Uptime struct {
	Checks   int       `json:"checks"`
	Up       int       `json:"up"`
	Last     []bool    `json:"last"` // newest last, at most uptimeKeep
	LastDown time.Time `json:"lastDown,omitzero"`
}

const uptimeKeep = 28 // a week of checks every 6 hours

func (u *Uptime) add(up bool, at time.Time) {
	u.Last = append(u.Last, up)
	if len(u.Last) > uptimeKeep {
		u.Last = u.Last[len(u.Last)-uptimeKeep:]
	}
	u.Checks, u.Up = len(u.Last), 0
	for _, x := range u.Last {
		if x {
			u.Up++
		}
	}
	if !up {
		u.LastDown = at
	}
}

// MonitorRun is one pass of the monitor.
type MonitorRun struct {
	Finished string `json:"finished"`
	Checked  int    `json:"checked"`
	Up       int    `json:"up"`
	Down     int    `json:"down"`
	Changed  int    `json:"changed"` // went up or down since the last pass
	HCSSeq   uint64 `json:"hcsSeq,omitempty"`
}

// Monitor rechecks the services agents actually use, every interval, and
// keeps their uptime. A service that stops answering loses points within
// hours instead of waiting for the next full scan. publish, if set, records
// each pass on HCS and returns the sequence number.
func (s *Store) Monitor(ctx context.Context, every time.Duration, workers int, publish func([]byte) (uint64, error)) {
	s.loadUptime()
	t := time.NewTimer(2 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		run := s.monitorOnce(ctx, workers)
		if publish != nil {
			msg, _ := json.Marshal(map[string]any{"v": 1, "kind": "monitor", "finished": run.Finished, "checked": run.Checked, "up": run.Up, "down": run.Down, "changed": run.Changed})
			if seq, err := publish(msg); err == nil {
				run.HCSSeq = seq
			}
		}
		s.mu.Lock()
		s.lastRun = run
		s.mu.Unlock()
		s.saveUptime()
		slog.Info("monitor pass", "checked", run.Checked, "up", run.Up, "down", run.Down, "changed", run.Changed, "hcs", run.HCSSeq)
		t.Reset(every)
	}
}

// targets are services with real users or with outcome reports.
func (s *Store) targets() []Report {
	s.refresh()
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Report
	for _, r := range s.reports {
		if r.Payers30 >= 3 {
			out = append(out, r)
		}
	}
	if s.Feedback != nil {
		seen := map[string]bool{}
		for _, r := range out {
			seen[key(r.Resource)] = true
		}
		for _, fb := range s.Feedback.Recent(200) {
			if k := key(fb.Service); !seen[k] {
				seen[k] = true
				if i, ok := s.byURL[k]; ok {
					out = append(out, s.reports[i])
				} else {
					out = append(out, Report{Listing: Listing{Resource: fb.Service, Method: "GET"}})
				}
			}
		}
	}
	if len(out) > 5000 {
		out = out[:5000]
	}
	return out
}

func (s *Store) monitorOnce(ctx context.Context, workers int) MonitorRun {
	ts := s.targets()
	jobs := make(chan Report)
	var wg sync.WaitGroup
	var mu sync.Mutex
	run := MonitorRun{}
	now := time.Now()
	for w := 0; w < max(1, workers); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := range jobs {
				pr := s.Prober.Probe(ctx, r.Listing)
				if !Answered(r.Listing, pr) {
					pr = s.Prober.Probe(ctx, r.Listing) // one retry before calling it down
				}
				up := Answered(r.Listing, pr)
				mu.Lock()
				run.Checked++
				if up {
					run.Up++
				} else {
					run.Down++
				}
				mu.Unlock()
				s.recordCheck(r, pr, up, now)
			}
		}()
	}
	for _, r := range ts {
		jobs <- r
	}
	close(jobs)
	wg.Wait()
	run.Finished = time.Now().UTC().Format(time.RFC3339)
	s.mu.RLock()
	run.Changed = s.changed
	s.mu.RUnlock()
	s.mu.Lock()
	s.changed = 0
	s.mu.Unlock()
	return run
}

// recordCheck stores the result and regrades a scanned service with it.
func (s *Store) recordCheck(r Report, pr Probe, up bool, at time.Time) {
	k := key(r.Resource)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.uptime == nil {
		s.uptime = map[string]*Uptime{}
	}
	u := s.uptime[k]
	if u == nil {
		u = &Uptime{}
		s.uptime[k] = u
	}
	if n := len(u.Last); n > 0 && u.Last[n-1] != up {
		s.changed++
	}
	u.add(up, at)
	if i, ok := s.byURL[k]; ok && i < len(s.reports) {
		c := s.ctx
		c.Now = at
		s.reports[i] = Grade(s.reports[i].Listing, pr, c)
	}
}

func (s *Store) uptimePath() string { return s.Path + ".uptime" }

func (s *Store) loadUptime() {
	b, err := os.ReadFile(s.uptimePath())
	if err != nil {
		return
	}
	// the last pass is saved next to the uptime history
	var m map[string]*Uptime
	if json.Unmarshal(b, &m) == nil {
		s.mu.Lock()
		s.uptime = m
		s.mu.Unlock()
	}
	var run MonitorRun
	if b, err := os.ReadFile(s.Path + ".monitor"); err == nil && json.Unmarshal(b, &run) == nil {
		s.mu.Lock()
		s.lastRun = run
		s.mu.Unlock()
	}
}

func (s *Store) saveUptime() {
	s.mu.RLock()
	b, err := json.Marshal(s.uptime)
	run, _ := json.Marshal(s.lastRun)
	s.mu.RUnlock()
	_ = os.WriteFile(s.Path+".monitor", run, 0o644)
	if err == nil {
		tmp := s.uptimePath() + ".tmp"
		if os.WriteFile(tmp, b, 0o644) == nil {
			_ = os.Rename(tmp, s.uptimePath())
		}
	}
}

// LastRun is the most recent monitor pass.
func (s *Store) LastRun() MonitorRun {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastRun
}

// applyUptime attaches uptime and docks services that keep failing checks.
func applyUptime(r Report, u *Uptime) Report {
	if u == nil || u.Checks == 0 {
		return r
	}
	if IsTemplate(r.Resource) && Answered(r.Listing, r.Probe) {
		return r // checks made before the template rule called the placeholder dead
	}
	cp := *u
	cp.Last = append([]bool(nil), u.Last...)
	r.Uptime = &cp
	if u.Checks >= 3 {
		down := u.Checks - u.Up
		if down*10 > u.Checks { // under 90% up
			r.Flags = append(append([]string(nil), r.Flags...), fmt.Sprintf("down in %d of the last %d checks", down, u.Checks))
			r.Score = max(0, r.Score-min(30, 10*down))
			r.Grade = GradeOf(r.Score)
		}
	}
	return r
}
