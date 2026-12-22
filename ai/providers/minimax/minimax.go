// Package minimax supplies the MiniMax chat catalog.
package minimax

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/anthropicmessages"
	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns an independent catalog. Requests default to MINIMAX_API_KEY.
func New() ai.Provider {
	return ai.Provider{
		ID:     "minimax",
		Models: catalog.Decode(modelsJSON),
		API:    anthropicmessages.API("https://api.minimax.io/anthropic"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("MINIMAX_API_KEY"), nil
		},
	}
}
