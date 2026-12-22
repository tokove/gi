// Package huggingface supplies the Hugging Face chat catalog.
package huggingface

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/openaicompletions"
	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns an independent catalog. Requests default to HF_TOKEN.
func New() ai.Provider {
	return ai.Provider{
		ID:     "huggingface",
		Models: catalog.Decode(modelsJSON),
		API:    openaicompletions.Compat{UseMaxCompletionTokens: true}.API("https://router.huggingface.co/v1"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("HF_TOKEN"), nil
		},
	}
}
