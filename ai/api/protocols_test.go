package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/anthropicmessages"
	"github.com/tokove/gi/ai/api/googlegenerative"
	"github.com/tokove/gi/ai/api/mistralconversations"
	"github.com/tokove/gi/ai/api/openaicompletions"
	"github.com/tokove/gi/ai/api/openairesponses"
)

func simplePayload(t *testing.T, api ai.ProviderStreams, m ai.Model, opts ai.SimpleStreamOptions) map[string]any {
	t.Helper()
	stop := errors.New("payload captured")
	var payload map[string]any
	opts.OnPayload = func(_ context.Context, body map[string]any, _ ai.Model) (map[string]any, error) {
		payload = body
		return nil, stop
	}
	_, err := api.StreamSimple(context.Background(), m, ai.Context{Messages: []ai.Message{ai.User("abc")}}, opts).Result()
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	return payload
}

func TestMidConversationEffort(t *testing.T) {
	for _, tc := range []struct {
		api, list, config, baseline string
		bind                        func(string) ai.ProviderStreams
	}{
		{"openai-responses", "input", "reasoning", "medium", openairesponses.API},
		{"anthropic-messages", "messages", "output_config", "low", anthropicmessages.API},
	} {
		t.Run(tc.api, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.api == "anthropic-messages" {
					if !strings.Contains(r.Header.Get("Anthropic-Beta"), "mid-conversation-output-config") {
						t.Error("missing effort beta")
					}
					fmt.Fprint(w, "data: "+`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`+"\n\ndata: "+`{"type":"message_stop"}`+"\n\n")
				} else {
					fmt.Fprint(w, "data: "+`{"type":"response.completed","response":{"status":"completed"}}`+"\n\n")
				}
			}))
			defer server.Close()
			m := ai.Model{ID: "model", Provider: "p", API: tc.api, Reasoning: true, SupportsMidConversationEffort: true,
				ThinkingLevelMap: map[ai.ThinkingLevel]string{ai.ThinkingHigh: "xhigh", ai.ThinkingXHigh: "max"}}
			past := ai.AssistantMessage{Provider: m.Provider, API: m.API, Model: m.ID, StopReason: ai.StopReasonStop,
				ProviderThinkingLevel: "medium", Content: []ai.Content{ai.TextContent{Text: "past"}}}
			other := past
			other.Provider = "other"
			in := ai.Context{Messages: []ai.Message{ai.User("first"), other, ai.User("second"), past, ai.User("now")}}
			var body map[string]any
			opts := ai.SimpleStreamOptions{Reasoning: ai.ThinkingHigh}
			opts.OnPayload = func(_ context.Context, b map[string]any, _ ai.Model) (map[string]any, error) {
				body = b
				return b, nil
			}
			api := tc.bind(server.URL)
			for _, level := range []ai.ThinkingLevel{ai.ThinkingHigh, ai.ThinkingOff} {
				opts.Reasoning = level
				stream := api.StreamSimple(context.Background(), m, in, opts)
				want := "xhigh"
				if level == ai.ThinkingOff {
					want = ""
				}
				for ev := range stream {
					if ev.Type == ai.EventStart && ev.Partial.ProviderThinkingLevel != want {
						t.Fatal(ev.Partial)
					}
				}
				msg, err := stream.Result()
				if err != nil || msg.ProviderThinkingLevel != want {
					t.Fatal(msg, err)
				}
				items := body[tc.list].([]any)
				if want == "" {
					if len(items) != 5 || body[tc.config] != nil {
						t.Fatal(body)
					}
					continue
				}
				if len(items) != 7 || body[tc.config].(map[string]any)["effort"] != tc.baseline {
					t.Fatal(body)
				}
				for i, expected := range map[int]string{3: "medium", 6: want} {
					marker := items[i].(map[string]any)
					if marker[tc.config].(map[string]any)["effort"] != expected {
						t.Fatal(marker)
					}
					if tc.api == "anthropic-messages" {
						if marker["role"] != "system" || len(marker["content"].([]any)) != 0 {
							t.Fatal(marker)
						}
					} else if marker["type"] != "configuration_update" {
						t.Fatal(marker)
					}
				}
			}
		})
	}
}

