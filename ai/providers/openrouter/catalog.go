package openrouter

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/tokove/gi/ai"
)

type modelEntry struct {
	ID      string
	Context int `json:"context_length"`
	Top     struct {
		Context   int `json:"context_length"`
		MaxTokens int `json:"max_completion_tokens"`
	} `json:"top_provider"`
	Pricing *struct {
		prices
		Overrides []struct {
			prices
			Minimum *int     `json:"min_prompt_tokens"`
			Start   *int     `json:"utc_start"`
			End     *int     `json:"utc_end"`
			Days    []string `json:"utc_days"`
		}
	}
}

type prices struct {
	Prompt     string
	Completion string
	Read       string `json:"input_cache_read"`
	Write      string `json:"input_cache_write"`
}

func (p prices) cost(base ai.ModelCost) ai.ModelCost {
	perMillion := func(raw string, fallback float64) float64 {
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n*1e12, 0) {
			return fallback
		}
		return math.Round(n*1e12) / 1e6
	}
	return ai.ModelCost{
		Input:      perMillion(p.Prompt, base.Input),
		Output:     perMillion(p.Completion, base.Output),
		CacheRead:  perMillion(p.Read, base.CacheRead),
		CacheWrite: perMillion(p.Write, base.CacheWrite),
	}
}

func (e modelEntry) apply(m ai.Model) ai.Model {
	if e.Top.Context > 0 {
		m.ContextWindow = e.Top.Context
	} else if e.Context > 0 {
		m.ContextWindow = e.Context
	}
	if e.Top.MaxTokens > 0 {
		m.MaxTokens = e.Top.MaxTokens
	}
	if e.Pricing != nil {
		m.Cost = e.Pricing.cost(ai.ModelCost{})
		m.CostTiers = nil
		for _, o := range e.Pricing.Overrides {
			if o.Minimum == nil || o.Start != nil || o.End != nil || o.Days != nil {
				continue
			}
			m.CostTiers = append(m.CostTiers, ai.CostTier{InputTokensAbove: *o.Minimum, ModelCost: o.cost(m.Cost)})
		}
	}
	return m
}

// PersonalizeCatalog filters an OpenRouter snapshot and applies per-key
// limits and prices. Treat both input and output as read-only. Missing keys
// and unsupported user-list endpoints leave the snapshot unchanged.
func PersonalizeCatalog(ctx context.Context, models []ai.Model, opts ai.RefreshModelsContext) ([]ai.Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Auth.APIKey == "" {
		return models, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://openrouter.ai/api/v1/models/user", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+opts.Auth.APIKey)
	var response struct{ Data []modelEntry }
	err = requestJSON(opts.HTTPClient, req, &response, 16<<20)
	switch err {
	case statusError(http.StatusUnauthorized), statusError(http.StatusForbidden), statusError(http.StatusNotFound):
		return models, nil
	case nil:
	default:
		return nil, err
	}
	if response.Data == nil {
		return nil, errors.New("openrouter: missing model list")
	}
	allowed := make(map[string]modelEntry, len(response.Data))
	for _, entry := range response.Data {
		allowed[entry.ID] = entry
	}
	var out []ai.Model
	for _, m := range models {
		if entry, ok := allowed[m.ID]; ok {
			out = append(out, entry.apply(m))
		}
	}
	return out, nil
}
