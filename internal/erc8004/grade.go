package erc8004

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/RudranshG07/some/internal/score"
)

// EndpointGrade is one endpoint from an agent's registration, checked live.
type EndpointGrade struct {
	Name   string        `json:"name"`
	URL    string        `json:"url"`
	Report *score.Report `json:"report,omitempty"`
	Error  string        `json:"error,omitempty"`
}

// AgentReport is Credits' grade for one ERC-8004 agent.
type AgentReport struct {
	AgentID      string          `json:"agentId"`
	Registry     string          `json:"registry"`
	Owner        string          `json:"owner"`
	URI          string          `json:"uri"`
	Registration *Registration   `json:"registration,omitempty"`
	Endpoints    []EndpointGrade `json:"endpoints"`
	Score        int             `json:"score"`
	Grade        string          `json:"grade"`
	Flags        []string        `json:"flags"`
}

// Checker grades one service URL live, like score.Store.Check.
type Checker func(ctx context.Context, url string) (score.Report, error)

// GradeAgent checks an ERC-8004 agent: is its registration readable, do
// its endpoints answer, and does it really take x402 payments if it says so.
func GradeAgent(ctx context.Context, c *Client, check Checker, id *big.Int) (AgentReport, error) {
	a := AgentReport{AgentID: id.String(), Registry: RegistryID(BaseChainID)}
	owner, err := c.Owner(ctx, id)
	if err != nil {
		return a, fmt.Errorf("no ERC-8004 agent %s on Base", id)
	}
	a.Owner = owner
	a.URI, _ = c.AgentURI(ctx, id)
	sc := 100
	flag := func(pts int, why string) { sc -= pts; a.Flags = append(a.Flags, why) }
	reg, err := c.Fetch(ctx, a.URI)
	if errors.Is(err, ErrUnavailable) {
		return a, fmt.Errorf("could not read agent %s's registration file right now; try again in a minute", id)
	}
	if err != nil {
		flag(100, "cannot read its registration file: "+strings.TrimPrefix(err.Error(), "registration file "))
	} else {
		a.Registration = reg
		if reg.Type != RegistrationType {
			flag(10, "registration file does not declare the ERC-8004 registration type")
		}
		if !reg.Active {
			a.Flags = append(a.Flags, "marked inactive by its owner")
		}
		seen := map[string]bool{}
		for _, sv := range reg.AllServices() {
			u := strings.TrimSpace(sv.Endpoint)
			if strings.EqualFold(sv.Name, "OASF") { // points at the OASF schema, not the agent
				continue
			}
			if (!strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://")) || seen[u] || len(a.Endpoints) >= 4 {
				continue
			}
			seen[u] = true
			eg := EndpointGrade{Name: sv.Name, URL: u}
			if r, err := check(ctx, u); err != nil {
				eg.Error = err.Error()
			} else {
				eg.Report = &r
			}
			a.Endpoints = append(a.Endpoints, eg)
		}
		alive, payable, tricky := 0, 0, false
		for _, e := range a.Endpoints {
			if e.Report == nil {
				continue
			}
			if e.Report.Probe.Alive || score.Answered(e.Report.Listing, e.Report.Probe) {
				alive++
			}
			if e.Report.Probe.Payable {
				payable++
			}
			for _, f := range e.Report.Flags {
				if strings.HasPrefix(f, "hides instructions") {
					tricky = true
				}
			}
		}
		switch {
		case tricky:
			sc = 0
			a.Flags = append(a.Flags, "an endpoint hides instructions for AI agents")
		case len(a.Endpoints) == 0:
			flag(40, "lists no web endpoint to check")
		case alive == 0:
			flag(60, "none of its endpoints answer")
		case alive < len(a.Endpoints):
			flag(15, fmt.Sprintf("%d of %d endpoints do not answer", len(a.Endpoints)-alive, len(a.Endpoints)))
		}
		if reg.X402Support && payable == 0 && len(a.Endpoints) > 0 {
			flag(25, "says it takes x402 payments, but no endpoint asks for one")
		}
		if payable == 0 {
			sc = min(sc, 80) // an A needs a payment request we could see
		}
	}
	a.Score = max(0, min(100, sc))
	a.Grade = score.GradeOf(a.Score)
	return a, nil
}
