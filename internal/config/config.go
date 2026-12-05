// Package config loads settings from .env files and the environment.
package config

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// LoadDotenv sets variables from each file that exists, without overriding
// variables already set in the environment.
func LoadDotenv(files ...string) {
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && strings.LastIndexByte(v, v[0]) > 0 {
				v = v[1:strings.LastIndexByte(v, v[0])]
			} else if i := strings.Index(v, " #"); i >= 0 {
				v = strings.TrimSpace(v[:i]) // inline comment
			}
			if _, set := os.LookupEnv(k); !set {
				os.Setenv(k, v)
			}
		}
		fh.Close()
	}
}

func Get(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func Must(k string) (string, error) {
	v := Get(k, "")
	if v == "" {
		return "", fmt.Errorf("missing %s (see .env.example)", k)
	}
	return v, nil
}

func Int(k string, def int64) int64 {
	if v := Get(k, ""); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return def
}

// SourceConfig is one research source the shopping agent buys from.
type SourceConfig struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Team     string `json:"team,omitempty"`
	External bool   `json:"external,omitempty"`
	// PayTo overrides where the commission share goes; default is the
	// account the source asked to be paid at in its x402 challenge.
	PayTo string `json:"payTo,omitempty"`
	// Query is appended as ?q=; set false for endpoints that take no query.
	NoQuery  bool   `json:"noQuery,omitempty"`
	Method   string `json:"method,omitempty"` // GET (default) or POST
	Body     string `json:"body,omitempty"`   // POST body template; {{q}} is replaced
	Disabled bool   `json:"disabled,omitempty"`
}

func LoadSources(path string) ([]SourceConfig, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s []SourceConfig
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := s[:0]
	for _, c := range s {
		c.URL = os.ExpandEnv(c.URL)
		c.PayTo = os.ExpandEnv(c.PayTo)
		if !c.Disabled {
			out = append(out, c)
		}
	}
	return out, nil
}
