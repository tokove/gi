// Package openai supplies the OpenAI model catalog.
package openai

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/classifier"
	"github.com/tokove/gi/ai/api/openairesponses"

	"github.com/tokove/gi/ai/internal/catalog"
	"github.com/tokove/gi/ai/internal/openaiauth"
)

//go:embed models.json
var modelsJSON string

// New returns an independent catalog. Credentials default to OPENAI_API_KEY
// at request time. The caller may override them per request.
func New() ai.Provider {
	return ai.Provider{
		Classifiers: map[string]ai.ClassifierFunc{"openai-decisions": classifier.API("https://api.openai.com/v1")},

		OAuth: openaiauth.ChatGPT(),

		ID:     "openai",
		Models: catalog.Decode(modelsJSON),
		API:    openairesponses.API("https://api.openai.com/v1"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("OPENAI_API_KEY"), nil
		},
	}
}
