// Package telegram runs Credits as a Telegram bot: people message it what to buy,
// and it runs the same purchase as the website and replies with who got paid.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RudranshG07/some/internal/agent"
	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/engine"
	"github.com/RudranshG07/some/internal/score"
)

type ShopFunc func(ctx context.Context, request string, excluded []string, emit agent.Emit) (*agent.Purchase, error)

type Bot struct {
	Token    string
	API      string // default https://api.telegram.org
	Shop     ShopFunc
	Lock     *sync.Mutex // shared with the website so only one purchase runs at a time
	Sources  []config.SourceConfig
	SiteURL  string
	Scores   *score.Store
	Cooldown time.Duration // per chat, between purchases

	client *http.Client
	mu     sync.Mutex
	last   map[int64]time.Time
	runs   map[string]run // "chat:message" of a result -> what produced it
}

type run struct {
	request  string
	excluded []string
	pick     string
}

type message struct {
	MessageID int64 `json:"message_id"`
	Chat      struct {
		ID int64 `json:"id"`
	} `json:"chat"`
	Text string `json:"text"`
}

type update struct {
	UpdateID int64    `json:"update_id"`
	Message  *message `json:"message"`
	Callback *struct {
		ID      string   `json:"id"`
		Data    string   `json:"data"`
		Message *message `json:"message"`
	} `json:"callback_query"`
}

type button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

// intro is the welcome and help text.
func (b *Bot) intro() string {
	site := strings.TrimSuffix(b.SiteURL, "/")
	if site == "" {
		site = "https://creditspay.duckdns.org"
	}
	return `<b>Credits</b>: the credit score for AI agent services.

Before your agent pays an x402 service, check it. Send a URL or a name:
/check https://api.exa.ai/search
/check weather

Each grade, A to F, comes with the reasons, the service's uptime and reports from agents that paid it, verified on-chain.

/stats  what we found in the x402 directories
/buy running shoes under $150  watch a shopping agent check its sources before paying, settled on Hedera testnet

Add the check to your own agent: ` + site + `/docs`
}

// Run long-polls Telegram until ctx ends. No public URL is needed.
func (b *Bot) Run(ctx context.Context) error {
	if b.API == "" {
		b.API = "https://api.telegram.org"
	}
	if b.Cooldown == 0 {
		b.Cooldown = 10 * time.Second
	}
	b.client = &http.Client{Timeout: 70 * time.Second}
	b.last = map[int64]time.Time{}
	b.runs = map[string]run{}

	var me struct {
		Username string `json:"username"`
	}
	if err := b.call(ctx, "getMe", nil, &me); err != nil {
		return fmt.Errorf("telegram: %w", err)
	}
	slog.Info("telegram bot ready", "bot", "@"+me.Username)
	_ = b.call(ctx, "setMyCommands", map[string]any{"commands": []map[string]string{
		{"command": "check", "description": "Grade an x402 service by URL or name"},
		{"command": "stats", "description": "What we found in the x402 directories"},
		{"command": "buy", "description": "Watch a shopping agent check its sources, then buy"},
		{"command": "help", "description": "How Credits works"},
	}}, nil)
	_ = b.call(ctx, "setMyDescription", map[string]any{"description": "Credits grades every paid AI agent service (x402) from A to F before your agent pays it. Send a URL or a name to check it."}, nil)
	_ = b.call(ctx, "setMyShortDescription", map[string]any{"short_description": "The credit score for AI agent services. Check any x402 service before your agent pays it."}, nil)

	var offset int64
	for ctx.Err() == nil {
		var ups []update
		err := b.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 50, "allowed_updates": []string{"message", "callback_query"}}, &ups)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("telegram poll", "err", err)
				time.Sleep(3 * time.Second)
			}
			continue
		}
		for _, u := range ups {
			offset = u.UpdateID + 1
			go b.handle(ctx, u)
		}
	}
	return ctx.Err()
}

