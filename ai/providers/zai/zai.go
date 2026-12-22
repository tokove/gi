// Package zai supplies the Z.AI chat catalog.
package zai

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

// New returns an independent catalog. Requests default to ZAI_API_KEY.
func New() ai.Provider {
	return ai.Provider{
		ID:     "zai",
		Models: catalog.Decode(modelsJSON),
		API:    openaicompletions.Compat{ThinkingFormat: "zai"}.API("https://api.z.ai/api/coding/paas/v4"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("ZAI_API_KEY"), nil
		},
	}
}
