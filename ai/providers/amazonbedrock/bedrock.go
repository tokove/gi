// Package amazonbedrock supplies the amazon-bedrock catalog and protocol bindings.
package amazonbedrock

import (
	"context"
	_ "embed"
	"os"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/bedrock"
	"github.com/tokove/gi/ai/internal/catalog"
)

//go:embed models.json
var modelsJSON string

// New returns an independent provider. Request credentials override defaults.
func New() ai.Provider {
	return ai.Provider{
		ID:     "amazon-bedrock",
		Models: catalog.Decode(modelsJSON),
		API:    bedrock.API(""),
		APIKey: func(context.Context) (string, error) {
			return os.Getenv("AWS_BEARER_TOKEN_BEDROCK"), nil
		},
		AmbientAuth: credentialSource,
	}
}

func credentialSource() string {
	switch {
	case os.Getenv("AWS_PROFILE") != "":
		return "AWS_PROFILE"
	case os.Getenv("AWS_ACCESS_KEY_ID") != "" && os.Getenv("AWS_SECRET_ACCESS_KEY") != "":
		return "AWS access keys"
	case os.Getenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI") != "" || os.Getenv("AWS_CONTAINER_CREDENTIALS_FULL_URI") != "":
		return "ECS task role"
	case os.Getenv("AWS_WEB_IDENTITY_TOKEN_FILE") != "":
		return "web identity token"
	}
	return ""
}
