// Package llm is a small client for OpenAI-compatible chat APIs (Groq, xAI,
// Gemini, OpenRouter) that returns JSON, with a disk cache so repeated decisions are
// identical and free.
package llm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Provider struct {
	Name    string
	BaseURL string
	Model   string
	// USD per million tokens, used only to report what the agent's AI spend
	// would cost at list price (the free tier itself costs nothing).
	InPerM, OutPerM float64
}

var Providers = map[string]Provider{
	"groq":       {"groq", "https://api.groq.com/openai/v1", "llama-3.3-70b-versatile", 0.59, 0.79},
	"xai":        {"xai", "https://api.x.ai/v1", "grok-4.20-0309-non-reasoning", 1.25, 2.50},
	"gemini":     {"gemini", "https://generativelanguage.googleapis.com/v1beta/openai", "gemini-2.5-flash", 0.30, 2.50},
	"openrouter": {"openrouter", "https://openrouter.ai/api/v1", "meta-llama/llama-3.3-70b-instruct", 0.13, 0.40},
}

type Client struct {
	P        Provider
	Key      string
	HTTP     *http.Client
	CacheDir string
	sem      chan struct{}

	mu sync.Mutex

	calls, cached, inTok, outTok atomic.Int64
}

// New builds a client. concurrency bounds parallel calls (free tiers rate-limit).
func New(p Provider, key, cacheDir string, concurrency int) *Client {
	if concurrency < 1 {
		concurrency = 1
	}
	if cacheDir != "" {
		_ = os.MkdirAll(cacheDir, 0o755)
	}
	return &Client{P: p, Key: key, HTTP: &http.Client{Timeout: 90 * time.Second}, CacheDir: cacheDir, sem: make(chan struct{}, concurrency)}
}

// Stats is the client's running usage.
type Stats struct {
	Calls        int64   `json:"calls"`
	CacheHits    int64   `json:"cacheHits"`
	InputTokens  int64   `json:"inputTokens"`
	OutputTokens int64   `json:"outputTokens"`
	ListCostUSD  float64 `json:"listCostUsd"`
	Model        string  `json:"model"`
}

func (c *Client) Stats() Stats {
	in, out := c.inTok.Load(), c.outTok.Load()
	return Stats{
		Calls: c.calls.Load(), CacheHits: c.cached.Load(), InputTokens: in, OutputTokens: out,
		ListCostUSD: float64(in)/1e6*c.P.InPerM + float64(out)/1e6*c.P.OutPerM,
		Model:       c.P.Name + "/" + c.P.Model,
	}
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model          string            `json:"model"`
	Messages       []message         `json:"messages"`
	Temperature    float64           `json:"temperature"`
	Seed           int               `json:"seed,omitempty"`
	ResponseFormat map[string]string `json:"response_format,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message message `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// JSON asks the model for a JSON object and decodes it into out.
func (c *Client) JSON(ctx context.Context, system, user string, out any) error {
	key := c.cacheKey(system, user)
	if raw, ok := c.readCache(key); ok {
		if err := json.Unmarshal(raw, out); err == nil {
			c.cached.Add(1)
			return nil
		}
	}
	raw, err := c.call(ctx, system, user)
	if err != nil {
		return err
	}
	raw = extractJSON(raw)
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("llm: model returned invalid JSON: %w: %s", err, truncate(string(raw), 200))
	}
	c.writeCache(key, raw)
	return nil
}

func (c *Client) call(ctx context.Context, system, user string) ([]byte, error) {
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.sem }()

	body, _ := json.Marshal(chatRequest{
		Model:          c.P.Model,
		Messages:       []message{{"system", system}, {"user", user}},
		Temperature:    0,
		Seed:           7,
		ResponseFormat: map[string]string{"type": "json_object"},
	})
	backoff := 2 * time.Second
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.P.BaseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.Key)
		resp, err := c.HTTP.Do(req)
		if err != nil {
			if attempt < 3 {
				if !sleep(ctx, backoff) {
					return nil, ctx.Err()
				}
				backoff *= 2
				continue
			}
			return nil, err
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			if attempt < 5 {
				if !sleep(ctx, backoff) {
					return nil, ctx.Err()
				}
				backoff *= 2
				continue
			}
		}
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("llm: %s returned %d: %s", c.P.Name, resp.StatusCode, truncate(string(b), 300))
		}
		var cr chatResponse
		if err := json.Unmarshal(b, &cr); err != nil {
			return nil, err
		}
		if cr.Error != nil {
			return nil, errors.New("llm: " + cr.Error.Message)
		}
		if len(cr.Choices) == 0 {
			return nil, errors.New("llm: empty response")
		}
		c.calls.Add(1)
		c.inTok.Add(cr.Usage.PromptTokens)
		c.outTok.Add(cr.Usage.CompletionTokens)
		return []byte(cr.Choices[0].Message.Content), nil
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// extractJSON strips code fences some models add around JSON.
func extractJSON(b []byte) []byte {
	s := strings.TrimSpace(string(b))
	if i := strings.IndexByte(s, '{'); i > 0 {
		s = s[i:]
	}
	if j := strings.LastIndexByte(s, '}'); j >= 0 && j < len(s)-1 {
		s = s[:j+1]
	}
	return []byte(s)
}

func (c *Client) cacheKey(system, user string) string {
	h := sha256.Sum256([]byte(c.P.Name + "\x00" + c.P.BaseURL + "\x00" + c.P.Model + "\x00" + system + "\x00" + user))
	return hex.EncodeToString(h[:])
}

func (c *Client) readCache(key string) ([]byte, bool) {
	if c.CacheDir == "" {
		return nil, false
	}
	b, err := os.ReadFile(filepath.Join(c.CacheDir, key+".json"))
	return b, err == nil
}

func (c *Client) writeCache(key string, raw []byte) {
	if c.CacheDir == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = os.WriteFile(filepath.Join(c.CacheDir, key+".json"), raw, 0o644)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// FromEnv builds a client from LLM_PROVIDER, LLM_API_KEY, LLM_MODEL,
// LLM_BASE_URL, LLM_CACHE_DIR and LLM_CONCURRENCY.
func FromEnv(get func(key, def string) string) (*Client, error) {
	name := get("LLM_PROVIDER", "groq")
	p, ok := Providers[name]
	if !ok {
		return nil, fmt.Errorf("unknown LLM_PROVIDER %q (groq, xai, gemini, openrouter)", name)
	}
	if m := get("LLM_MODEL", ""); m != "" {
		p.Model = m
	}
	if u := get("LLM_BASE_URL", ""); u != "" {
		p.BaseURL = u
	}
	key := get("LLM_API_KEY", "")
	if key == "" {
		return nil, errors.New("LLM_API_KEY is not set")
	}
	n := 4
	fmt.Sscan(get("LLM_CONCURRENCY", "4"), &n)
	return New(p, key, get("LLM_CACHE_DIR", "data/llm-cache"), n), nil
}
