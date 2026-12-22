// Package anthropic supplies the Anthropic chat catalog.
package anthropic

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

// New returns an independent catalog. Credentials default to ANTHROPIC_API_KEY
// at request time. The caller may override them per request.
func New() ai.Provider {
	return ai.Provider{
		ID:     "anthropic",
		Models: catalog.Decode(modelsJSON),
		API:    anthropicmessages.API("https://api.anthropic.com"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("ANTHROPIC_API_KEY"), nil
		},
	}
}
