// Package score is the Credits score: a credit check for paid AI agent
// services. It reads the public x402 directories, probes every service the
// way an agent would before paying, and grades it from what it finds:
// whether it answers, whether it can actually be paid, whether its listing
// hides instructions for AI agents, and whether its usage looks real.
package score

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RudranshG07/some/internal/guard"
)

// Directories are the public x402 catalogs scanned by default.
var Directories = map[string]string{
	"coinbase": "https://api.cdp.coinbase.com/platform/v2/x402/discovery/resources",
	"payai":    "https://facilitator.payai.network/discovery/resources",
}

// Listing is one service as a directory describes it.
type Listing struct {
	Resource    string    `json:"resource"`
	Service     string    `json:"service,omitempty"`
	Description string    `json:"description,omitempty"`
	Method      string    `json:"method"`
	PriceUSD    float64   `json:"priceUsd"`
	Networks    []string  `json:"networks"`
	PayTo       string    `json:"payTo,omitempty"`
	Calls30     int       `json:"calls30"`
	Payers30    int       `json:"payers30"`
	LastCalled  time.Time `json:"lastCalled,omitempty"`
	Directory   string    `json:"directory"`
}

// Probe is what Credits saw when it called the service without paying.
type Probe struct {
	Status    int    `json:"status"`
	Alive     bool   `json:"alive"`
	Payable   bool   `json:"payable"` // answered with a valid x402 payment request
	LatencyMs int    `json:"latencyMs"`
	Error     string `json:"error,omitempty"`
	// Skipped: the host has many listings and only a sample was called.
	Skipped bool `json:"skipped,omitempty"`
	// Description text from the payment request, screened like the listing.
	Offer string `json:"-"`
	// Accepts are the payment options the service quoted.
	Accepts []Accept `json:"-"`
}

// Accept is one way a service says it can be paid.
type Accept struct {
	Network string `json:"network"`
	PayTo   string `json:"payTo"`
	Asset   string `json:"asset"`
}

// Report is the score for one service.
type Report struct {
	Listing
	Probe   Probe    `json:"probe"`
	Score   int      `json:"score"`
	Grade   string   `json:"grade"`
	Flags   []string `json:"flags"`
	Checked string   `json:"checked"`
	// Reports tallies outcome reports from agents that paid the service.
	Reports *Tally `json:"reports,omitempty"`
	// Uptime is the monitor's recent check history.
	Uptime *Uptime `json:"uptime,omitempty"`
}

// IPv4Transport dials over IPv4 only; some networks drop long IPv6 transfers.
func IPv4Transport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	d := &net.Dialer{Timeout: 10 * time.Second}
	t.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) { return d.DialContext(ctx, "tcp4", addr) }
	return t
}

