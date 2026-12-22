// Package cerebras supplies the Cerebras chat catalog.
package cerebras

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

// New returns an independent catalog. Requests default to CEREBRAS_API_KEY.
func New() ai.Provider {
	return ai.Provider{
		ID:     "cerebras",
		Models: catalog.Decode(modelsJSON),
		API:    openaicompletions.Compat{UseMaxCompletionTokens: true}.API("https://api.cerebras.ai/v1"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("CEREBRAS_API_KEY"), nil
		},
	}
}
