// Package deepseek supplies DeepSeek models using Chat Completions.
package deepseek

import (
	"context"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/openaicompletions"
)

// New returns an independent catalog. Credentials are read from DEEPSEEK_API_KEY
// at request time unless a caller supplies an explicit key.
func New() ai.Provider {
	efforts := map[ai.ThinkingLevel]string{
		ai.ThinkingMinimal: "low", ai.ThinkingLow: "low", ai.ThinkingMedium: "high",
		ai.ThinkingHigh: "high", ai.ThinkingXHigh: "high", ai.ThinkingMax: "max",
	}
	return ai.Provider{
		ID:     "deepseek",
		API:    openaicompletions.Compat{ThinkingFormat: "deepseek"}.API("https://api.deepseek.com"),
		APIKey: func(context.Context) (string, error) { return os.Getenv("DEEPSEEK_API_KEY"), nil },
		// Peak-rate estimates, excluding discounts. Rates are USD per million
		// tokens: https://api-docs.deepseek.com/quick_start/pricing/
		Models: []ai.Model{
			{ID: "deepseek-flash", Name: "DeepSeek Flash", API: "openai-completions",
				Cost:  ai.ModelCost{Input: 0.30, CacheRead: 0.006, Output: 1.20},
				Input: []string{"text", "image"}, Reasoning: true, ThinkingLevelMap: efforts, ContextWindow: 1 << 20, MaxTokens: 384 << 10},
			{ID: "deepseek-v4-pro", Name: "DeepSeek V4 Pro", API: "openai-completions",
				Cost:  ai.ModelCost{Input: 1.32, CacheRead: 0.044, Output: 3.96},
				Input: []string{"text"}, Reasoning: true, ThinkingLevelMap: efforts, ContextWindow: 1 << 20, MaxTokens: 384 << 10},
		},
	}
}
