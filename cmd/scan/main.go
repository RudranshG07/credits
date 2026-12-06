// Command scan credit-checks the paid AI agent services listed in the public
// x402 directories and writes the Credits score of each one.
//
//	go run ./cmd/scan -max 2000
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"log"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"

	"github.com/RudranshG07/some/internal/chain"
	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/score"
)

func main() {
	dirs := flag.String("dirs", "coinbase,payai", "directories to scan")
	cache := flag.String("cache", "data/directories", "where to keep downloaded directory pages (delete to refresh)")
	maxPer := flag.Int("max", 0, "max listings per directory (0 = all)")
	workers := flag.Int("workers", 96, "concurrent probes")
	out := flag.String("out", "data/scores.json", "where to write the scores")
	recheck := flag.Bool("recheck", false, "with -regrade: call every listing marked dead again, slowly, before grading")
	regrade := flag.Bool("regrade", false, "re-apply the scoring rules to the saved scan in -out, without calling any service")
	publish := flag.Bool("publish", false, "write the scan's fingerprint to the HCS topic, so the scores cannot be changed afterwards")
	flag.Parse()
	config.LoadDotenv(".env", ".env.local")
	if *regrade {
		raw, err := os.ReadFile(*out)
		if err != nil {
			log.Fatal(err)
		}
		var saved struct {
			Summary score.Summary  `json:"summary"`
			Reports []score.Report `json:"reports"`
		}
		if err := json.Unmarshal(raw, &saved); err != nil {
			log.Fatal(err)
		}
		// Saved descriptions are shortened; grade on the full listing text
		// from the cached directory pages when it is there.
		full := map[string]score.Listing{}
		for _, l := range load(context.Background(), *dirs, 0, *cache) {
			full[l.Resource] = l
		}
		for i, r := range saved.Reports {
			if l, ok := full[r.Resource]; ok {
				saved.Reports[i].Listing = l
			}
		}
		if *recheck {
			recheckDead(saved.Reports)
		}
		reports := score.Regrade(saved.Reports)
		sum := score.Summarize(reports)
		sum.Finished = saved.Summary.Finished
		finish(*out, sum, reports, *publish)
		return
	}

	ctx := context.Background()
	all := load(ctx, *dirs, *maxPer, *cache)
	slog.Info("probing", "services", len(all))

	p := &score.Prober{Client: &http.Client{Timeout: 10 * time.Second, Transport: score.IPv4Transport(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, PerHost: 3, MaxPerHost: 40}
	start := time.Now()
	reports := score.Run(ctx, all, p, *workers, func(n int) {
		slog.Info("progress", "done", n, "of", len(all), "elapsed", time.Since(start).Round(time.Second))
	})
	finish(*out, score.Summarize(reports), reports, *publish)
}

// recheckDead calls every listing whose probe failed again, one request per
// host at a time and without the failed-host shortcut, so a busy local DNS
// resolver or a brief outage does not mark a working service dead.
func recheckDead(rs []score.Report) {
	var idx []int
	for i, r := range rs {
		if !r.Probe.Alive && !r.Probe.Skipped {
			idx = append(idx, i)
		}
	}
	slog.Info("rechecking", "listings", len(idx))
	p := &score.Prober{Client: &http.Client{Timeout: 15 * time.Second, Transport: score.IPv4Transport(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, PerHost: 1, NoHostCutoff: true}
	jobs := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	revived := 0
	for w := 0; w < 32; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				pr := p.Probe(context.Background(), rs[i].Listing)
				if pr.Alive {
					mu.Lock()
					rs[i].Probe = pr
					revived++
					mu.Unlock()
				}
			}
		}()
	}
	for _, i := range idx {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	slog.Info("recheck done", "revived", revived, "still dead", len(idx)-revived)
}

// load reads the listings of every named directory, deduplicated.
func load(ctx context.Context, dirs string, maxPer int, cache string) []score.Listing {
	var all []score.Listing
	for _, name := range strings.Split(dirs, ",") {
		base, ok := score.Directories[name]
		if !ok {
			log.Fatalf("unknown directory %q", name)
		}
		ls, err := score.Fetch(ctx, name, base, maxPer, cache)
		if err != nil {
			slog.Warn("directory read stopped early", "dir", name, "err", err, "got", len(ls))
		}
		slog.Info("directory read", "dir", name, "listings", len(ls))
		all = append(all, ls...)
	}
	return score.Dedupe(all)
}

// finish writes the scores atomically, prints the summary, and optionally
// publishes the fingerprint to HCS.
func finish(out string, sum score.Summary, reports []score.Report, publish bool) {
	score.SortWorstFirst(reports)
	_ = os.MkdirAll(filepath.Dir(out), 0o755)
	tmp := out + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		log.Fatal(err)
	}
	if err := json.NewEncoder(f).Encode(map[string]any{"summary": sum, "reports": reports}); err != nil {
		log.Fatal(err)
	}
	f.Close()
	if err := os.Rename(tmp, out); err != nil {
		log.Fatal(err)
	}
	b, _ := json.MarshalIndent(sum, "", "  ")
	os.Stdout.Write(append(b, '\n'))
	if publish {
		seq, err := fingerprint(out, sum)
		if err != nil {
			log.Fatalf("publish: %v", err)
		}
		raw, _ := os.ReadFile(out)
		h := sha256.Sum256(raw)
		proof, _ := json.Marshal(map[string]any{"topic": config.Get("HCS_TOPIC", ""), "seq": seq, "sha256": hex.EncodeToString(h[:])})
		_ = os.WriteFile(out+".proof", proof, 0o644)
		slog.Info("scan fingerprint on HCS", "seq", seq)
	}
}

// fingerprint publishes the scan summary and the SHA-256 of the scores file.
func fingerprint(path string, sum score.Summary) (uint64, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	h := sha256.Sum256(raw)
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
	// Kept under one HCS chunk (1 KB): the hash pins the full file, so the
	// message only needs the headline counts.
	msg, _ := json.Marshal(map[string]any{"v": 1, "kind": "scan", "sha256": hex.EncodeToString(h[:]), "finished": sum.Finished,
		"scanned": sum.Scanned, "probed": sum.Probed, "dead": sum.Dead, "unpayable": sum.Unpayable, "hidden": sum.HiddenPrompt,
		"farmed": sum.Farmed, "farms": len(sum.Farms), "thin": sum.ThinHistory, "unused": sum.Unused, "grades": sum.Grades})
	_, seq, err := c.Publish(topic, msg)
	return seq, err
}