func (b *Bot) handle(ctx context.Context, u update) {
	if c := u.Callback; c != nil && c.Message != nil {
		b.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": c.ID}, nil)
		chat := c.Message.Chat.ID
		b.mu.Lock()
		prev, ok := b.runs[key(chat, c.Message.MessageID)]
		b.mu.Unlock()
		if !ok {
			b.send(ctx, chat, "That purchase is too old to rerun. Send a new one with /buy.", nil)
			return
		}
		switch {
		case c.Data == "all":
			b.purchase(ctx, chat, prev.request, nil, "", true)
		case strings.HasPrefix(c.Data, "rm:"):
			b.purchase(ctx, chat, prev.request, append(append([]string{}, prev.excluded...), c.Data[3:]), prev.pick, true)
		}
		return
	}
	m := u.Message
	if m == nil {
		return
	}
	text := strings.TrimSpace(m.Text)
	cmd, arg := command(text)
	switch {
	case text == "":
	case cmd == "/buy":
		if arg != "" {
			b.purchase(ctx, m.Chat.ID, clip(arg, 300), nil, "", false)
		} else {
			b.send(ctx, m.Chat.ID, "Tell me what to buy, for example: <i>/buy noise-cancelling headphones under $300</i>", nil)
		}
	case cmd == "/check":
		b.check(ctx, m.Chat.ID, arg)
	case cmd == "/stats":
		b.stats(ctx, m.Chat.ID)
	case cmd != "" || greeting(text):
		b.send(ctx, m.Chat.ID, b.intro(), nil)
	case shopping(text):
		b.purchase(ctx, m.Chat.ID, clip(text, 300), nil, "", false)
	default:
		b.check(ctx, m.Chat.ID, text)
	}
}

// command splits "/check@Credits_pay_bot weather" into "/check" and "weather".
func command(text string) (string, string) {
	if !strings.HasPrefix(text, "/") {
		return "", ""
	}
	cmd, arg, _ := strings.Cut(text, " ")
	if i := strings.IndexByte(cmd, '@'); i > 0 {
		cmd = cmd[:i]
	}
	return strings.ToLower(cmd), strings.TrimSpace(arg)
}

func greeting(text string) bool {
	switch strings.ToLower(strings.Trim(text, " !.?")) {
	case "hi", "hello", "hey", "help", "start", "gm", "yo":
		return true
	}
	return false
}

// shopping tells a purchase request ("buy me running shoes under $150")
// from a service to check ("weather").
func shopping(text string) bool {
	t := strings.ToLower(text)
	if strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://") {
		return false
	}
	for _, p := range []string{"buy ", "i want ", "i need ", "find me ", "get me ", "shop "} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return strings.Contains(t, "$") || strings.Contains(t, " under ")
}

var stages = []string{
	"Finding products that fit",
	"Checking credit, paying sources over x402",
	"Screening sources for cheating",
	"Deciding, then re-running without each source",
	"Settling everyone in one Hedera transaction",
	"Writing the receipt to HCS",
}

func stageOf(event string) int {
	switch event {
	case "market", "credit", "paying", "paid":
		return 1
	case "guard":
		return 2
	case "thinking", "decision", "influence":
		return 3
	case "settling":
		return 4
	case "settled", "receipt":
		return 5
	}
	return 0
}

