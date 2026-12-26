// Package googlevertex supplies the Google Vertex AI catalog and protocol.
package googlevertex

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/googlegenerative"
	"github.com/tokove/gi/ai/internal/catalog"
	"github.com/tokove/gi/ai/internal/device"
)

//go:embed models.json
var modelsJSON string

// New captures the project and region. API keys take precedence over ADC.
// Credential discovery checks for a file without exchanging a token.
func New() ai.Provider {
	project := os.Getenv("GOOGLE_CLOUD_PROJECT")
	if project == "" {
		project = os.Getenv("GCLOUD_PROJECT")
	}
	location := os.Getenv("GOOGLE_CLOUD_LOCATION")
	return ai.Provider{
		ID:     "google-vertex",
		Models: catalog.Decode(modelsJSON),
		API:    withADC(googlegenerative.VertexAPI(project, location)),
		APIKey: func(context.Context) (string, error) { return expressKey(os.Getenv("GOOGLE_CLOUD_API_KEY")), nil },
		AmbientAuth: func() string {
			if project == "" || location == "" || !hasADC() {
				return ""
			}
			return "gcloud application default credentials"
		},
	}
}

func hasADC() bool {
	path := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")
	if path == "" {
		var dir string
		if runtime.GOOS == "windows" {
			dir = os.Getenv("APPDATA")
			if dir == "" {
				return false
			}
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				return false
			}
			dir = filepath.Join(home, ".config")
		}
		path = filepath.Join(dir, "gcloud", "application_default_credentials.json")
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func expressKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "gcp-vertex-credentials" || strings.HasPrefix(key, "<") && strings.HasSuffix(key, ">") {
		return ""
	}
	return key
}

// Keep Google's credential library out of the shared Gemini adapter. ADC
// exchanges are performed only when the caller starts consuming the stream.
func withADC(api ai.ProviderStreams) ai.ProviderStreams {
	run := func(ctx context.Context, m ai.Model, in ai.Context, opts ai.StreamOptions, simple *ai.SimpleStreamOptions) ai.EventStream {
		return ai.NewEventStream(func(yield func(ai.StreamEvent) bool) {
			opts.APIKey = expressKey(opts.APIKey)
			if opts.APIKey == "" && opts.Headers.Get("Authorization") == "" && opts.Headers.Get("X-Goog-Api-Key") == "" {
				token, err := accessToken(ctx, opts)
				if err != nil {
					yield(ai.ErrorEvent(ai.AssistantMessage{Model: m.ID, Provider: m.Provider, API: m.API}, err))
					return
				}
				opts.APIKey = "Bearer " + token
			}
			if simple != nil {
				simple.StreamOptions = opts
				api.StreamSimple(ctx, m, in, *simple)(yield)
			} else {
				api.Stream(ctx, m, in, opts)(yield)
			}
		})
	}
	return ai.ProviderStreams{
		Stream: func(ctx context.Context, m ai.Model, in ai.Context, x ai.StreamOptions) ai.EventStream {
			return run(ctx, m, in, x, nil)
		},
		StreamSimple: func(ctx context.Context, m ai.Model, in ai.Context, x ai.SimpleStreamOptions) ai.EventStream {
			return run(ctx, m, in, x.StreamOptions, &x)
		},
	}
}

func accessToken(ctx context.Context, x ai.StreamOptions) (string, error) {
	if !hasADC() {
		return "", ai.ErrMissingCredentials
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, device.Client(x.HTTPClient))
	source, err := google.DefaultTokenSource(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if err == nil {
		t, err := source.Token()
		if err == nil && t.AccessToken != "" {
			return t.AccessToken, nil
		}
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	// Google errors can include the token endpoint's response body.
	return "", errors.New("vertex: application credentials unavailable")
}
