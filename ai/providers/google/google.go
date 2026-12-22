// Package google supplies the Google Gemini chat catalog.
package google

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/googlegenerative"

	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns an independent catalog. Credentials default to GEMINI_API_KEY
// at request time. The caller may override them per request.
func New() ai.Provider {
	return ai.Provider{
		ID:     "google",
		Models: catalog.Decode(modelsJSON),
		API:    googlegenerative.API("https://generativelanguage.googleapis.com/v1beta"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("GEMINI_API_KEY"), nil
		},
	}
}
