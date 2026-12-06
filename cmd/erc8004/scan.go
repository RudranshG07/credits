package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"
	"math/big"
	"math/rand"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RudranshG07/some/internal/chain"
	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/erc8004"
	"github.com/RudranshG07/some/internal/score"
)

// ScanSummary is what a random sample of the ERC-8004 registry on Base looks like.
type ScanSummary struct {
	Time          time.Time      `json:"time"`
	Registry      string         `json:"registry"`
	Registered    int64          `json:"registered"` // highest agent id that exists
	Seed          int64          `json:"seed"`
	Sampled       int            `json:"sampled"`
	URIKinds      map[string]int `json:"uriKinds"`      // data, ipfs, https, http, none, other
	Readable      int            `json:"readable"`      // registration file could be read and parsed
	WithEndpoints int            `json:"withEndpoints"` // lists at least one web endpoint
	AnyAnswers    int            `json:"anyAnswers"`    // at least one endpoint answers
	AllAnswer     int            `json:"allAnswer"`     // every listed endpoint answers
	ClaimsX402    int            `json:"claimsX402"`    // registration says x402Support
	Payable       int            `json:"payable"`       // an endpoint really asks for an x402 payment
	ClaimsNotPaid int            `json:"claimsNotPaid"` // says x402 but nothing asks for a payment
	HidesInstr    int            `json:"hidesInstructions"`
	Grades        map[string]int `json:"grades"`
	ReadFailures  map[string]int `json:"readFailures"`
	Hosts         map[string]int `json:"hosts"`      // where registration files live, top 15
	NotChecked    int            `json:"notChecked"` // gateway refused us; left out of every count above
}

type scanFile struct {
	Summary ScanSummary           `json:"summary"`
	Agents  []erc8004.AgentReport `json:"agents"`
}

// highestID finds the largest agent id that has an owner, assuming ids are
// handed out in order.
func highestID(ctx context.Context, c *erc8004.Client) (int64, error) {
	exists := func(n int64) bool { _, err := c.Owner(ctx, big.NewInt(n)); return err == nil }
	if !exists(1) {
		return 0, fmt.Errorf("agent 1 not found: RPC down?")
	}
	lo, hi := int64(1), int64(2)
	for exists(hi) {
		lo, hi = hi, hi*2
	}
	for hi-lo > 1 {
		m := (lo + hi) / 2
		if exists(m) {
			lo = m
		} else {
			hi = m
		}
	}
	return lo, nil
}

func uriKind(u string) string {
	switch {
	case u == "":
		return "none"
	case strings.HasPrefix(u, "data:"):
		return "data"
	case strings.HasPrefix(u, "ipfs://"):
		return "ipfs"
	case strings.HasPrefix(u, "https://"):
		return "https"
	case strings.HasPrefix(u, "http://"):
		return "http"
	}
	return "other"
}

func readFailure(flag string) string {
	f := strings.ToLower(flag)
	switch {
	case strings.Contains(f, "empty") || strings.Contains(f, "no uri"):
		return "no file set"
	case strings.Contains(f, "json") || strings.Contains(f, "invalid character") || strings.Contains(f, "unexpected"):
		return "not valid JSON"
	case strings.Contains(f, "404") || strings.Contains(f, "status"):
		return "file not found"
	case strings.Contains(f, "timeout") || strings.Contains(f, "deadline"):
		return "timed out"
	}
	return "unreachable"
}

