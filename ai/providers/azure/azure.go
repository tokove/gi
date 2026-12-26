// Package azure supplies the azure catalog and protocol bindings.
package azure

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/azureopenai"
	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns an independent provider. Request credentials override defaults.
func New() ai.Provider {
	return ai.Provider{ID: "azure", Models: catalog.Decode(modelsJSON), APIs: map[string]ai.ProviderStreams{"azure-openai-responses": azureopenai.Responses(), "openai-completions": azureopenai.Completions()}, APIKey: func(context.Context) (string, error) { return os.Getenv("AZURE_OPENAI_API_KEY"), nil }}
}
