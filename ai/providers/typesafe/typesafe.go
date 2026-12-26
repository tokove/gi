// Package typesafe supplies the typesafe catalog and protocol bindings.
package typesafe

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/classifier"
	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns an independent provider. Request credentials override defaults.
func New() ai.Provider {
	return ai.Provider{
		ID:          "typesafe",
		Models:      catalog.Decode(modelsJSON),
		Classifiers: map[string]ai.ClassifierFunc{"typesafe-system-one": classifier.API("https://api.typesafe.ai/v1")},
		APIKey:      func(context.Context) (string, error) { return os.Getenv("TYPESAFE_API_KEY"), nil },
	}
}
