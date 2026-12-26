// Package openrouter supplies the OpenRouter model catalog.
package openrouter

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/anthropicmessages"
	"github.com/tokove/gi/ai/api/classifier"
	"github.com/tokove/gi/ai/api/images"
	"github.com/tokove/gi/ai/api/openaicompletions"
	"github.com/tokove/gi/ai/auth"
	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns an independent catalog. Credentials default to OPENROUTER_API_KEY
// at request time. The caller may override them per request.
func New() ai.Provider {
	return ai.Provider{
		Classifiers: map[string]ai.ClassifierFunc{"typesafe-system-one": classifier.API("https://openrouter.ai/api/v1")},
		Images: map[string]ai.ImagesFunc{
			"openrouter-images":      images.OpenRouter("https://openrouter.ai/api/v1"),
			"openrouter-chat-images": images.OpenRouter("https://openrouter.ai/api/v1"),
		},

		ID:     "openrouter",
		Models: catalog.Decode(modelsJSON),
		APIs: map[string]ai.ProviderStreams{
			"anthropic-messages": anthropicmessages.API("https://openrouter.ai/api"),
			"openai-completions": openaicompletions.Compat{ThinkingFormat: "openrouter"}.API("https://openrouter.ai/api/v1"),
		},
		OAuth: auth.OAuthProvider{
			Login: func(ctx context.Context, in auth.Interaction) (auth.Credential, error) {
				return Login(ctx, in.HTTPClient, in.CallbackBaseURL, in.Authorize)
			},
			ToAuth: func(ctx context.Context, c auth.Credential) (auth.RequestCredentials, error) {
				return auth.RequestCredentials{APIKey: c.Access}, ctx.Err()
			},
		},
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("OPENROUTER_API_KEY"), nil
		},
	}
}
