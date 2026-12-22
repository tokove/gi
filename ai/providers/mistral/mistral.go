// Package mistral provides Mistral's chat models.
package mistral

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/mistralconversations"
	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New creates an independent catalog. Requests default to MISTRAL_API_KEY.
func New() ai.Provider {
	return ai.Provider{
		ID:     "mistral",
		Models: catalog.Decode(modelsJSON),
		API:    mistralconversations.API("https://api.mistral.ai"),
		APIKey: func(context.Context) (string, error) { return os.Getenv("MISTRAL_API_KEY"), nil },
	}
}