func scan(c *erc8004.Client, n int, seed int64, publish bool) error {
	ctx := context.Background()
	top, err := highestID(ctx, c)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "registry holds %d agents; grading %d at random (seed %d)\n", top, n, seed)
	rng := rand.New(rand.NewSource(seed))
	ids := map[int64]bool{}
	for len(ids) < n && int64(len(ids)) < top {
		ids[1+rng.Int63n(top)] = true
	}
	store := &score.Store{Path: config.Get("SCORES_PATH", "data/scores.json"), Prober: score.NewLiveProber()}
	var (
		mu  sync.Mutex
		out []erc8004.AgentReport
		wg  sync.WaitGroup
		sem = make(chan struct{}, 12)
	)
	done, notChecked := 0, 0
	for id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func(id int64) {
			defer wg.Done()
			defer func() { <-sem }()
			actx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			r, err := erc8004.GradeAgent(actx, c, store.Check, big.NewInt(id))
			mu.Lock()
			defer mu.Unlock()
			done++
			if err != nil {
				fmt.Fprintf(os.Stderr, "  %d: %v\n", id, err)
				notChecked++
				return
			}
			out = append(out, r)
			if done%25 == 0 {
				fmt.Fprintf(os.Stderr, "  %d/%d\n", done, len(ids))
			}
		}(id)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool {
		a, _ := new(big.Int).SetString(out[i].AgentID, 10)
		b, _ := new(big.Int).SetString(out[j].AgentID, 10)
		return a.Cmp(b) < 0
	})
	s := ScanSummary{Time: time.Now().UTC(), Registry: erc8004.RegistryID(erc8004.BaseChainID), Registered: top, Seed: seed, Sampled: len(out),
		URIKinds: map[string]int{}, Grades: map[string]int{}, ReadFailures: map[string]int{}, Hosts: map[string]int{}, NotChecked: notChecked}
	hosts := map[string]int{}
	for _, a := range out {
		h := uriKind(a.URI)
		if u, err := url.Parse(a.URI); err == nil && (h == "https" || h == "http") {
			h = strings.TrimPrefix(u.Hostname(), "www.")
			if strings.Contains(a.URI, "/ipfs/") {
				h = "IPFS"
			}
		} else if h == "ipfs" {
			h = "IPFS"
		} else {
			h += " URI"
		}
		hosts[h]++
	}
	type kv struct {
		k string
		v int
	}
	var hl []kv
	for k, v := range hosts {
		hl = append(hl, kv{k, v})
	}
	sort.Slice(hl, func(i, j int) bool { return hl[i].v > hl[j].v || hl[i].v == hl[j].v && hl[i].k < hl[j].k })
	for i, x := range hl {
		if i < 15 {
			s.Hosts[x.k] = x.v
		}
	}
	for _, a := range out {
		s.URIKinds[uriKind(a.URI)]++
		s.Grades[a.Grade]++
		if a.Registration == nil {
			why := "unreachable"
			if len(a.Flags) > 0 {
				why = readFailure(a.Flags[0])
			}
			if a.URI == "" {
				why = "no file set"
			}
			s.ReadFailures[why]++
			continue
		}
		s.Readable++
		if a.Registration.X402Support {
			s.ClaimsX402++
		}
		if len(a.Endpoints) == 0 {
			continue
		}
		s.WithEndpoints++
		alive, payable := 0, false
		for _, e := range a.Endpoints {
			if e.Report == nil {
				continue
			}
			if e.Report.Probe.Alive || score.Answered(e.Report.Listing, e.Report.Probe) {
				alive++
			}
			payable = payable || e.Report.Probe.Payable
		}
		if alive > 0 {
			s.AnyAnswers++
		}
		if alive == len(a.Endpoints) {
			s.AllAnswer++
		}
		if payable {
			s.Payable++
		} else if a.Registration.X402Support {
			s.ClaimsNotPaid++
		}
		for _, f := range a.Flags {
			if strings.Contains(f, "hides instructions") {
				s.HidesInstr++
				break
			}
		}
	}
	path := config.Get("AGENT_SCAN_PATH", "data/agents-scan.json")
	b, _ := json.MarshalIndent(scanFile{Summary: s, Agents: out}, "", " ")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return err
	}
	if publish {
		h := sha256.Sum256(b)
		seq, err := fingerprint(h[:], s)
		if err != nil {
			return fmt.Errorf("publish: %w", err)
		}
		proof, _ := json.Marshal(map[string]any{"topic": config.Get("HCS_TOPIC", ""), "seq": seq, "sha256": hex.EncodeToString(h[:])})
		_ = os.WriteFile(path+".proof", proof, 0o644)
		fmt.Fprintln(os.Stderr, "fingerprint on Hedera, message", seq)
	}
	sb, _ := json.MarshalIndent(s, "", "  ")
	fmt.Println(string(sb))
	fmt.Fprintln(os.Stderr, "wrote", path)
	return nil
}

// fingerprint publishes the headline counts and the file's SHA-256 to the
// Credits HCS topic, so the sample cannot be quietly changed later.
func fingerprint(sum []byte, s ScanSummary) (uint64, error) {
	op, err := chain.ParseAccount(config.Get("CREDITS_ID", ""), config.Get("CREDITS_KEY", ""))
	if err != nil {
		return 0, err
	}
	c, err := chain.New(config.Get("HEDERA_NETWORK", "testnet"), op)
	if err != nil {
		return 0, err
	}
	topic, err := hiero.TopicIDFromString(config.Get("HCS_TOPIC", ""))
	if err != nil {
		return 0, err
	}
	msg, _ := json.Marshal(map[string]any{"v": 1, "kind": "erc8004-scan", "sha256": hex.EncodeToString(sum), "time": s.Time,
		"registry": s.Registry, "registered": s.Registered, "seed": s.Seed, "sampled": s.Sampled, "readable": s.Readable,
		"anyAnswers": s.AnyAnswers, "claimsX402": s.ClaimsX402, "payable": s.Payable, "grades": s.Grades})
	_, seq, err := c.Publish(topic, msg)
	return seq, err
}