func TestOpenAIPromptCacheKey(t *testing.T) {
	prefix := strings.Repeat("𐐀", 64)
	for name, api := range map[string]ai.ProviderStreams{
		"responses": openairesponses.API(""),
		"chat":      openaicompletions.Compat{PromptCache: true}.API(""),
	} {
		t.Run(name, func(t *testing.T) {
			opts := ai.SimpleStreamOptions{}
			opts.SessionID = prefix + "suffix"
			opts.CacheRetention = ai.CacheLong
			body := simplePayload(t, api, ai.Model{}, opts)
			if body["prompt_cache_retention"] != "24h" {
				t.Error("missing long retention")
			}
			if body["prompt_cache_key"] != prefix {
				t.Errorf("cache key = %q, want the first 64 Unicode characters", body["prompt_cache_key"])
			}
			opts.CacheRetention = ai.CacheNone
			if _, ok := simplePayload(t, api, ai.Model{}, opts)["prompt_cache_key"]; ok {
				t.Error("sent a cache key with caching disabled")
			}
		})
	}
}

func TestResponsesEffortCompatibility(t *testing.T) {
	api := openairesponses.API("https://api.openai.com/v1")
	m := ai.Model{ID: "model", Provider: "openai", Reasoning: true}
	opts := ai.SimpleStreamOptions{Reasoning: ai.ThinkingHigh}
	opts.MaxTokens = 1
	opts.APIKey = "sk-test"
	body := simplePayload(t, api, m, opts)
	if fmt.Sprint(body["max_output_tokens"]) != "16" || len(body["input"].([]any)) != 1 ||
		body["reasoning"].(map[string]any)["effort"] != "high" {
		t.Fatal(body)
	}
	m.SupportsMidConversationEffort = true
	opts.APIKey = "sign-in"
	body = simplePayload(t, api, m, opts)
	if body["max_output_tokens"] != nil || len(body["input"].([]any)) != 1 ||
		body["reasoning"].(map[string]any)["effort"] != "high" {
		t.Fatal(body)
	}
}

func TestSimpleOutputLimit(t *testing.T) {
	for _, tc := range []struct {
		api   ai.ProviderStreams
		field string
	}{
		{openaicompletions.API(""), "max_tokens"},
		{openairesponses.API(""), "max_output_tokens"},
		{mistralconversations.API(""), "max_tokens"},
		{anthropicmessages.API(""), "max_tokens"},
		{googlegenerative.API(""), "maxOutputTokens"},
	} {
		body := simplePayload(t, tc.api, ai.Model{ID: "test", ContextWindow: 8192, MaxTokens: 8192}, ai.SimpleStreamOptions{})
		if tc.field == "maxOutputTokens" {
			body = body["generationConfig"].(map[string]any)
		}
		if fmt.Sprint(body[tc.field]) != "4095" {
			t.Fatal(tc.field, body)
		}
	}
}

func TestAnthropicAnswerRoom(t *testing.T) {
	for _, tc := range []struct {
		window, request     int
		wantMax, wantBudget string
	}{
		{8192, 4096, "4095", "3071"},
		{64000, 4096, "8192", "7168"},
		{5121, 4096, "1024", "<nil>"},
	} {
		opts := ai.SimpleStreamOptions{Reasoning: ai.ThinkingHigh}
		opts.MaxTokens = tc.request
		body := simplePayload(t, anthropicmessages.API(""), ai.Model{Reasoning: true, ContextWindow: tc.window, MaxTokens: 8192}, opts)
		thinking, _ := body["thinking"].(map[string]any)
		if fmt.Sprint(body["max_tokens"]) != tc.wantMax || fmt.Sprint(thinking["budget_tokens"]) != tc.wantBudget {
			t.Fatal(body)
		}
	}
	opts := ai.SimpleStreamOptions{Reasoning: ai.ThinkingLow}
	opts.MaxTokens = 2048
	body := simplePayload(t, anthropicmessages.API(""), ai.Model{Reasoning: true, MaxTokens: 8192}, opts)
	if fmt.Sprint(body["max_tokens"]) != "4096" {
		t.Fatal(body)
	}
}