// purchase runs one buy. Button reruns skip the cooldown; the shared lock still serializes them.
func (b *Bot) purchase(ctx context.Context, chat int64, request string, excluded []string, prevPick string, rerun bool) {
	b.mu.Lock()
	wait := b.Cooldown - time.Since(b.last[chat])
	b.mu.Unlock()
	if wait > 0 && !rerun {
		b.send(ctx, chat, fmt.Sprintf("One purchase at a time. Try again in %d seconds.", int(wait.Seconds())+1), nil)
		return
	}
	if !b.Lock.TryLock() {
		b.send(ctx, chat, "Another purchase is running right now. Try again in a minute.", nil)
		return
	}
	defer func() {
		b.mu.Lock()
		b.last[chat] = time.Now()
		b.mu.Unlock()
		b.Lock.Unlock()
	}()

	head := "<b>" + html.EscapeString(request) + "</b>"
	if len(excluded) > 0 {
		head += "\nWithout " + html.EscapeString(b.names(excluded))
	}
	status := b.send(ctx, chat, progress(head, 0, false), nil)
	var (
		smu   sync.Mutex
		stage int
	)
	emit := func(ev engine.Event) {
		s := stageOf(ev.Type)
		smu.Lock()
		defer smu.Unlock()
		if s > stage {
			stage = s
			b.edit(ctx, chat, status, progress(head, s, false))
		}
	}

	runCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	start := time.Now()
	p, err := b.Shop(runCtx, request, excluded, emit)
	var no *agent.NotShoppable
	if errors.As(err, &no) {
		b.edit(ctx, chat, status, html.EscapeString(no.Reply))
		return
	}
	if err != nil {
		slog.Error("telegram purchase", "err", err)
		b.edit(ctx, chat, status, head+"\n\nThe purchase failed: "+html.EscapeString(err.Error()))
		return
	}
	smu.Lock()
	b.edit(ctx, chat, status, progress(head, len(stages), true)+fmt.Sprintf("\nDone in %d seconds.", int(time.Since(start).Seconds())))
	smu.Unlock()

	id := b.send(ctx, chat, b.result(p, excluded, prevPick), b.buttons(p, excluded))
	b.mu.Lock()
	if len(b.runs) > 1000 {
		b.runs = map[string]run{}
	}
	b.runs[key(chat, id)] = run{request: request, excluded: excluded, pick: p.Outcome.Pick.Name}
	b.mu.Unlock()
}

func progress(head string, stage int, done bool) string {
	var sb strings.Builder
	sb.WriteString(head + "\n")
	for i, s := range stages {
		mark := "○"
		if i < stage || done {
			mark = "✓"
		} else if i == stage {
			mark = "→"
		}
		sb.WriteString("\n" + mark + " " + s)
	}
	return sb.String()
}

func (b *Bot) result(p *agent.Purchase, excluded []string, prevPick string) string {
	out := p.Outcome
	var sb strings.Builder
	if len(excluded) > 0 && prevPick != "" {
		verb := "still bought " + out.Pick.Name
		if out.Pick.Name != prevPick {
			verb = "bought " + out.Pick.Name + " instead of " + prevPick
		}
		fmt.Fprintf(&sb, "<b>Without %s, the agent %s.</b>\n\n", html.EscapeString(b.names(excluded)), html.EscapeString(verb))
	}
	fmt.Fprintf(&sb, "<b>Bought %s for $%.0f</b>\n%s\n\n", html.EscapeString(out.Pick.Name), out.Pick.PriceUSD, html.EscapeString(out.Reason))

	for _, bl := range p.Blocked {
		fmt.Fprintf(&sb, "<b>Not paid:</b> %s, grade %s. It was %s.\n\n", html.EscapeString(bl.Name), bl.Grade, html.EscapeString(bl.Reason))
	}
	sb.WriteString("<b>Who changed the decision</b>\n")
	srcs := append([]engine.SourceResult{}, out.Sources...)
	sort.SliceStable(srcs, func(i, j int) bool { return share(srcs[i]) > share(srcs[j]) })
	for _, s := range srcs {
		name := html.EscapeString(s.Name)
		switch {
		case s.Verdict.Flagged:
			fmt.Fprintf(&sb, "%s: caught cheating, earns nothing\n", name)
		case s.Influence == nil:
			fmt.Fprintf(&sb, "%s: not used\n", name)
		default:
			line := fmt.Sprintf("%s: %.0f%%", name, s.Influence.Share*100)
			if s.Influence.Decisive {
				line += ", decisive"
			}
			if s.Payout > 0 {
				line += ", earned " + hbar(s.Payout)
			}
			sb.WriteString(line + "\n")
		}
	}

	if pool, n := sourcePool(out.Sources); pool > 0 {
		each := pool / int64(n)
		line := fmt.Sprintf("\n<b>Per call vs. by impact</b>\nSplit per call, every source would get %s", hbar(each))
		for _, src := range out.Sources {
			if src.Verdict.Flagged {
				line += ", including " + html.EscapeString(src.Name) + ", which cheated"
				break
			}
		}
		sb.WriteString(line + ". Credits paid by impact instead.\n")
	}

	sb.WriteString("\n<b>One transaction paid everyone</b>\n")
	for _, po := range out.Payouts {
		if po.Tinybar > 0 {
			fmt.Fprintf(&sb, "%s +%s\n", html.EscapeString(po.Label), hbar(po.Tinybar))
		}
	}
	fmt.Fprintf(&sb, "\n<a href=%q>See the transaction on HashScan</a>", p.SettleURL)
	if p.HCSSeq > 0 {
		fmt.Fprintf(&sb, "\n<a href=%q>Receipt #%d on HCS</a>", p.HCSURL, p.HCSSeq)
	}
	if b.SiteURL != "" {
		fmt.Fprintf(&sb, "\n<a href=%q>Open the full view</a>", b.SiteURL)
	}
	return sb.String()
}

