// Package googleaiultra supplies the google-ai-ultra catalog and protocol bindings.
package googleaiultra

import (
	"context"
	_ "embed"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/googleinteractions"
	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns an independent provider. Request credentials override defaults.
func New() ai.Provider {
	return ai.Provider{
		ID:     "google-ai-ultra",
		Models: catalog.Decode(modelsJSON),
		API:    googleinteractions.API("https://generativelanguage.googleapis.com/v1beta"),
		APIKey: func(context.Context) (string, error) { return "", ai.ErrMissingCredentials },
	}
}
