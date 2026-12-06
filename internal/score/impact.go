package score

import (
	"encoding/json"
	"fmt"
)

// Impact is a source's credit history from real purchases: how often it was
// consulted, how much its data moved decisions, and how often it was caught
// trying to trick the agent. It is keyed by the account the source is paid at.
type Impact struct {
	Account   string  `json:"account"`
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Purchases int     `json:"purchases"`
	Decisive  int     `json:"decisive"`
	Caught    int     `json:"caught"`
	AvgShare  float64 `json:"avgShare"`
	Score     int     `json:"score"`
	Grade     string  `json:"grade"`
	Blocked   bool    `json:"blocked"`
	Reason    string  `json:"reason"`
}

// History builds every source's credit history from purchase receipts.
func History(receipts []json.RawMessage) map[string]*Impact {
	out := map[string]*Impact{}
	for _, raw := range receipts {
		var rc struct {
			Sources []struct {
				ID       string  `json:"id"`
				Name     string  `json:"name"`
				Account  string  `json:"account"`
				Flagged  bool    `json:"flagged"`
				Share    float64 `json:"share"`
				Decisive bool    `json:"decisive"`
			} `json:"sources"`
		}
		if json.Unmarshal(raw, &rc) != nil {
			continue
		}
		for _, s := range rc.Sources {
			if s.Account == "" {
				continue
			}
			im := out[s.Account]
			if im == nil {
				im = &Impact{Account: s.Account}
				out[s.Account] = im
			}
			im.Name, im.ID = s.Name, s.ID
			im.Purchases++
			if s.Flagged {
				im.Caught++
			}
			if s.Decisive {
				im.Decisive++
			}
			im.AvgShare += s.Share
		}
	}
	for _, im := range out {
		im.AvgShare /= float64(im.Purchases)
		rate(im)
	}
	return out
}

// rate scores a history: impact earns points, every catch costs a lot, and a
// source caught in at least half its purchases is blocked outright.
func rate(im *Impact) {
	s := 60 + min(40, int(im.AvgShare*160+0.5)) - 30*im.Caught
	if im.Caught > 0 && im.Caught*2 >= im.Purchases {
		s = min(s, 5)
	}
	im.Score = min(100, max(0, s))
	im.Grade = GradeOf(im.Score)
	im.Blocked = im.Grade == "F"
	switch {
	case im.Caught > 0:
		im.Reason = fmt.Sprintf("caught trying to trick the agent in %d of %d purchases", im.Caught, im.Purchases)
	case im.Decisive > 0:
		im.Reason = fmt.Sprintf("changed the decision in %d of %d purchases", im.Decisive, im.Purchases)
	default:
		im.Reason = fmt.Sprintf("average influence %.0f%% over %d purchases", im.AvgShare*100, im.Purchases)
	}
}
