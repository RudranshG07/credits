package influence

import (
	"context"
	"math"
	"testing"
)

// additive decider: each source adds a fixed lead for product A over B.
func additive(weights []float64) Decider {
	return func(_ context.Context, subset []int) (Decision, error) {
		a := 50.0
		for _, i := range subset {
			a += weights[i]
		}
		pick := "A"
		if a < 50 {
			pick = "B"
		}
		return Decision{Pick: pick, Scores: map[string]float64{"A": a, "B": 50}}, nil
	}
}

func sum(xs []SourceInfluence, f func(SourceInfluence) float64) float64 {
	var s float64
	for _, x := range xs {
		s += f(x)
	}
	return s
}

func TestShapleyAdditiveEqualsWeights(t *testing.T) {
	w := []float64{30, 10, 5, 0}
	r, err := Compute(context.Background(), 4, additive(w), Shapley, 4)
	if err != nil {
		t.Fatal(err)
	}
	if r.Decisions != 16 {
		t.Fatalf("want 16 decisions, got %d", r.Decisions)
	}
	for i, s := range r.Sources {
		if math.Abs(s.Phi-w[i]/100) > 1e-9 {
			t.Errorf("source %d phi=%v want %v", i, s.Phi, w[i]/100)
		}
	}
	// Efficiency: sum of phi equals v(N) - v(empty).
	if got := sum(r.Sources, func(s SourceInfluence) float64 { return s.Phi }); math.Abs(got-(r.Margin-r.Baseline)) > 1e-6 {
		t.Errorf("efficiency violated: %v vs %v", got, r.Margin-r.Baseline)
	}
	if math.Abs(r.Sources[0].Share-30.0/45) > 1e-9 {
		t.Errorf("share = %v", r.Sources[0].Share)
	}
	if r.Sources[3].Share != 0 {
		t.Errorf("zero-weight source should earn nothing, got %v", r.Sources[3].Share)
	}
}

func TestLeaveOneOutDecisiveFlip(t *testing.T) {
	// Baseline leans B by 20; source 0 is worth 35 for A, others 3 each.
	d := func(_ context.Context, subset []int) (Decision, error) {
		a, b := 40.0, 60.0
		for _, i := range subset {
			if i == 0 {
				a += 35
			} else {
				a += 3
			}
		}
		pick := "A"
		if b > a {
			pick = "B"
		}
		return Decision{Pick: pick, Scores: map[string]float64{"A": a, "B": b}}, nil
	}
	r, err := Compute(context.Background(), 3, d, LeaveOneOut, 2)
	if err != nil {
		t.Fatal(err)
	}
	if r.Winner != "A" {
		t.Fatalf("winner %s", r.Winner)
	}
	if !r.Sources[0].Decisive || r.Sources[0].PickWithout != "B" {
		t.Errorf("source 0 should be decisive: %+v", r.Sources[0])
	}
	if r.Sources[1].Decisive {
		t.Errorf("source 1 should not be decisive")
	}
	if r.Decisions != 4 {
		t.Errorf("LOO should take n+1=4 decisions, got %d", r.Decisions)
	}
	if got := sum(r.Sources, func(s SourceInfluence) float64 { return s.Share }); math.Abs(got-1) > 1e-9 {
		t.Errorf("shares sum to %v", got)
	}
}

func TestShapleyCreditsComplements(t *testing.T) {
	// A wins only when sources 0 and 1 are both present: LOO splits evenly,
	// Shapley too, and source 2 (irrelevant) gets nothing in both.
	d := func(_ context.Context, subset []int) (Decision, error) {
		has := map[int]bool{}
		for _, i := range subset {
			has[i] = true
		}
		a := 40.0
		if has[0] && has[1] {
			a = 80
		}
		pick := "A"
		if a < 60 {
			pick = "B"
		}
		return Decision{Pick: pick, Scores: map[string]float64{"A": a, "B": 60}}, nil
	}
	r, err := Compute(context.Background(), 3, d, Shapley, 3)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(r.Sources[0].Share-0.5) > 1e-9 || math.Abs(r.Sources[1].Share-0.5) > 1e-9 || r.Sources[2].Share != 0 {
		t.Errorf("shares: %+v", r.Sources)
	}
}

func TestNoInfluenceSplitsEvenly(t *testing.T) {
	d := func(_ context.Context, _ []int) (Decision, error) {
		return Decision{Pick: "A", Scores: map[string]float64{"A": 70, "B": 50}}, nil
	}
	r, err := Compute(context.Background(), 4, d, LeaveOneOut, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !r.EqualSplit || math.Abs(r.Sources[2].Share-0.25) > 1e-9 {
		t.Errorf("want equal split, got %+v", r.Sources)
	}
}
