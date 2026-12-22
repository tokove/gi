// Package together supplies the Together chat catalog.
package together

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

// New returns an independent catalog. Requests default to TOGETHER_API_KEY.
func New() ai.Provider {
	return ai.Provider{
		ID:     "together",
		Models: catalog.Decode(modelsJSON),
		API:    openaicompletions.Compat{ThinkingFormat: "together"}.API("https://api.together.ai/v1"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("TOGETHER_API_KEY"), nil
		},
	}
}
