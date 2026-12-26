// Package cloudflareworkersai supplies the cloudflare-workers-ai catalog and protocol bindings.
package cloudflareworkersai

import (
	"context"
	_ "embed"
	"errors"
	"net/url"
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
		ID:          "cloudflare-workers-ai",
		Models:      catalog.Decode(modelsJSON),
		Classifiers: map[string]ai.ClassifierFunc{"cloudflare-workers-ai-system-one": classify},
		APIKey: func(context.Context) (string, error) {
			if os.Getenv("CLOUDFLARE_ACCOUNT_ID") == "" {
				return "", ai.ErrMissingCredentials
			}
			return os.Getenv("CLOUDFLARE_API_KEY"), nil
		},
	}
}

func classify(ctx context.Context, m ai.Model, in ai.ClassifierContext, x ai.StreamOptions) (ai.ClassifierResult, error) {
	id := os.Getenv("CLOUDFLARE_ACCOUNT_ID")
	if id == "" || id == "." || id == ".." {
		return ai.ClassifierResult{}, errors.New("cloudflare-workers-ai: missing or invalid CLOUDFLARE_ACCOUNT_ID")
	}
	return classifier.API("https://api.cloudflare.com/client/v4/accounts/"+url.PathEscape(id)+"/ai")(ctx, m, in, x)
}
