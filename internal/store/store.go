// Package store keeps an append-only local log of purchases and API sales,
// mirrored on HCS, and derives the ledger the UI shows.
package store

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type Record struct {
	Time       time.Time       `json:"time"`
	Kind       string          `json:"kind"` // purchase | api_fee
	Outside    bool            `json:"outside"`
	Request    string          `json:"request,omitempty"`
	Product    string          `json:"product,omitempty"`
	Price      int64           `json:"price,omitempty"`
	SettleTx   string          `json:"settleTx,omitempty"`
	HCSSeq     uint64          `json:"hcsSeq,omitempty"`
	Payouts    []Payout        `json:"payouts,omitempty"`
	Research   []ResearchSpend `json:"research,omitempty"`
	FeeTinybar int64           `json:"feeTinybar,omitempty"` // api_fee paid in HBAR
	FeeUSDC    int64           `json:"feeUsdc,omitempty"`    // api_fee paid in USDC, 6 decimals
	Network    string          `json:"network,omitempty"`    // where the fee was paid, e.g. eip155:8453
	Tx         string          `json:"tx,omitempty"`         // settlement transaction of the fee
	Payer      string          `json:"payer,omitempty"`
	Detail     json.RawMessage `json:"detail,omitempty"`
}

type Payout struct {
	Role     string `json:"role"`
	Label    string `json:"label"`
	Account  string `json:"account"`
	Team     string `json:"team,omitempty"`
	External bool   `json:"external,omitempty"`
	Tinybar  int64  `json:"tinybar"`
}

type ResearchSpend struct {
	Source   string `json:"source"`
	Team     string `json:"team,omitempty"`
	External bool   `json:"external,omitempty"`
	Tinybar  int64  `json:"tinybar"`
	Tx       string `json:"tx,omitempty"`
}

type Store struct {
	path string
	mu   sync.Mutex
	recs []Record
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	s := &Store{path: path}
	f, err := os.Open(path)
	if err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<22)
		for sc.Scan() {
			var r Record
			if json.Unmarshal(sc.Bytes(), &r) == nil {
				s.recs = append(s.recs, r)
			}
		}
		f.Close()
	}
	return s, nil
}

func (s *Store) Add(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Time.IsZero() {
		r.Time = time.Now().UTC()
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	s.recs = append(s.recs, r)
	return nil
}

type Earner struct {
	Name       string `json:"name"`
	Team       string `json:"team,omitempty"`
	Account    string `json:"account"`
	External   bool   `json:"external"`
	Commission int64  `json:"commissionTinybar"`
	Research   int64  `json:"researchTinybar"`
	Purchases  int    `json:"purchases"`
}

type Ledger struct {
	Purchases          int      `json:"purchases"`
	VolumeTinybar      int64    `json:"volumeTinybar"`
	ToSources          int64    `json:"toSourcesTinybar"`
	ResearchSpend      int64    `json:"researchSpendTinybar"`
	Rebates            int64    `json:"rebatesTinybar"`
	CreditsCut         int64    `json:"creditsCutTinybar"`
	CreditsCutOutside  int64    `json:"creditsCutOutsideTinybar"`
	APIFees            int64    `json:"apiFeesTinybar"` // always outside revenue
	APICalls           int      `json:"apiCalls"`
	APIFeesUSDC        int64    `json:"apiFeesUsdc"`        // 6 decimals
	OutsideAPIFeesUSDC int64    `json:"outsideApiFeesUsdc"` // from payers that are not ours
	OutsideAPIFees     int64    `json:"outsideApiFeesTinybar"`
	OutsideTeamsPaid   int      `json:"outsideTeamsPaid"`
	Earners            []Earner `json:"earners"`
	Recent             []Record `json:"recent"`
}

func (s *Store) Ledger(recent int) Ledger {
	s.mu.Lock()
	defer s.mu.Unlock()
	var l Ledger
	earners := map[string]*Earner{}
	get := func(name, team, acct string, ext bool) *Earner {
		key := acct + "|" + name
		e, ok := earners[key]
		if !ok {
			e = &Earner{Name: name, Team: team, Account: acct, External: ext}
			earners[key] = e
		}
		return e
	}
	for _, r := range s.recs {
		switch r.Kind {
		case "purchase":
			l.Purchases++
			l.VolumeTinybar += r.Price
			for _, p := range r.Payouts {
				switch p.Role {
				case "source":
					l.ToSources += p.Tinybar
					e := get(p.Label, p.Team, p.Account, p.External)
					e.Commission += p.Tinybar
					e.Purchases++
				case "rebate":
					l.Rebates += p.Tinybar
				case "credits":
					l.CreditsCut += p.Tinybar
					if r.Outside {
						l.CreditsCutOutside += p.Tinybar
					}
				}
			}
			for _, rs := range r.Research {
				l.ResearchSpend += rs.Tinybar
				get(rs.Source, rs.Team, "", rs.External).Research += rs.Tinybar
			}
		case "api_fee":
			l.APICalls++
			l.APIFees += r.FeeTinybar
			l.APIFeesUSDC += r.FeeUSDC
			if r.Outside {
				l.OutsideAPIFees += r.FeeTinybar
				l.OutsideAPIFeesUSDC += r.FeeUSDC
			}
		}
	}
	// Merge research-only rows into account rows with the same name.
	byName := map[string]*Earner{}
	for _, e := range earners {
		if e.Account != "" {
			byName[e.Name] = e
		}
	}
	for k, e := range earners {
		if e.Account == "" {
			if t, ok := byName[e.Name]; ok {
				t.Research += e.Research
				delete(earners, k)
			}
		}
	}
	teams := map[string]bool{}
	for _, e := range earners {
		l.Earners = append(l.Earners, *e)
		if e.External && (e.Commission > 0 || e.Research > 0) {
			teams[e.Team+"|"+e.Name] = true
		}
	}
	l.OutsideTeamsPaid = len(teams)
	sort.Slice(l.Earners, func(i, j int) bool {
		return l.Earners[i].Commission+l.Earners[i].Research > l.Earners[j].Commission+l.Earners[j].Research
	})
	for i := len(s.recs) - 1; i >= 0 && len(l.Recent) < recent; i-- {
		l.Recent = append(l.Recent, s.recs[i])
	}
	return l
}

// Details returns the receipt of every purchase, oldest first.
func (s *Store) Details() []json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []json.RawMessage
	for _, r := range s.recs {
		if r.Kind == "purchase" && len(r.Detail) > 0 {
			out = append(out, r.Detail)
		}
	}
	return out
}
