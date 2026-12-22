// Package groq supplies the Groq chat catalog.
package groq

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

// New returns an independent catalog. Credentials default to GROQ_API_KEY
// at request time. The caller may override them per request.
func New() ai.Provider {
	return ai.Provider{
		ID:     "groq",
		Models: catalog.Decode(modelsJSON),
		API:    openaicompletions.API("https://api.groq.com/openai/v1"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("GROQ_API_KEY"), nil
		},
	}
}
