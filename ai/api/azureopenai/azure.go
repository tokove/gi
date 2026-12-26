// Package azureopenai resolves Azure deployment names without changing catalog IDs.
package azureopenai

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/openaicompletions"
	"github.com/tokove/gi/ai/api/openairesponses"
)

var resourceName = regexp.MustCompile("^[a-zA-Z0-9-]+$")

// Responses binds the Azure Responses endpoint using the Azure environment.
func Responses() ai.ProviderStreams { return bind(openairesponses.API, "responses") }

// Completions binds Azure Chat Completions.
func Completions() ai.ProviderStreams { return bind(openaicompletions.API, "chat/completions") }

func root() (*url.URL, error) {
	raw := strings.TrimSpace(os.Getenv("AZURE_OPENAI_BASE_URL"))
	if raw == "" {
		name := os.Getenv("AZURE_OPENAI_RESOURCE_NAME")
		if !resourceName.MatchString(name) {
			return nil, errors.New("azure: missing or invalid resource name or base URL")
		}
		raw = "https://" + name + ".openai.azure.com"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("azure: invalid base URL")
	}
	host := strings.ToLower(u.Hostname())
	u.Path = strings.TrimRight(u.Path, "/")
	u.Fragment = ""
	if strings.HasSuffix(host, ".openai.azure.com") || strings.HasSuffix(host, ".ai.azure.com") || strings.HasSuffix(host, ".cognitiveservices.azure.com") {
		switch u.Path {
		case "", "/openai", "/openai/v1/responses":
			u.Path = "/openai/v1"
			u.RawQuery = ""
		}
	}
	return u, nil
}
func bind(api func(string) ai.ProviderStreams, path string) ai.ProviderStreams {
	run := func(ctx context.Context, m ai.Model, in ai.Context, o ai.StreamOptions, simple *ai.SimpleStreamOptions) ai.EventStream {
		u, err := root()
		if err != nil {
			return ai.NewEventStream(func(y func(ai.StreamEvent) bool) {
				y(ai.ErrorEvent(ai.AssistantMessage{Model: m.ID, API: m.API, Provider: m.Provider}, err))
			})
		}
		deployment := m.ID
		for _, pair := range strings.Split(os.Getenv("AZURE_OPENAI_DEPLOYMENT_NAME_MAP"), ",") {
			id, value, ok := strings.Cut(pair, "=")
			if ok && strings.TrimSpace(id) == m.ID && strings.TrimSpace(value) != "" {
				deployment = strings.TrimSpace(value)
			}
		}
		hook := o.OnPayload
		o.OnPayload = func(ctx context.Context, p map[string]any, m ai.Model) (map[string]any, error) {
			p["model"] = deployment
			if hook != nil {
				return hook(ctx, p, m)
			}
			return p, nil
		}
		if o.APIKey != "" {
			o.Headers = o.Headers.Clone()
			if o.Headers == nil {
				o.Headers = make(http.Header)
			}
			o.Headers.Set("Api-Key", o.APIKey)
			o.APIKey = ""
		}
		if path == "responses" {
			v := os.Getenv("AZURE_OPENAI_API_VERSION")
			if v == "" {
				v = "v1"
			}
			q := u.Query()
			q.Set("api-version", v)
			u.RawQuery = q.Encode()
		}
		binding := api(u.String())
		if simple != nil {
			simple.StreamOptions = o
			return binding.StreamSimple(ctx, m, in, *simple)
		}
		return binding.Stream(ctx, m, in, o)
	}
	return ai.ProviderStreams{
		Stream: func(ctx context.Context, m ai.Model, in ai.Context, o ai.StreamOptions) ai.EventStream {
			return run(ctx, m, in, o, nil)
		},
		StreamSimple: func(ctx context.Context, m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.EventStream {
			return run(ctx, m, in, o.StreamOptions, &o)
		},
	}
}
