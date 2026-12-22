// Package meta supplies the Meta chat catalog.
package meta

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

// New returns an independent catalog. Requests default to META_API_KEY.
func New() ai.Provider {
	return ai.Provider{
		ID:     "meta",
		Models: catalog.Decode(modelsJSON),
		API:    openairesponses.API("https://api.meta.ai/v1"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("META_API_KEY"), nil
		},
	}
}