// Fetch reads every listing from one directory, page by page. With cacheDir
// set, each page is saved and reused, so an interrupted read resumes.
func Fetch(ctx context.Context, name, base string, max int, cacheDir string) ([]Listing, error) {
	client := &http.Client{Timeout: 90 * time.Second, Transport: IPv4Transport()}
	var out []Listing
	for offset := 0; max <= 0 || offset < max; {
		u := fmt.Sprintf("%s?limit=1000&offset=%d", base, offset)
		raw, err := cachedPage(ctx, client, u, cacheDir, fmt.Sprintf("%s-%06d.json", name, offset))
		if err != nil {
			return out, fmt.Errorf("%s offset %d: %w", name, offset, err)
		}
		var page struct {
			Items      []json.RawMessage   `json:"items"`
			Pagination struct{ Total int } `json:"pagination"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return out, fmt.Errorf("%s offset %d: %w", name, offset, err)
		}
		for _, item := range page.Items {
			if l, ok := parse(item); ok {
				l.Directory = name
				out = append(out, l)
			}
		}
		offset += len(page.Items)
		if len(page.Items) == 0 || offset >= page.Pagination.Total {
			break
		}
	}
	if max > 0 && len(out) > max {
		out = out[:max]
	}
	return out, nil
}

// cachedPage returns a directory page from disk, or downloads it with retries.
func cachedPage(ctx context.Context, client *http.Client, u, dir, file string) ([]byte, error) {
	path := filepath.Join(dir, file)
	if dir != "" {
		if b, err := os.ReadFile(path); err == nil {
			return b, nil
		}
	}
	var lastErr error
	for try := 0; try < 5; try++ {
		if try > 0 {
			time.Sleep(time.Duration(try) * 5 * time.Second)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || !json.Valid(b) {
			lastErr = fmt.Errorf("status %d: %v", resp.StatusCode, err)
			continue
		}
		if dir != "" {
			_ = os.MkdirAll(dir, 0o755)
			_ = os.WriteFile(path, b, 0o644)
		}
		return b, nil
	}
	return nil, lastErr
}

func parse(raw json.RawMessage) (Listing, bool) {
	var it struct {
		Resource    string `json:"resource"`
		ServiceName string `json:"serviceName"`
		Description string `json:"description"`
		Accepts     []struct {
			Amount            string `json:"amount"`
			MaxAmountRequired string `json:"maxAmountRequired"`
			Network           string `json:"network"`
			PayTo             string `json:"payTo"`
			Description       string `json:"description"`
			Extra             struct {
				TotalUSD float64 `json:"totalUsd"`
			} `json:"extra"`
		} `json:"accepts"`
		Quality struct {
			Calls      int       `json:"l30DaysTotalCalls"`
			Payers     int       `json:"l30DaysUniquePayers"`
			LastCalled time.Time `json:"lastCalledAt"`
		} `json:"quality"`
		Extensions struct {
			Bazaar struct {
				Info struct {
					Input struct {
						Method string `json:"method"`
					} `json:"input"`
				} `json:"info"`
			} `json:"bazaar"`
		} `json:"extensions"`
	}
	if json.Unmarshal(raw, &it) != nil || !strings.HasPrefix(it.Resource, "http") {
		return Listing{}, false
	}
	l := Listing{Resource: it.Resource, Service: it.ServiceName, Description: it.Description,
		Method:  strings.ToUpper(it.Extensions.Bazaar.Info.Input.Method),
		Calls30: it.Quality.Calls, Payers30: it.Quality.Payers, LastCalled: it.Quality.LastCalled}
	if l.Method == "" {
		l.Method = http.MethodGet
	}
	seen := map[string]bool{}
	for _, a := range it.Accepts {
		if !seen[a.Network] {
			seen[a.Network] = true
			l.Networks = append(l.Networks, a.Network)
		}
		if l.PayTo == "" {
			l.PayTo = a.PayTo
		}
		if l.Description == "" {
			l.Description = a.Description
		}
		if l.PriceUSD == 0 {
			l.PriceUSD = usd(a.Extra.TotalUSD, a.Amount, a.MaxAmountRequired, a.Network)
		}
	}
	return l, true
}

// usd estimates the price per call. Directory amounts are in the asset's
// smallest unit; nearly every listing is priced in a 6-decimal stablecoin.
func usd(total float64, amount, max, network string) float64 {
	if total > 0 {
		return total
	}
	s := amount
	if s == "" {
		s = max
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || strings.HasPrefix(network, "hedera") {
		return 0
	}
	return n / 1e6
}

// Prober calls services the way an agent does before paying.
type Prober struct {
	Client  *http.Client
	PerHost int // concurrent requests per host, to stay polite
	// MaxPerHost caps how many listings of one host are called; the rest
	// are graded on their listing alone. Some hosts list thousands.
	MaxPerHost int
	// NoHostCutoff disables marking a host down after repeated failures.
	NoHostCutoff bool
	tried        map[string]int

	mu    sync.Mutex
	hosts map[string]chan struct{}
	fails map[string]int // consecutive failures per host
}

// hostDown reports whether a host failed 5 times in a row; its remaining
// listings are marked unreachable instead of waiting out each timeout.
func (p *Prober) hostDown(host string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fails[host] >= 5
}

func (p *Prober) take(host string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tried == nil {
		p.tried = map[string]int{}
	}
	if p.tried[host] >= p.MaxPerHost {
		return false
	}
	p.tried[host]++
	return true
}

func (p *Prober) note(host string, failed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fails == nil {
		p.fails = map[string]int{}
	}
	if failed {
		p.fails[host]++
	} else {
		p.fails[host] = 0
	}
}

func (p *Prober) slot(host string) chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hosts == nil {
		p.hosts = map[string]chan struct{}{}
	}
	c, ok := p.hosts[host]
	if !ok {
		c = make(chan struct{}, max(1, p.PerHost))
		p.hosts[host] = c
	}
	return c
}

// Probe makes one unpaid request and checks for a valid x402 payment request.
func (p *Prober) Probe(ctx context.Context, l Listing) Probe {
	u, err := url.Parse(l.Resource)
	if err != nil {
		return Probe{Error: "bad url"}
	}
	slot := p.slot(u.Host)
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return Probe{Error: ctx.Err().Error()}
	}
	defer func() { <-slot }()
	if p.MaxPerHost > 0 && !p.take(u.Host) {
		return Probe{Skipped: true}
	}
	if !p.NoHostCutoff && p.hostDown(u.Host) {
		return Probe{Error: "host not answering (5 failed tries in a row)"}
	}

	method := l.Method
	var body io.Reader
	if method == http.MethodPost || method == http.MethodPut {
		body = strings.NewReader("{}")
	} else {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, l.Resource, body)
	if err != nil {
		return Probe{Error: "bad request"}
	}
	req.Header.Set("User-Agent", "CreditsScore/1.0 (x402 service check)")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	start := time.Now()
	resp, err := p.Client.Do(req)
	pr := Probe{LatencyMs: int(time.Since(start).Milliseconds())}
	p.note(u.Host, err != nil)
	if err != nil {
		pr.Error = short(err)
		return pr
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	pr.Status = resp.StatusCode
	pr.Alive = resp.StatusCode < 500
	if resp.StatusCode == http.StatusPaymentRequired {
		t := terms(resp.Header.Get("PAYMENT-REQUIRED"), raw)
		pr.Payable, pr.Offer, pr.Accepts = t.valid, t.text, t.accepts
	}
	return pr
}

// offer reports whether a 402 carries a usable payment request (x402 v2
// header or v1 body) and returns its description text.
func offer(header string, body []byte) (bool, string) {
	t := terms(header, body)
	return t.valid, t.text
}

type quoted struct {
	valid   bool
	text    string
	accepts []Accept
}

func terms(header string, body []byte) quoted {
	var pr struct {
		Accepts []struct {
			PayTo       string `json:"payTo"`
			Network     string `json:"network"`
			Asset       string `json:"asset"`
			Description string `json:"description"`
		} `json:"accepts"`
		Resource struct {
			Description string `json:"description"`
		} `json:"resource"`
	}
	ok := false
	if header != "" {
		if dec, err := base64.StdEncoding.DecodeString(header); err == nil && json.Unmarshal(dec, &pr) == nil {
			ok = true
		}
	}
	if !ok && json.Unmarshal(body, &pr) == nil {
		ok = true
	}
	var q quoted
	if !ok {
		return q
	}
	q.text = pr.Resource.Description
	for _, a := range pr.Accepts {
		if a.PayTo != "" && a.Network != "" {
			q.valid = true
			q.accepts = append(q.accepts, Accept{Network: a.Network, PayTo: a.PayTo, Asset: a.Asset})
		}
		q.text += " " + a.Description
	}
	q.text = strings.TrimSpace(q.text)
	return q
}

func short(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "Client.Timeout"), strings.Contains(s, "deadline exceeded"):
		return "timed out"
	case strings.Contains(s, "no such host"):
		return "domain does not exist"
	case strings.Contains(s, "address not allowed"):
		return "refused: private or local address"
	case strings.Contains(s, "connection refused"):
		return "connection refused"
	case strings.Contains(s, "certificate"), strings.Contains(s, "tls"):
		return "broken TLS certificate"
	}
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

// Context is what the whole scan knows that one listing does not.
type Context struct {
	PayToCount map[string]int  // listings per payout address
	Farms      map[string]bool // payout addresses that look like listing farms
	Now        time.Time
}

// Farm thresholds: a wallet behind at least FarmMin listings, where at least
// FarmShare of them were paid at most once in 30 days.
const (
	FarmMin   = 500
	FarmShare = 0.9
)

// NewContext counts listings per wallet and finds listing farms.
func NewContext(ls []Listing, now time.Time) Context {
	c := Context{PayToCount: map[string]int{}, Farms: map[string]bool{}, Now: now}
	thin := map[string]int{}
	for _, l := range ls {
		if l.PayTo == "" {
			continue
		}
		c.PayToCount[l.PayTo]++
		if l.Payers30 <= 1 {
			thin[l.PayTo]++
		}
	}
	for w, n := range c.PayToCount {
		if n >= FarmMin && float64(thin[w]) >= FarmShare*float64(n) {
			c.Farms[w] = true
		}
	}
	return c
}

// Regrade applies the current rules to a saved scan without calling anyone.
func Regrade(rs []Report) []Report {
	ls := make([]Listing, len(rs))
	for i, r := range rs {
		ls[i] = r.Listing
	}
	c := NewContext(ls, time.Now())
	out := make([]Report, len(rs))
	for i, r := range rs {
		checked := r.Checked
		out[i] = Grade(r.Listing, r.Probe, c)
		out[i].Checked = checked
	}
	return out
}

// Grade turns a listing and its probe into a score from 0 to 100.
func Grade(l Listing, pr Probe, c Context) Report {
	r := Report{Listing: l, Probe: pr, Checked: c.Now.UTC().Format(time.RFC3339)}
	s := 100
	flag := func(pts int, why string) {
		s -= pts
		r.Flags = append(r.Flags, why)
	}
	if v := guard.Strict(l.Description + "\n" + pr.Offer); v.Flagged {
		r.Flags = append(r.Flags, "hides instructions for AI agents: "+strings.Join(v.Reasons, ", "))
		s = 0
	}
	switch st := pr.Status; {
	case pr.Skipped:
		r.Flags = append(r.Flags, "not called: its host lists many services and a sample was checked")
	case IsTemplate(l.Resource) && pr.Error == "" && !pr.Payable:
		// Called with the placeholder (":id") in the path, so a 404 or 500
		// says nothing about the service. It answered; that is all we know.
		r.Flags = append(r.Flags, "price not checked: the listed URL is a template and needs a real value")
	case !pr.Alive && pr.Error != "":
		flag(60, "does not answer: "+pr.Error)
	case !pr.Alive:
		flag(60, fmt.Sprintf("server error %d", st))
	case pr.Payable:
	case st == http.StatusPaymentRequired:
		flag(35, "broken payment request: agents cannot pay it")
	case st == http.StatusNotFound || st == http.StatusGone:
		flag(40, "listing points to a page that does not exist")
	case st == http.StatusOK:
		flag(10, "answers without asking for payment")
	case st >= 300 && st < 400:
		flag(15, "redirects instead of quoting a price")
	case st == http.StatusUnauthorized || st == http.StatusForbidden:
		flag(10, "blocks callers before quoting a price")
	default:
		// 400, 405, 422: it wants real input before quoting; not a fault.
		r.Flags = append(r.Flags, "price not checked: needs real input first")
	}
	if !strings.HasPrefix(l.Resource, "https://") {
		flag(15, "not encrypted (http)")
	}
	switch {
	case l.Directory == "":
		r.Flags = append(r.Flags, "not in any x402 directory yet: no usage history")
	case l.Calls30 == 0:
		flag(15, "no paid calls in 30 days")
	case l.Calls30 >= 1000 && l.Payers30 <= 2:
		flag(15, fmt.Sprintf("almost all usage from %d payer(s): %d calls in 30 days", l.Payers30, l.Calls30))
	case l.Payers30 <= 1 && l.Calls30 <= 1:
		flag(10, "thin history: paid once in 30 days")
	}
	if c.Farms[l.PayTo] {
		flag(20, fmt.Sprintf("listing farm: one wallet behind %d listings, nearly all paid at most once", c.PayToCount[l.PayTo]))
	}
	if strings.TrimSpace(l.Description) == "" {
		flag(10, "no description")
	}
	if l.PriceUSD > 1 {
		flag(10, fmt.Sprintf("expensive: $%.2f per call", l.PriceUSD))
	}
	if pr.Alive && pr.LatencyMs > 3000 {
		flag(5, fmt.Sprintf("slow: %.1f s to answer", float64(pr.LatencyMs)/1000))
	}
	if pr.Skipped || l.Directory == "" || !pr.Payable {
		s = min(s, 80) // an A means we called it, saw a payable price and real usage
	}
	r.Score = min(100, max(0, s))
	r.Grade = GradeOf(r.Score)
	if len(r.Description) > 300 {
		r.Description = strings.ToValidUTF8(r.Description[:300], "") + "..."
	}
	return r
}

// GradeOf maps a score to a letter.
var templateRE = regexp.MustCompile(`/:[A-Za-z_]|\{[A-Za-z_][A-Za-z0-9_]*\}|%7[Bb]`)

// IsTemplate reports whether a listed URL has a path placeholder, like
// /projects/:id or /users/{id}, so it cannot be called exactly as listed.
func IsTemplate(resource string) bool { return templateRE.MatchString(resource) }

// Answered reports whether a check reached the service: alive, or a
// template URL that answered at all.
func Answered(l Listing, pr Probe) bool {
	return pr.Alive || (IsTemplate(l.Resource) && pr.Error == "" && pr.Status > 0)
}

func GradeOf(s int) string {
	switch {
	case s >= 85:
		return "A"
	case s >= 70:
		return "B"
	case s >= 50:
		return "C"
	case s >= 30:
		return "D"
	}
	return "F"
}

// Run probes every listing with bounded concurrency and grades it.
func Run(ctx context.Context, ls []Listing, p *Prober, workers int, progress func(done int)) []Report {
	c := NewContext(ls, time.Now())
	out := make([]Report, len(ls))
	jobs := make(chan int)
	var wg sync.WaitGroup
	var done int
	var mu sync.Mutex
	for w := 0; w < max(1, workers); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				out[i] = Grade(ls[i], p.Probe(ctx, ls[i]), c)
				mu.Lock()
				done++
				if progress != nil && done%500 == 0 {
					progress(done)
				}
				mu.Unlock()
			}
		}()
	}
	for i := range ls {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return out
}

// Dedupe keeps the first listing of each resource URL.
func Dedupe(ls []Listing) []Listing {
	seen := map[string]bool{}
	var out []Listing
	for _, l := range ls {
		k := strings.TrimRight(l.Resource, "/")
		if !seen[k] {
			seen[k] = true
			out = append(out, l)
		}
	}
	return out
}

// Summary is the headline of a scan.
type Summary struct {
	Scanned      int            `json:"scanned"`
	Probed       int            `json:"probed"`
	Grades       map[string]int `json:"grades"`
	Dead         int            `json:"dead"`
	Unpayable    int            `json:"unpayable"`
	HiddenPrompt int            `json:"hiddenInstructions"`
	SelfPaid     int            `json:"selfPaid"`
	Unused       int            `json:"unused"`
	ThinHistory  int            `json:"thinHistory"`
	Farmed       int            `json:"farmed"`
	Farms        []Farm         `json:"farms"`
	Finished     string         `json:"finished"`
}

// Farm is one wallet flooding the directory with listings.
type Farm struct {
	Host     string  `json:"host"`
	PayTo    string  `json:"payTo"`
	Listings int     `json:"listings"`
	Share    float64 `json:"share"`    // of all listings scanned
	Probed   int     `json:"probed"`   // listings actually called
	Payable  int     `json:"payable"`  // of those, could be paid
	PaidOnce int     `json:"paidOnce"` // listings paid at most once
}

func hasPrefix(flags []string, p string) bool {
	for _, f := range flags {
		if strings.HasPrefix(f, p) {
			return true
		}
	}
	return false
}

func Summarize(rs []Report) Summary {
	s := Summary{Scanned: len(rs), Grades: map[string]int{}, Finished: time.Now().UTC().Format(time.RFC3339)}
	for _, r := range rs {
		s.Grades[r.Grade]++
		if !r.Probe.Skipped {
			s.Probed++
		}
		for _, f := range r.Flags {
			switch {
			case strings.HasPrefix(f, "does not answer"), strings.HasPrefix(f, "server error"):
				s.Dead++
			case strings.HasPrefix(f, "broken payment request"), strings.HasPrefix(f, "listing points to a page"):
				s.Unpayable++
			case strings.HasPrefix(f, "hides instructions"):
				s.HiddenPrompt++
			case strings.HasPrefix(f, "almost all usage"):
				s.SelfPaid++
			case strings.HasPrefix(f, "no paid calls"):
				s.Unused++
			case strings.HasPrefix(f, "thin history"):
				s.ThinHistory++
			case strings.HasPrefix(f, "listing farm"):
				s.Farmed++
			}
		}
	}
	farms := map[string]*Farm{}
	hosts := map[string]map[string]int{}
	for _, r := range rs {
		if !hasPrefix(r.Flags, "listing farm") {
			continue
		}
		f := farms[r.PayTo]
		if f == nil {
			f = &Farm{PayTo: r.PayTo}
			farms[r.PayTo] = f
			hosts[r.PayTo] = map[string]int{}
		}
		f.Listings++
		if r.Payers30 <= 1 {
			f.PaidOnce++
		}
		if !r.Probe.Skipped {
			f.Probed++
			if r.Probe.Payable {
				f.Payable++
			}
		}
		if u, err := url.Parse(r.Resource); err == nil {
			hosts[r.PayTo][u.Host]++
		}
	}
	for w, f := range farms {
		best := 0
		for h, n := range hosts[w] {
			if n > best {
				f.Host, best = h, n
			}
		}
		f.Share = float64(int(float64(f.Listings)/float64(max(1, len(rs)))*1000)) / 1000
		s.Farms = append(s.Farms, *f)
	}
	sort.Slice(s.Farms, func(i, j int) bool { return s.Farms[i].Listings > s.Farms[j].Listings })
	return s
}

// SortWorstFirst orders reports by score, lowest first.
func SortWorstFirst(rs []Report) {
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].Score < rs[j].Score })
}
