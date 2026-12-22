// Package nvidia supplies the NVIDIA chat catalog.
package nvidia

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

// New returns an independent catalog. Requests default to NVIDIA_API_KEY.
func New() ai.Provider {
	return ai.Provider{
		ID:     "nvidia",
		Models: catalog.Decode(modelsJSON),
		API:    openaicompletions.API("https://integrate.api.nvidia.com/v1"),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("NVIDIA_API_KEY"), nil
		},
	}
}
