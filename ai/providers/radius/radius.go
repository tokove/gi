// Package radius supplies the radius catalog and protocol bindings.
package radius

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/pimessages"
	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns an independent provider. Request credentials override defaults.
func New() ai.Provider {
	return ai.Provider{ID: "radius", Models: catalog.Decode(modelsJSON), API: pimessages.API("https://radius.pi.dev/v1"), APIKey: func(context.Context) (string, error) { return os.Getenv("RADIUS_API_KEY"), nil }}
}
