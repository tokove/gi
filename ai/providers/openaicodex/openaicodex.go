// Package openaicodex supplies the openai-codex catalog and protocol bindings.
package openaicodex

import (
	_ "embed"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/openairesponses"
	"github.com/tokove/gi/ai/internal/catalog"
	"github.com/tokove/gi/ai/internal/openaiauth"
)

//go:embed models.json
var modelsJSON string

// New returns an independent provider. Request credentials override defaults.
func New() ai.Provider {
	return ai.Provider{
		OAuth: openaiauth.Codex(),
		ID:    "openai-codex", Models: catalog.Decode(modelsJSON), API: openairesponses.CodexAPI("https://chatgpt.com/backend-api"),
	}
}