func TestGoogleThinkingBudgets(t *testing.T) {
	for _, tc := range []struct {
		id    string
		level ai.ThinkingLevel
		want  string
	}{
		{"gemini-2.5-pro", ai.ThinkingHigh, "32768"},
		{"gemini-2.5-flash", ai.ThinkingHigh, "24576"},
		{"gemini-2.5-flash-lite", ai.ThinkingMinimal, "512"},
		{"gemini-2.5-pro", ai.ThinkingMinimal, "128"},
		{"gemini-2.0-flash", ai.ThinkingHigh, "-1"},
		{"gemini-2.5-pro", ai.ThinkingMedium, "0"},
	} {
		opts := ai.SimpleStreamOptions{Reasoning: tc.level, ThinkingBudgets: map[ai.ThinkingLevel]int{ai.ThinkingMedium: 0}}
		body := simplePayload(t, googlegenerative.API(""), ai.Model{ID: tc.id, Reasoning: true}, opts)
		cfg := body["generationConfig"].(map[string]any)["thinkingConfig"].(map[string]any)
		if fmt.Sprint(cfg["thinkingBudget"]) != tc.want {
			t.Fatal(tc, cfg)
		}
	}
}

func TestProviderStreamEvent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `data: {"id":"raw","n":9007199254740993,"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`)
		fmt.Fprint(w, "\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	for name, bind := range map[string]func(string) ai.ProviderStreams{
		"chat": openaicompletions.API, "responses": openairesponses.API,
		"anthropic": anthropicmessages.API, "google": googlegenerative.API,
		"mistral": mistralconversations.API,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reg := ai.NewModels()
			m := ai.Model{ID: "model", API: name, Provider: "test"}
			p := ai.Provider{ID: m.Provider, API: bind(server.URL), Models: []ai.Model{m}}
			count := 0
			p.Defaults.OnProviderStreamEvent = func(hookCtx context.Context, event map[string]any, model ai.Model) error {
				count++
				if hookCtx.Err() != nil || model.ID != m.ID || event["n"] != json.Number("9007199254740993") {
					t.Errorf("unexpected hook arguments %v %v", model, event)
				}
				clear(event)
				if name == "chat" {
					return nil
				}
				return io.EOF
			}
			if err := reg.SetProvider(p); err != nil {
				t.Fatal(err)
			}
			in := ai.Context{Messages: []ai.Message{ai.User("question")}}
			msg, err := reg.CompleteSimple(ctx, m, in, ai.SimpleStreamOptions{})
			if name == "chat" {
				if err != nil || msg.Text() != "ok" || msg.ResponseID != "raw" {
					t.Fatal(msg, err)
				}
			} else if !errors.Is(err, io.EOF) || msg.StopReason != ai.StopReasonError {
				t.Fatal(msg, err)
			}
			opts := ai.StreamOptions{OnProviderStreamEvent: func(context.Context, map[string]any, ai.Model) error {
				cancel()
				return nil
			}}
			msg, err = reg.Complete(ctx, m, in, opts)
			if !errors.Is(err, context.Canceled) || msg.StopReason != ai.StopReasonAborted || msg.Text() != "" || count != 1 {
				t.Fatal(count, msg, err)
			}
		})
	}
}

