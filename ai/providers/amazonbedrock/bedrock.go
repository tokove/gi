// Package amazonbedrock supplies the amazon-bedrock catalog and protocol bindings.
package amazonbedrock

import (
	_ "embed"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/bedrock"
	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns an independent provider. Request credentials override defaults.
func New() ai.Provider {
	return ai.Provider{ID: "amazon-bedrock", Models: catalog.Decode(modelsJSON), API: bedrock.API("")}
}
