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
	return ai.Provider{
		ID:     "deepseek",
		API:    openaicompletions.API("https://api.deepseek.com"),
		APIKey: func(context.Context) (string, error) { return os.Getenv("DEEPSEEK_API_KEY"), nil },
		Models: []ai.Model{
			{ID: "deepseek-flash", Name: "DeepSeek Flash", API: "openai-completions",
				Input: []string{"text", "image"}, Reasoning: true, ContextWindow: 1 << 20, MaxTokens: 384 << 10},
			{ID: "deepseek-v4-pro", Name: "DeepSeek V4 Pro", API: "openai-completions",
				Input: []string{"text"}, Reasoning: true, ContextWindow: 1 << 20, MaxTokens: 384 << 10},
		},
	}
}
