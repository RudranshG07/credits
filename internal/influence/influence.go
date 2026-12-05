// Package influence measures how much each research source shaped a purchase
// decision, by re-running the decision on subsets of the sources.
//
// The utility of a subset S is the winning margin of the full-information
// choice w when the agent sees only S:
//
//	v(S) = (score_w(S) - max_{p != w} score_p(S)) / 100
//
// A source that raises w's lead has positive influence; one whose removal
// flips the choice (v turns negative) is decisive. Two estimators:
//
//   - LeaveOneOut: phi_i = v(N) - v(N \ {i}). n+1 decisions.
//   - Shapley:     exact Shapley values over all 2^n subsets. Fair to sources
//     that only matter together, at 2^n decisions (16 for 4 sources).
//
// Negative contributions are clipped to zero before shares are normalized:
// a source that argued against the purchase earns nothing from it.
package influence

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
)

// Decision is the agent's choice given some subset of sources.
type Decision struct {
	Pick   string             `json:"pick"`
	Scores map[string]float64 `json:"scores"` // product id -> 0..100
	Reason string             `json:"reason,omitempty"`
}

// Decider returns the decision when the agent sees only the sources in subset
// (indexes into the source list). It must be safe for concurrent use.
type Decider func(ctx context.Context, subset []int) (Decision, error)

type Method string

const (
	LeaveOneOut Method = "loo"
	Shapley     Method = "shapley"
)

type SourceInfluence struct {
	Index       int     `json:"index"`
	Phi         float64 `json:"phi"`      // raw contribution to the margin
	Share       float64 `json:"share"`    // 0..1, sums to 1 across sources
	Decisive    bool    `json:"decisive"` // removing it alone flips the pick
	PickWithout string  `json:"pickWithout,omitempty"`
}

type Result struct {
	Method     Method              `json:"method"`
	Full       Decision            `json:"full"`
	Winner     string              `json:"winner"`
	Baseline   float64             `json:"baseline"` // v(empty set), Shapley only
	Margin     float64             `json:"margin"`   // v(N)
	Sources    []SourceInfluence   `json:"sources"`
	Decisions  int                 `json:"decisions"` // decisions evaluated
	Subsets    map[string]Decision `json:"-"`
	EqualSplit bool                `json:"equalSplit"` // no measurable influence; split evenly
}

// Margin is v(S) for winner w.
func Margin(d Decision, w string) float64 {
	sw, ok := d.Scores[w]
	if !ok {
		return -1
	}
	best := math.Inf(-1)
	for p, s := range d.Scores {
		if p != w && s > best {
			best = s
		}
	}
	if math.IsInf(best, -1) {
		return sw / 100
	}
	return (sw - best) / 100
}

// Compute evaluates influence for n sources. parallel bounds concurrent decisions.
func Compute(ctx context.Context, n int, decide Decider, method Method, parallel int) (*Result, error) {
	if n < 1 {
		return nil, errors.New("influence: no sources")
	}
	if n > 10 {
		return nil, fmt.Errorf("influence: %d sources is too many for exact evaluation", n)
	}
	if method == Shapley && n > 6 {
		method = LeaveOneOut // 2^n decisions gets too slow live
	}

	full := mask(n)
	needed := map[uint32]bool{full: true}
	for i := 0; i < n; i++ {
		needed[full&^(1<<i)] = true
	}
	if method == Shapley {
		for m := uint32(0); m <= full; m++ {
			needed[m] = true
		}
	}

	decisions, err := evalAll(ctx, n, needed, decide, parallel)
	if err != nil {
		return nil, err
	}

	fd := decisions[full]
	w := fd.Pick
	if w == "" {
		w = argmax(fd.Scores)
	}
	v := func(m uint32) float64 { return Margin(decisions[m], w) }

	res := &Result{Method: method, Full: fd, Winner: w, Margin: v(full), Decisions: len(decisions), Subsets: map[string]Decision{}}
	for m, d := range decisions {
		res.Subsets[fmt.Sprintf("%0*b", n, m)] = d
	}

	phi := make([]float64, n)
	switch method {
	case LeaveOneOut:
		for i := 0; i < n; i++ {
			phi[i] = v(full) - v(full&^(1<<i))
		}
	case Shapley:
		res.Baseline = v(0)
		fact := factorials(n)
		for i := 0; i < n; i++ {
			bit := uint32(1) << i
			var sum float64
			for s := uint32(0); s <= full; s++ {
				if s&bit != 0 {
					continue
				}
				k := popcount(s)
				weight := fact[k] * fact[n-k-1] / fact[n]
				sum += weight * (v(s|bit) - v(s))
			}
			phi[i] = sum
		}
	default:
		return nil, fmt.Errorf("influence: unknown method %q", method)
	}

	var pos float64
	for _, p := range phi {
		if p > 0 {
			pos += p
		}
	}
	res.Sources = make([]SourceInfluence, n)
	for i := 0; i < n; i++ {
		without := decisions[full&^(1<<i)]
		pw := without.Pick
		if pw == "" {
			pw = argmax(without.Scores)
		}
		si := SourceInfluence{Index: i, Phi: round4(phi[i]), Decisive: pw != w, PickWithout: pw}
		if pos > 1e-9 {
			si.Share = math.Max(phi[i], 0) / pos
		} else {
			si.Share = 1 / float64(n)
		}
		res.Sources[i] = si
	}
	res.EqualSplit = pos <= 1e-9
	return res, nil
}

func evalAll(ctx context.Context, n int, needed map[uint32]bool, decide Decider, parallel int) (map[uint32]Decision, error) {
	if parallel < 1 {
		parallel = 1
	}
	masks := make([]uint32, 0, len(needed))
	for m := range needed {
		masks = append(masks, m)
	}
	// Full set first so the UI can show the main decision early.
	sort.Slice(masks, func(i, j int) bool { return popcount(masks[i]) > popcount(masks[j]) })

	out := make(map[uint32]Decision, len(masks))
	var mu sync.Mutex
	var firstErr error
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for _, m := range masks {
		wg.Add(1)
		sem <- struct{}{}
		go func(m uint32) {
			defer wg.Done()
			defer func() { <-sem }()
			d, err := decide(ctx, members(n, m))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("decision for subset %0*b: %w", n, m, err)
				}
				return
			}
			out[m] = d
		}(m)
	}
	wg.Wait()
	return out, firstErr
}

func mask(n int) uint32 { return (uint32(1) << n) - 1 }

func members(n int, m uint32) []int {
	var s []int
	for i := 0; i < n; i++ {
		if m&(1<<i) != 0 {
			s = append(s, i)
		}
	}
	return s
}

func popcount(m uint32) int {
	c := 0
	for m != 0 {
		m &= m - 1
		c++
	}
	return c
}

func factorials(n int) []float64 {
	f := make([]float64, n+1)
	f[0] = 1
	for i := 1; i <= n; i++ {
		f[i] = f[i-1] * float64(i)
	}
	return f
}

func argmax(s map[string]float64) string {
	best, bk := math.Inf(-1), ""
	keys := make([]string, 0, len(s))
	for k := range s {
		keys = append(keys, k)
	}
	sort.Strings(keys) // deterministic tie-break
	for _, k := range keys {
		if s[k] > best {
			best, bk = s[k], k
		}
	}
	return bk
}

func round4(x float64) float64 { return math.Round(x*1e4) / 1e4 }
