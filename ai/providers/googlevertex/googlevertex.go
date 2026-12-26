// Package googlevertex supplies the google-vertex catalog and protocol bindings.
package googlevertex

import (
	"context"
	_ "embed"
	"os"

	"fmt"
	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/googlegenerative"
	"github.com/tokove/gi/ai/internal/catalog"
	"golang.org/x/oauth2/google"
	"strings"
)

//go:embed models.json
var modelsJSON string

// New returns an independent provider. Request credentials override defaults.
func New() ai.Provider {
	return ai.Provider{ID: "google-vertex", Models: catalog.Decode(modelsJSON), API: googlegenerative.VertexAPI(os.Getenv("GOOGLE_CLOUD_PROJECT"), os.Getenv("GOOGLE_CLOUD_LOCATION")), APIKey: func(ctx context.Context) (string, error) {
		k := strings.TrimSpace(os.Getenv("GOOGLE_CLOUD_API_KEY"))
		if k != "" && k != "gcp-vertex-credentials" && !strings.HasPrefix(k, "<") {
			return k, nil
		}
		if os.Getenv("GOOGLE_CLOUD_PROJECT") == "" || os.Getenv("GOOGLE_CLOUD_LOCATION") == "" {
			return "", nil
		}
		source, err := google.DefaultTokenSource(ctx, "https://www.googleapis.com/auth/cloud-platform")
		if err != nil {
			return "", fmt.Errorf("vertex: %w", ai.ErrMissingCredentials)
		}
		t, err := source.Token()
		if err != nil {
			return "", fmt.Errorf("vertex: application credentials unavailable")
		}
		return "Bearer " + t.AccessToken, nil
	}}
}