func TestRequestHooksAndSampling(t *testing.T) {
	for name, bind := range map[string]func(string) ai.ProviderStreams{"chat": openaicompletions.API, "responses": openairesponses.API} {
		t.Run(name, func(t *testing.T) {
			attempts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil || body["replacement"] != true || body["provider"] != 1.0 {
					t.Error(body)
				}
				attempts++
				w.Header().Set("Retry-After", "0")
				if attempts == 1 {
					w.WriteHeader(429)
					return
				}
				w.WriteHeader(400)
			}))
			defer server.Close()
			model := ai.Model{ID: "id", API: name, Reasoning: true, SamplingParams: ai.SamplingParams{"top_p": 0.5, "top_k": 1},
				SamplingParamsByThinkingLevel: map[ai.ThinkingLevel]ai.SamplingParams{ai.ThinkingHigh: {"top_k": 3, "top_p": 0.7}}}
			reg := ai.NewModels()
			p := ai.Provider{ID: "p", API: bind(server.URL), Models: []ai.Model{model}, Defaults: ai.StreamOptions{SamplingParams: ai.SamplingParams{"provider": 1}}}
			if err := reg.SetProvider(p); err != nil {
				t.Fatal(err)
			}
			model.SamplingParamsByThinkingLevel[ai.ThinkingHigh]["top_k"] = 9
			model, err := reg.Model("p", "id")
			if err != nil {
				t.Fatal(err)
			}
			payloads := 0
			var statuses []int
			opts := ai.SimpleStreamOptions{Reasoning: ai.ThinkingMax}
			opts.MaxRetries = 1
			opts.SamplingParams = ai.SamplingParams{"top_p": 0.9}
			opts.OnPayload = func(_ context.Context, body map[string]any, m ai.Model) (map[string]any, error) {
				payloads++
				if m.ID != "id" || fmt.Sprint(body["top_k"]) != "3" || fmt.Sprint(body["top_p"]) != "0.9" {
					t.Fatal(body)
				}
				return map[string]any{"replacement": true, "provider": body["provider"]}, nil
			}
			opts.OnResponse = func(_ context.Context, meta ai.ProviderResponse, _ ai.Model) error {
				statuses = append(statuses, meta.StatusCode)
				meta.Headers.Set("Retry-After", "999")
				return nil
			}
			_, err = reg.CompleteSimple(context.Background(), model, ai.Context{Messages: []ai.Message{ai.User("test")}}, opts)
			if err == nil || payloads != 1 || !slices.Equal(statuses, []int{429, 400}) {
				t.Fatal(err, payloads, statuses)
			}
		})
	}
}

func TestHookErrors(t *testing.T) {
	stop := errors.New("stop")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer server.Close()
	api := openairesponses.API(server.URL)
	for _, opts := range []ai.StreamOptions{
		{OnPayload: func(context.Context, map[string]any, ai.Model) (map[string]any, error) { return nil, stop }},
		{OnResponse: func(context.Context, ai.ProviderResponse, ai.Model) error { return stop }},
	} {
		_, err := api.Stream(context.Background(), ai.Model{}, ai.Context{}, opts).Result()
		if !errors.Is(err, stop) {
			t.Fatal(err)
		}
	}
}

