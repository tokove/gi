// Package radius supplies the radius catalog and protocol bindings.
package radius

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/classifier"
	"github.com/tokove/gi/ai/api/images"
	"github.com/tokove/gi/ai/api/pimessages"
	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns the public catalog. Calling Models.Refresh replaces it with
// the account's enabled models, including an empty list.
func New() ai.Provider {
	return ai.Provider{
		Classifiers:   map[string]ai.ClassifierFunc{"pi-decision": classifier.API(gateway + "/v1")},
		Images:        map[string]ai.ImagesFunc{"pi-image": images.Pi(gateway + "/v1")},
		ID:            "radius",
		OAuth:         OAuth(nil),
		Models:        catalog.Decode(modelsJSON),
		API:           pimessages.API(gateway + "/v1"),
		CatalogSource: gateway,
		FetchModels:   fetchModels,
		APIKey:        func(context.Context) (string, error) { return os.Getenv("RADIUS_API_KEY"), nil },
	}
}
