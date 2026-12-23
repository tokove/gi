package providers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/providers/anthropic"
	"github.com/tokove/gi/ai/providers/cerebras"
	"github.com/tokove/gi/ai/providers/google"
	"github.com/tokove/gi/ai/providers/groq"
	"github.com/tokove/gi/ai/providers/huggingface"
	"github.com/tokove/gi/ai/providers/meta"
	"github.com/tokove/gi/ai/providers/minimax"
	"github.com/tokove/gi/ai/providers/mistral"
	"github.com/tokove/gi/ai/providers/nvidia"
	"github.com/tokove/gi/ai/providers/openai"
	"github.com/tokove/gi/ai/providers/openrouter"
	"github.com/tokove/gi/ai/providers/together"
	"github.com/tokove/gi/ai/providers/xai"
	"github.com/tokove/gi/ai/providers/zai"
)

func TestCatalogs(t *testing.T) {
	registry := ai.NewModels()
	for _, tc := range []struct {
		newProvider func() ai.Provider
		env         string
		size        int
	}{
		{cerebras.New, "CEREBRAS_API_KEY", 2},
		{huggingface.New, "HF_TOKEN", 88},
		{meta.New, "META_API_KEY", 8},
		{minimax.New, "MINIMAX_API_KEY", 5},
		{nvidia.New, "NVIDIA_API_KEY", 13},
		{together.New, "TOGETHER_API_KEY", 24},
		{zai.New, "ZAI_API_KEY", 8},
		{openai.New, "OPENAI_API_KEY", 42},
		{anthropic.New, "ANTHROPIC_API_KEY", 16},
		{google.New, "GEMINI_API_KEY", 24},
		{groq.New, "GROQ_API_KEY", 4},
		{mistral.New, "MISTRAL_API_KEY", 22},
		{xai.New, "XAI_API_KEY", 4},
		{openrouter.New, "OPENROUTER_API_KEY", 412},
	} {
		provider := tc.newProvider()
		if err := registry.SetProvider(provider); err != nil {
			t.Fatal(err)
		}
		t.Setenv(tc.env, "test-key")
		if key, err := provider.APIKey(context.Background()); err != nil || key != "test-key" {
			t.Fatal(provider.ID, "key resolution failed")
		}
		models, err := registry.ListModels(provider.ID)
		if err != nil || len(models) != tc.size {
			t.Fatal(provider.ID, err, len(models))
		}
		for _, m := range models {
			if m.Name == "" || m.ContextWindow <= 0 || len(m.Input) == 0 || m.Provider != provider.ID {
				t.Fatalf("invalid catalog entry %s/%s", provider.ID, m.ID)
			}
		}
		provider.Models[0].Input[0] = "mutated"
		if tc.newProvider().Models[0].Input[0] == "mutated" {
			t.Fatal("shared catalog")
		}
	}
	m, err := registry.Model("openai", "gpt-4.1-mini")
	if err != nil || m.Cost.Input == 0 || m.API != "openai-responses" {
		t.Fatal(m, err)
	}
	m, err = registry.Model("anthropic", "claude-sonnet-5-5")
	if err != nil || !m.AdaptiveThinking || !m.DisableTemperature || ai.ClampThinkingLevel(m, ai.ThinkingOff) != ai.ThinkingLow {
		t.Fatal(m, err)
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenRouterDispatch(t *testing.T) {
	p := openrouter.New()
	registry := ai.NewModels()
	if err := registry.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		api, path, header, key, fixture string
	}{
		{
			api:     "openai-completions",
			path:    "/api/v1/chat/completions",
			header:  "Authorization",
			key:     "Bearer explicit",
			fixture: `data: {"choices":[{"delta":{"reasoning":"why","content":"ok"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n",
		},
		{
			api:    "anthropic-messages",
			path:   "/api/v1/messages",
			header: "X-Api-Key",
			key:    "explicit",
			fixture: `data: {"type":"content_block_start","content_block":{"type":"text","text":"ok"}}` + "\n\n" +
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}` + "\n\n" +
				`data: {"type":"message_stop"}` + "\n\n",
		},
	} {
		t.Run(tc.api, func(t *testing.T) {
			var model ai.Model
			for _, m := range p.Models {
				if m.API == tc.api && m.Reasoning {
					model = m
					break
				}
			}
			client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				if r.URL.String() != "https://openrouter.ai"+tc.path || r.Header.Get(tc.header) != tc.key {
					return nil, fmt.Errorf("wrong endpoint or authentication for %s", tc.api)
				}
				b, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				if tc.api == "openai-completions" && !strings.Contains(string(b), `"reasoning":{"effort":`) {
					return nil, fmt.Errorf("missing OpenRouter effort")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.fixture))}, nil
			})}
			input := ai.Context{Messages: []ai.Message{ai.User("hi")}}
			opts := ai.SimpleStreamOptions{
				StreamOptions: ai.StreamOptions{APIKey: "explicit", HTTPClient: client},
				Reasoning:     ai.ThinkingHigh,
			}
			msg, err := registry.CompleteSimple(context.Background(), model, input, opts)
			if err != nil || msg.Text() != "ok" {
				t.Fatal(msg, err)
			}
			if tc.api == "openai-completions" && msg.Content[0].(ai.ThinkingContent).Thinking != "why" {
				t.Fatal(msg)
			}
		})
	}
}