func TestProtocolStreams(t *testing.T) {
	cases := []struct {
		name              string
		bind              func(string) ai.ProviderStreams
		path, header, key string
		request           []string
		events            []string
	}{
		{
			name:    "openai-responses",
			bind:    openairesponses.API,
			path:    "/responses",
			header:  "Authorization",
			key:     "Bearer token",
			request: []string{`"instructions":"system"`, `"prompt_cache_key":"session"`, `"effort":"high"`},
			events: []string{
				`{"type":"response.output_item.added","item":{"type":"reasoning"}}`,
				`{"type":"response.reasoning_summary_text.delta","delta":"reason"}`,
				`{"type":"response.output_item.done","item":{"type":"reasoning","encrypted_content":"opaque"}}`,
				`{"type":"response.output_item.added","item":{"type":"message","id":"msg_1"}}`,
				`{"type":"response.output_text.delta","delta":"ok"}`,
				`{"type":"response.output_item.done","item":{"type":"message"}}`,
				`{"type":"response.output_item.added","item":{"type":"function_call","name":"f","call_id":"c"}}`,
				`{"type":"response.function_call_arguments.delta","delta":"{\"x\":"}`,
				`{"type":"response.function_call_arguments.delta","delta":"1}"}`,
				`{"type":"response.output_item.done","item":{"type":"function_call","arguments":"{\"x\":1}"}}`,
				`{"type":"response.completed","response":{"id":"r","usage":{` +
					`"input_tokens":10,"input_tokens_details":{"cached_tokens":3},"output_tokens":5}}}`,
			},
		},
		{
			name:    "anthropic-messages",
			bind:    anthropicmessages.API,
			path:    "/v1/messages",
			header:  "X-Api-Key",
			key:     "token",
			request: []string{`"text":"system"`, `"ttl":"1h"`, `"budget_tokens":2048`},
			events: []string{
				`{"type":"message_start","message":{"id":"r","usage":{"input_tokens":7,"cache_read_input_tokens":3}}}`,
				`{"type":"content_block_start","content_block":{"type":"thinking","thinking":"reason"}}`,
				`{"type":"content_block_delta","delta":{"type":"signature_delta","signature":"opaque"}}`,
				`{"type":"content_block_stop"}`,
				`{"type":"content_block_start","content_block":{"type":"text","text":""}}`,
				`{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}`,
				`{"type":"content_block_stop"}`,
				`{"type":"content_block_start","content_block":{"type":"tool_use","id":"c","name":"f","input":{}}}`,
				`{"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":"{\"x\":1}"}}`,
				`{"type":"content_block_stop"}`,
				`{"type":"message_delta","usage":{"output_tokens":5},"delta":{"stop_reason":"tool_use"}}`,
				`{"type":"message_stop"}`,
			},
		},
		{
			name:    "google-generative-ai",
			bind:    googlegenerative.API,
			path:    "/models/model:streamGenerateContent?alt=sse",
			header:  "X-Goog-Api-Key",
			key:     "token",
			request: []string{`"systemInstruction"`, `"thinkingBudget":2048`, `"parametersJsonSchema"`},
			events: []string{
				`{"responseId":"r","candidates":[{"content":{"parts":[{"text":"rea","thought":true,"thoughtSignature":"old"}]}}]}`,
				`{"candidates":[{"content":{"parts":[{"text":"son","thought":true,"thoughtSignature":"opaque"}]}}]}`,
				`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`,
				`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"f","id":"c","args":{"x":1}}}]},"finishReason":"STOP"}],` +
					`"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":3,"candidatesTokenCount":4,` +
					`"thoughtsTokenCount":1,"totalTokenCount":15}}`,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RequestURI() != tc.path || r.Header.Get(tc.header) != tc.key {
					t.Error("wrong endpoint or authentication")
				}
				b, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				for _, key := range tc.request {
					if !strings.Contains(string(b), key) {
						t.Errorf("missing %s in %s", key, b)
					}
				}
				for _, data := range tc.events {
					fmt.Fprintf(w, "data: %s\n\n", strings.ReplaceAll(data, "\n", "\ndata: "))
				}
			}))
			defer server.Close()

			input := ai.Context{
				SystemPrompt: "system",
				Messages:     []ai.Message{ai.User("question")},
				Tools:        []ai.Tool{{Name: "f", Parameters: []byte(`{"type":"object"}`)}},
			}
			opts := ai.SimpleStreamOptions{
				StreamOptions:   ai.StreamOptions{APIKey: "token", SessionID: "session", CacheRetention: ai.CacheLong},
				Reasoning:       ai.ThinkingHigh,
				ThinkingBudgets: map[ai.ThinkingLevel]int{ai.ThinkingHigh: 2048},
			}
			model := ai.Model{ID: "model", API: tc.name, Reasoning: true}
			stream := tc.bind(server.URL).StreamSimple(context.Background(), model, input, opts)
			var ends []ai.EventType
			for e := range stream {
				switch e.Type {
				case ai.EventThinkingEnd, ai.EventTextEnd, ai.EventToolCallEnd, ai.EventDone:
					ends = append(ends, e.Type)
				}
			}
			msg, err := stream.Result()
			if err != nil {
				t.Fatal(err)
			}
			want := []ai.EventType{ai.EventThinkingEnd, ai.EventTextEnd, ai.EventToolCallEnd, ai.EventDone}
			if !slices.Equal(ends, want) || msg.ResponseID != "r" || msg.StopReason != ai.StopReasonToolUse || msg.Text() != "ok" {
				t.Fatalf("events %v, message %+v", ends, msg)
			}
			if u := msg.Usage; u.Input != 7 || u.CacheRead != 3 || u.Output != 5 || u.TotalTokens != 15 {
				t.Fatal(u)
			}
			if thought := msg.Content[0].(ai.ThinkingContent); thought.Thinking != "reason" || thought.ThinkingSignature != "opaque" {
				t.Fatal(thought)
			}
			call := msg.Content[2].(ai.ToolCall)
			if call.Name != "f" || call.ID != "c" || string(call.Arguments) != `{"x":1}` {
				t.Fatal(call)
			}
		})
	}
}

func TestInterruptedStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `data: {"type":"response.output_item.added","item":{"type":"function_call","name":"f","call_id":"c"}}`)
		fmt.Fprintln(w)
	}))
	defer server.Close()
	for _, abort := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		stream := openairesponses.API(server.URL).Stream(ctx, ai.Model{}, ai.Context{}, ai.StreamOptions{})
		for e := range stream {
			if abort && e.Type == ai.EventToolCallStart {
				cancel()
			}
		}
		msg, err := stream.Result()
		cancel()
		want := io.ErrUnexpectedEOF
		if abort {
			want = context.Canceled
		}
		if !errors.Is(err, want) || len(msg.Content) != 0 {
			t.Fatal(err, msg)
		}
	}
}

func TestProviderStreamFailures(t *testing.T) {
	for _, tc := range []struct {
		name            string
		bind            func(string) ai.ProviderStreams
		event           string
		retry, overflow bool
	}{
		{"responses overflow", openairesponses.API, `{"type":"response.failed","response":{"error":{"code":"context_length_exceeded","message":"secret"}}}`, false, true},
		// Pi #10920. Gateways can report a transient failure without a code.
		{"responses gateway", openairesponses.API, `{"type":"response.failed","response":{"error":{"message":"unable to forward upstream: secret"}}}`, true, false},
		{"responses server", openairesponses.API, `{"type":"response.failed","response":{"error":{"code":"server_error","message":"secret"}}}`, true, false},
		{"responses done error", openairesponses.API, `{"type":"response.done","response":{"status":"failed","error":{"code":"server_error"}}}`, true, false},
		{"responses malformed error", openairesponses.API, `{"type":"response.failed","response":{"error":{"message":{"input":"503 secret"}}}}`, false, false},
		{"responses overflow priority", openairesponses.API, `{"type":"error","code":"context_length_exceeded","message":"server error: secret"}`, false, true},
		{"responses quota", openairesponses.API, `{"type":"error","error":{"code":"insufficient_quota","message":"429 secret"}}`, false, false},
		{"responses filter", openairesponses.API, `{"type":"response.incomplete","response":{"incomplete_details":{"reason":"content_filter"},"output":[{"text":"503 secret"}]}}`, false, false},
		{"chat error", openaicompletions.API, `{"choices":[{"finish_reason":"error"}]}`, true, false},
		{"chat rate", openaicompletions.API, `{"error":{"code":"rate_limit_exceeded","message":"secret"}}`, true, false},
		{"chat network", openaicompletions.API, `{"choices":[{"finish_reason":"network_error"}]}`, true, false},
		{"chat quota", openaicompletions.API, `{"error":{"code":1308,"message":"429 secret"}}`, false, false},
		{"chat filter", openaicompletions.API, `{"choices":[{"finish_reason":"content_filter"}]}`, false, false},
		{"anthropic server", anthropicmessages.API, `{"type":"error","error":{"type":"api_error","message":"secret"}}`, true, false},
		{"anthropic quota", anthropicmessages.API, `{"type":"error","error":{"type":"api_error","message":"Monthly quota exceeded: secret"}}`, false, false},
		{"mistral error", mistralconversations.API, `{"choices":[{"finish_reason":"error"}]}`, true, false},
		// Pi #12622. Malformed model output can be temporary, malformed tool calls are distinct.
		{"google malformed", googlegenerative.API, `{"candidates":[{"finishReason":"MALFORMED_RESPONSE"}]}`, true, false},
		{"google tool", googlegenerative.API, `{"candidates":[{"finishReason":"MALFORMED_FUNCTION_CALL"}]}`, false, false},
		{"google safety", googlegenerative.API, `{"candidates":[{"finishReason":"SAFETY"}]}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, "data: %s\n\n", tc.event)
			}))
			defer server.Close()
			msg, err := tc.bind(server.URL).Stream(context.Background(), ai.Model{ID: "m"}, ai.Context{}, ai.StreamOptions{}).Result()
			if err == nil || msg.StopReason != ai.StopReasonError || strings.Contains(err.Error()+msg.ErrorMessage, "secret") {
				t.Fatal("expected a sanitized stream error")
			}
			if errors.Is(err, ai.ErrContextOverflow) != tc.overflow || ai.IsContextOverflow(msg, 0) != tc.overflow {
				t.Errorf("overflow classification: %v", err)
			}
			if ai.IsRetryableAssistantError(msg, err) != tc.retry || ai.IsRetryableAssistantError(msg, nil) != tc.retry {
				t.Errorf("retry classification: %v, diagnostic %q", err, msg.ErrorMessage)
			}
		})
	}
}

func TestChatFinishAliases(t *testing.T) {
	for _, tc := range []struct {
		event string
		want  ai.StopReason
	}{
		{`{"choices":[{"delta":{"content":"ok"},"finish_reason":"end"}]}`, ai.StopReasonStop},
		{`{"choices":[{"delta":{"tool_calls":[{"id":"a","function":{"name":"f","arguments":"{}"}}]},"finish_reason":"function_call"}]}`, ai.StopReasonToolUse},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", tc.event)
		}))
		t.Cleanup(server.Close)
		msg, err := openaicompletions.API(server.URL).Stream(context.Background(), ai.Model{}, ai.Context{}, ai.StreamOptions{}).Result()
		if err != nil || msg.StopReason != tc.want || len(msg.Content) != 1 {
			t.Fatal(msg, err)
		}
	}
}

func TestProtocolHTTPErrors(t *testing.T) {
	protocols := map[string]func(string) ai.ProviderStreams{
		"openai-completions":    openaicompletions.API,
		"openai-responses":      openairesponses.API,
		"anthropic-messages":    anthropicmessages.API,
		"google-generative-ai":  googlegenerative.API,
		"mistral-conversations": mistralconversations.API,
	}
	cases := []struct {
		name     string
		status   int
		body     string
		overflow bool
	}{
		{"unauthorized", http.StatusUnauthorized, `{"error":{"message":"invalid key"}}`, false},
		{"wrapped_overflow", http.StatusBadRequest, `{"error":{"code":"context_length_exceeded","message":"too long"}}`, true},
		{"wrapped_quota", http.StatusTooManyRequests, `{"error":{"code":"insufficient_quota","message":"quota"}}`, false},
	}
	for apiName, bind := range protocols {
		for _, tc := range cases {
			t.Run(apiName+"/"+tc.name, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.status)
					io.WriteString(w, tc.body)
				}))
				defer server.Close()

				model := ai.Model{ID: "model", API: apiName, Provider: "test"}
				msg, err := bind(server.URL).StreamSimple(context.Background(), model, ai.Context{
					Messages: []ai.Message{ai.User("hello")},
				}, ai.SimpleStreamOptions{}).Result()
				if err == nil || msg.StopReason != ai.StopReasonError {
					t.Fatalf("got msg=%+v err=%v, want StopReasonError", msg, err)
				}
				var httpErr *ai.HTTPError
				if !errors.As(err, &httpErr) || httpErr.StatusCode != tc.status {
					t.Fatalf("errors.As(*ai.HTTPError) = (%v, %+v), want status %d (err=%v)", errors.As(err, &httpErr), httpErr, tc.status, err)
				}
				if errors.Is(err, ai.ErrContextOverflow) != tc.overflow {
					t.Fatalf("errors.Is(ErrContextOverflow) = %v, want %v (err=%v)", errors.Is(err, ai.ErrContextOverflow), tc.overflow, err)
				}
			})
		}
	}
}