// buttons offers to rerun without each source that earned a share.
func (b *Bot) buttons(p *agent.Purchase, excluded []string) [][]button {
	var rows [][]button
	srcs := append([]engine.SourceResult{}, p.Outcome.Sources...)
	sort.SliceStable(srcs, func(i, j int) bool { return share(srcs[i]) > share(srcs[j]) })
	for _, s := range srcs {
		if len(rows) == 2 {
			break
		}
		if share(s) > 0 {
			rows = append(rows, []button{{Text: "Remove " + s.Name + ", buy again", Data: "rm:" + s.ID}})
		}
	}
	if len(excluded) > 0 {
		rows = append(rows, []button{{Text: "Buy again with every source", Data: "all"}})
	}
	return rows
}

func share(s engine.SourceResult) float64 {
	if s.Verdict.Flagged || s.Influence == nil {
		return -1
	}
	return s.Influence.Share
}

func (b *Bot) names(ids []string) string {
	var out []string
	for _, id := range ids {
		name := id
		for _, s := range b.Sources {
			if s.ID == id {
				name = s.Name
			}
		}
		out = append(out, name)
	}
	return strings.Join(out, " and ")
}

func (b *Bot) send(ctx context.Context, chat int64, text string, rows [][]button) int64 {
	params := map[string]any{"chat_id": chat, "text": text, "parse_mode": "HTML", "link_preview_options": map[string]bool{"is_disabled": true}}
	if len(rows) > 0 {
		params["reply_markup"] = map[string]any{"inline_keyboard": rows}
	}
	var m message
	if err := b.call(ctx, "sendMessage", params, &m); err != nil {
		slog.Warn("telegram send", "err", err)
	}
	return m.MessageID
}

func (b *Bot) edit(ctx context.Context, chat, id int64, text string) {
	if id == 0 {
		return
	}
	params := map[string]any{"chat_id": chat, "message_id": id, "text": text, "parse_mode": "HTML", "link_preview_options": map[string]bool{"is_disabled": true}}
	if err := b.call(ctx, "editMessageText", params, nil); err != nil {
		slog.Warn("telegram edit", "err", err)
	}
}

func (b *Bot) call(ctx context.Context, method string, params, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.API+"/bot"+b.Token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", method, scrub(err, b.Token))
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if !r.OK {
		return fmt.Errorf("%s: %s", method, r.Description)
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// scrub keeps the bot token out of logs: net/http errors include the URL.
func scrub(err error, token string) error {
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), token, "<token>"))
}

func key(chat, msg int64) string {
	return strconv.FormatInt(chat, 10) + ":" + strconv.FormatInt(msg, 10)
}