func TestProviderRequests(t *testing.T) {
	cases := []struct {
		newProvider func() ai.Provider
		url, limit  string
	}{
		{cerebras.New, "https://api.cerebras.ai/v1/chat/completions", "max_completion_tokens"},
		{huggingface.New, "https://router.huggingface.co/v1/chat/completions", "max_completion_tokens"},
		{meta.New, "https://api.meta.ai/v1/responses", "max_output_tokens"},
		{minimax.New, "https://api.minimax.io/anthropic/v1/messages", "max_tokens"},
		{nvidia.New, "https://integrate.api.nvidia.com/v1/chat/completions", "max_tokens"},
		{together.New, "https://api.together.ai/v1/chat/completions", "max_tokens"},
		{zai.New, "https://api.z.ai/api/coding/paas/v4/chat/completions", "max_tokens"},
	}
	for _, tc := range cases {
		p := tc.newProvider()
		t.Run(p.ID, func(t *testing.T) {
			registry := ai.NewModels()
			if err := registry.SetProvider(p); err != nil {
				t.Fatal(err)
			}
			model := p.Models[0]
			for _, m := range p.Models {
				if m.Reasoning {
					model = m
					break
				}
			}
			client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				if r.URL.String() != tc.url || r.Method != "POST" {
					t.Error("incorrect endpoint")
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					return nil, err
				}
				if body[tc.limit] != float64(5000) || body["model"] != model.ID {
					t.Error("incorrect model or limit")
				}
				if model.DisableReasoningEffort && body["reasoning_effort"] != nil {
					t.Error("unsupported reasoning effort")
				}
				header, key := "Authorization", "Bearer key"
				data := `data: {"choices":[{"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
				switch p.ID {
				case "meta":
					data = `data: {"type":"response.completed","response":{"status":"completed"}}` + "\n\n"
				case "minimax":
					header, key = "X-Api-Key", "key"
					data = `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}` + "\n\n" +
						`data: {"type":"message_stop"}` + "\n\n"
				case "together":
					reasoning, _ := body["reasoning"].(map[string]any)
					if reasoning["enabled"] != true {
						t.Error("reasoning disabled")
					}
				case "zai":
					thinking, _ := body["thinking"].(map[string]any)
					if thinking["type"] != "enabled" || thinking["clear_thinking"] != false || body["tool_stream"] != true {
						t.Error("incorrect Z.AI switches")
					}
				}
				if r.Header.Get(header) != key {
					t.Error("incorrect credential")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
			})}
			opts := ai.SimpleStreamOptions{
				StreamOptions: ai.StreamOptions{HTTPClient: client, APIKey: "key", MaxTokens: 5000},
				Reasoning:     ai.ThinkingHigh,
			}
			input := ai.Context{
				Messages: []ai.Message{ai.User("hello")},
				Tools:    []ai.Tool{{Name: "test", Parameters: json.RawMessage(`{"type":"object"}`)}},
			}
			msg, err := registry.CompleteSimple(context.Background(), model, input, opts)
			if err != nil || msg.StopReason != ai.StopReasonStop {
				t.Fatal(err, msg.StopReason)
			}
		})
	}
}
