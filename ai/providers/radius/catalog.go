package radius

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/device"
)

// Only import model metadata. The gateway cannot supply arbitrary HTTP
// headers, credentials, model endpoints or protocol implementations.
type entry struct {
	ID, Name                 string
	Reasoning                *bool
	Input, Output            []string
	ContextWindow, MaxTokens *int
	ThinkingLevelMap         map[ai.ThinkingLevel]string
	Cost                     *struct {
		ai.ModelCost
		Tiers []ai.CostTier
	}
}

func fetchModels(ctx context.Context, opts ai.FetchModelsOptions) ([]ai.Model, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, gateway+"/v1/config", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if header := opts.Auth.Headers.Get("Authorization"); header != "" {
		req.Header.Set("Authorization", header)
	} else if opts.Auth.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+opts.Auth.APIKey)
	}
	res, err := device.Client(opts.HTTPClient).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &ai.HTTPError{StatusCode: res.StatusCode}
	}
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	var config struct {
		BaseURL                  string
		Models, Decision, Images []json.RawMessage
	}
	if len(data) > limit || json.Unmarshal(data, &config) != nil || config.Models == nil || strings.TrimRight(config.BaseURL, "/") != gateway+"/v1" {
		return nil, errors.New("radius: invalid catalog or unexpected API endpoint")
	}
	var out []ai.Model
	for _, group := range []struct {
		kind  ai.ModelType
		api   string
		items []json.RawMessage
	}{
		{ai.ModelTypeChat, "pi-messages", config.Models},
		{ai.ModelTypeClassifier, "pi-decision", config.Decision},
		{ai.ModelTypeImage, "pi-image", config.Images},
	} {
		for _, row := range group.items {
			var e entry
			if json.Unmarshal(row, &e) != nil || e.ID == "" || e.Name == "" || e.Input == nil || e.Cost == nil {
				continue
			}
			m := ai.Model{
				ID: e.ID, Name: e.Name, Type: group.kind, API: group.api,
				Input: e.Input, Cost: e.Cost.ModelCost, CostTiers: e.Cost.Tiers,
			}
			if group.kind == ai.ModelTypeImage {
				if !slices.Contains(e.Output, "image") {
					continue
				}
				m.Input = slices.DeleteFunc(e.Input, unsupported)
				m.Output = slices.DeleteFunc(e.Output, unsupported)
			} else {
				if e.ContextWindow == nil {
					continue
				}
				m.ContextWindow = *e.ContextWindow
				if group.kind == ai.ModelTypeChat {
					if e.Reasoning == nil || e.MaxTokens == nil {
						continue
					}
					m.MaxTokens = *e.MaxTokens
					m.Reasoning = *e.Reasoning
					m.ThinkingLevelMap = e.ThinkingLevelMap
				}
			}
			out = append(out, m)
		}
	}
	return out, ctx.Err()
}

func unsupported(kind string) bool { return kind != "text" && kind != "image" }