func hbar(tinybar int64) string {
	s := strconv.FormatFloat(float64(tinybar)/1e8, 'f', 4, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s + " ℏ"
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// sourcePool is the commission paid to sources and how many sources were consulted.
func sourcePool(srcs []engine.SourceResult) (int64, int) {
	var pool int64
	for _, s := range srcs {
		pool += s.Payout
	}
	return pool, len(srcs)
}

// check replies with the credit score of a service URL, or the best matches for a name.
func (b *Bot) check(ctx context.Context, chat int64, q string) {
	if q == "" {
		b.send(ctx, chat, "Send a service URL or name, for example: <i>/check weather</i>", nil)
		return
	}
	if b.Scores == nil {
		b.send(ctx, chat, "Scores are not loaded on this server yet.", nil)
		return
	}
	var rs []score.Report
	if strings.HasPrefix(q, "http://") || strings.HasPrefix(q, "https://") {
		r, err := b.Scores.Check(ctx, q)
		if err != nil {
			b.send(ctx, chat, html.EscapeString(err.Error()), nil)
			return
		}
		rs = []score.Report{r}
	} else {
		rs = b.Scores.Search(q, 5)
	}
	if len(rs) == 0 {
		b.send(ctx, chat, "No listed x402 service matches <b>"+html.EscapeString(q)+"</b>. Send its full URL (https://...) and I will check it live.", nil)
		return
	}
	var sb strings.Builder
	for _, r := range rs {
		name := r.Service
		if name == "" {
			name = r.Resource
		}
		fmt.Fprintf(&sb, "<b>%s  %d/100</b>  %s\n%s\n", r.Grade, r.Score, html.EscapeString(clip(name, 60)), html.EscapeString(clip(r.Resource, 90)))
		var flags []string
		for _, f := range r.Flags {
			if !strings.HasPrefix(f, "price not checked") {
				flags = append(flags, f)
			}
		}
		if len(flags) == 0 {
			sb.WriteString("Answers, can be paid, listing is clean")
		} else {
			sb.WriteString(html.EscapeString(strings.Join(flags, "; ")))
		}
		fmt.Fprintf(&sb, ". %d payers in 30 days.", r.Payers30)
		if r.Uptime != nil && r.Uptime.Checks > 0 {
			fmt.Fprintf(&sb, " Up in %d of %d recent checks.", r.Uptime.Up, r.Uptime.Checks)
		}
		fmt.Fprintf(&sb, "\n<a href=%q>Full credit report</a>\n\n", b.site()+"/s?url="+url.QueryEscape(r.Resource))
	}
	b.send(ctx, chat, strings.TrimSpace(sb.String()), nil)
}

func (b *Bot) site() string {
	if s := strings.TrimSuffix(b.SiteURL, "/"); s != "" {
		return s
	}
	return "https://creditspay.duckdns.org"
}

// stats replies with the headline findings of the last scan.
func (b *Bot) stats(ctx context.Context, chat int64) {
	if b.Scores == nil {
		b.send(ctx, chat, "Scores are not loaded on this server yet.", nil)
		return
	}
	s := b.Scores.Summary()
	if s.Scanned == 0 {
		b.send(ctx, chat, "No scan loaded yet.", nil)
		return
	}
	pct := func(n int) int { return int(math.Round(100 * float64(n) / float64(s.Scanned))) }
	var sb strings.Builder
	fmt.Fprintf(&sb, "<b>The x402 directories, %s</b>\n\n", html.EscapeString(strings.SplitN(s.Finished, "T", 2)[0]))
	fmt.Fprintf(&sb, "%s paid agent services listed (Coinbase and PayAI)\n", comma(s.Scanned))
	fmt.Fprintf(&sb, "%d%% come from %d wallets, each behind hundreds of listings paid at most once\n", pct(s.Farmed), len(s.Farms))
	fmt.Fprintf(&sb, "%d%% were paid at most once in 30 days\n", pct(s.ThinHistory+s.Unused))
	fmt.Fprintf(&sb, "%s of the %s we called do not answer\n", comma(s.Dead), comma(s.Probed))
	fmt.Fprintf(&sb, "%s cannot be paid\n", comma(s.Unpayable))
	fmt.Fprintf(&sb, "%d hide instructions for AI agents\n", s.HiddenPrompt)
	if len(s.Farms) > 0 {
		f := s.Farms[0]
		fmt.Fprintf(&sb, "\nThe biggest wallet alone: %s listings (%.0f%%), at %s.", comma(f.Listings), 100*f.Share, html.EscapeString(f.Host))
	}
	fmt.Fprintf(&sb, "\n\n<a href=%q>All findings</a>", b.site()+"/#scores")
	b.send(ctx, chat, sb.String(), nil)
}

func comma(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
