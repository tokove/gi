// Package xai supplies the xAI chat catalog.
package xai

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/openairesponses"

	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns an independent catalog. Credentials default to XAI_API_KEY
// at request time. The caller may override them per request.
func New() ai.Provider {
	return ai.Provider{
		ID:     "xai",
		Models: catalog.Decode(modelsJSON),
		API:    openairesponses.API("https://api.x.ai/v1"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("XAI_API_KEY"), nil
		},
	}
}
