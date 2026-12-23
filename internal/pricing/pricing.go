// Package pricing estimates what a number of tokens would cost at the public API list prices. Every figure is
// an API-equivalent estimate, never billing (metrics.md, "Cost semantics"): the owner pays flat subscription
// prices. A model the table does not list has no estimate, and the answer says so instead of returning 0.
package pricing

import (
	_ "embed" // the table is embedded
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

//go:embed prices.json
var embedded []byte

// Entry is the price of one model, in US dollars per million tokens. CacheCreation is 0 for a provider that
// does not charge for cache writes.
type Entry struct {
	Provider      string  `json:"provider"`
	ID            string  `json:"id"`
	Input         float64 `json:"input"`
	CacheRead     float64 `json:"cache_read"`
	CacheCreation float64 `json:"cache_creation"`
	Output        float64 `json:"output"`
}

// Table is the price table: internal/pricing/prices.json.
type Table struct {
	AsOf    string   `json:"as_of"`
	Unit    string   `json:"unit"`
	Sources []string `json:"sources"`
	Notes   []string `json:"notes"`
	Models  []Entry  `json:"models"`

	by map[string]Entry
}

// Tokens are the counters an estimate is made of. Reasoning tokens are part of Output for the providers that
// report them, so they have no price of their own.
type Tokens struct {
	Input         int64
	Output        int64
	CacheRead     int64
	CacheCreation int64
}

// Parse reads a price table and checks it.
func Parse(raw []byte) (*Table, error) {
	var t Table
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, fmt.Errorf("pricing: the price table is not JSON: %w", err)
	}
	if t.AsOf == "" {
		return nil, errors.New("pricing: the price table has no as_of date")
	}
	t.by = make(map[string]Entry, len(t.Models))
	for _, m := range t.Models {
		if m.ID == "" || (m.Provider != "claude" && m.Provider != "codex") {
			return nil, fmt.Errorf("pricing: a model entry needs an id and the provider claude or codex: %+v", m)
		}
		if m.Input < 0 || m.CacheRead < 0 || m.CacheCreation < 0 || m.Output < 0 {
			return nil, fmt.Errorf("pricing: %s has a negative price", m.ID)
		}
		key := m.Provider + "/" + m.ID
		if _, dup := t.by[key]; dup {
			return nil, fmt.Errorf("pricing: %s is listed twice", key)
		}
		t.by[key] = m
	}
	return &t, nil
}

var (
	defaultOnce  sync.Once
	defaultTable *Table
	defaultErr   error
)

// Default returns the embedded table. It panics only if the embedded file is broken, which a test prevents.
func Default() *Table {
	defaultOnce.Do(func() { defaultTable, defaultErr = Parse(embedded) })
	if defaultErr != nil {
		panic(defaultErr)
	}
	return defaultTable
}

var (
	datedSuffix  = regexp.MustCompile(`-\d{8}$`)
	contextTag   = regexp.MustCompile(`\[[^\]]*\]$`)
	claudeDotted = regexp.MustCompile(`(\d)\.(\d)`)
)

// Normalize reduces the model name a CLI reports to the form of the table: lower case, without a provider
// prefix, a context tag such as [1m], a date suffix or -latest. Claude names have their dots as dashes.
func Normalize(provider, model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	m = contextTag.ReplaceAllString(m, "")
	m = strings.TrimSuffix(m, "-latest")
	m = datedSuffix.ReplaceAllString(m, "")
	if provider == "claude" {
		m = claudeDotted.ReplaceAllString(m, "$1-$2")
	}
	return m
}

// Lookup returns the entry of a model.
func (t *Table) Lookup(provider, model string) (Entry, bool) {
	e, ok := t.by[provider+"/"+Normalize(provider, model)]
	return e, ok
}

// Cost returns the API-equivalent estimate of the tokens, in US dollars, and false for a model the table does
// not list. The table has no price for an unknown model, so there is no estimate and never a 0.
func (t *Table) Cost(provider, model string, u Tokens) (float64, bool) {
	e, ok := t.Lookup(provider, model)
	if !ok {
		return 0, false
	}
	const perMillion = 1e6
	cost := float64(u.Input)*e.Input + float64(u.Output)*e.Output +
		float64(u.CacheRead)*e.CacheRead + float64(u.CacheCreation)*e.CacheCreation
	return cost / perMillion, true
}
