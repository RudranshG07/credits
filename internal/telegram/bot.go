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
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RudranshG07/some/internal/agent"
	"github.com/RudranshG07/some/internal/config"
	"github.com/RudranshG07/some/internal/engine"
)

type ShopFunc func(ctx context.Context, request string, excluded []string, emit agent.Emit) (*agent.Purchase, error)

type Bot struct {
	Token    string
	API      string // default https://api.telegram.org
	Shop     ShopFunc
	Lock     *sync.Mutex // shared with the website so only one purchase runs at a time
	Sources  []config.SourceConfig
	SiteURL  string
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

const intro = `<b>Credits</b> pays the sources behind an AI agent's purchase.

Tell me what to buy, for example:
<i>Running shoes for flat feet under $150</i>
<i>A laptop for coding under $1200</i>
<i>A gardening gift for my mom under $60</i>

The demo store stocks three products that fit your request. I pay five research sources over x402, pick one, measure which sources actually changed the decision, and pay everyone in one Hedera transaction. Products are invented and payments use test HBAR.`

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
			b.send(ctx, chat, "That purchase is too old to rerun. Send a new request.", nil)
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
	switch {
	case text == "":
	case strings.HasPrefix(text, "/buy"):
		if q := strings.TrimSpace(strings.TrimPrefix(text, "/buy")); q != "" {
			b.purchase(ctx, m.Chat.ID, clip(q, 300), nil, "", false)
		} else {
			b.send(ctx, m.Chat.ID, intro, nil)
		}
	case strings.HasPrefix(text, "/"):
		b.send(ctx, m.Chat.ID, intro, nil)
	default:
		b.purchase(ctx, m.Chat.ID, clip(text, 300), nil, "", false)
	}
}

var stages = []string{
	"Finding products that fit",
	"Paying the research sources over x402",
	"Screening sources for cheating",
	"Deciding, then re-running without each source",
	"Settling everyone in one Hedera transaction",
	"Writing the receipt to HCS",
}

func stageOf(event string) int {
	switch event {
	case "market", "paying", "paid":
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
