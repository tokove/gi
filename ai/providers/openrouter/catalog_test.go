package openrouter_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/auth"
	"github.com/tokove/gi/ai/providers/openrouter"
)

func TestPersonalizeCatalog(t *testing.T) {
	models := []ai.Model{
		{ID: "first", MaxTokens: 200, ContextWindow: 1000},
		{ID: "second", MaxTokens: 100, ContextWindow: 400},
	}
	status := 200
	body := `{"data":[{"id":"first","context_length":2000,
	"top_provider":{"context_length":3000,"max_completion_tokens":0},
	"pricing":{"prompt":"0.000002","completion":"0.00001","input_cache_read":"-1",
		"overrides":[{"min_prompt_tokens":800,"prompt":"0.000003"},{"min_prompt_tokens":50,"utc_start":1}]
	}}]}`
	opts := ai.FetchModelsOptions{
		Auth: auth.RequestCredentials{APIKey: "key"},
		HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != "https://openrouter.ai/api/v1/models/user" || r.Header.Get("Authorization") != "Bearer key" {
				t.Error("wrong endpoint or credential")
			}
			return response(status, body), nil
		})},
	}
	ctx := context.Background()
	got, err := openrouter.PersonalizeCatalog(ctx, models, opts)
	if err != nil || len(got) != 1 || got[0].ContextWindow != 3000 || got[0].MaxTokens != 200 {
		t.Fatal(got, err)
	}
	if got[0].Cost.Input != 2 || got[0].Cost.Output != 10 || got[0].Cost.CacheRead != 0 {
		t.Fatal(got)
	}
	if tiers := got[0].CostTiers; len(tiers) != 1 || tiers[0].Input != 3 || tiers[0].Output != 10 {
		t.Fatal(tiers)
	}
	if models[0].ContextWindow != 1000 {
		t.Fatal("mutated original catalog")
	}
	for _, code := range []int{401, 403, 404} {
		status = code
		got, err = openrouter.PersonalizeCatalog(ctx, models, opts)
		if err != nil || len(got) != 2 {
			t.Fatal(code, got, err)
		}
	}
	status = 200
	body = `{"data":null}`
	if _, err := openrouter.PersonalizeCatalog(ctx, models, opts); err == nil {
		t.Fatal("accepted invalid catalog")
	}
}
