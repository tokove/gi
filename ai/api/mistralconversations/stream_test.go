package mistralconversations_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/mistralconversations"
)

func TestStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("X-Affinity") != "session" || r.Header.Get("Authorization") != "Bearer key" {
			t.Error("incorrect endpoint or headers")
		}
		var body struct {
			Mode     string `json:"prompt_mode"`
			Key      string `json:"prompt_cache_key"`
			Messages []struct {
				Calls []struct{ ID string } `json:"tool_calls"`
				ID    string                `json:"tool_call_id"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if body.Mode != "reasoning" || body.Key != "session" || len(body.Messages) != 2 || len(body.Messages[0].Calls) != 1 {
			t.Error("missing request fields")
			return
		}
		id := body.Messages[0].Calls[0].ID
		if len(id) != 9 || body.Messages[1].ID != id {
			t.Error("unpaired tool IDs")
		}
		events := []string{
			`{"choices":[{"delta":{"content":[{"type":"thinking","thinking":[{"text":"why"}]}]}}]}`,
			`{"choices":[{"delta":{"content":""}}]}`,
			`{"choices":[{"delta":{"content":[{"type":"text","text":"answer"}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"abcdef123","function":{"name":"one","arguments":"{\"x\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"null","function":{"name":"two","arguments":{"y":2}}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":"tool_calls"}],` +
				`"usage":{"prompt_tokens":12,"num_cached_tokens":3,"completion_tokens":5}}`,
		}
		for _, event := range events {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	defer server.Close()
	input := ai.Context{Messages: []ai.Message{
		ai.AssistantMessage{Model: "foreign", Content: []ai.Content{ai.ToolCall{ID: "foreign.tool.1", Name: "f"}}},
		ai.ToolResultMessage{ToolCallID: "foreign.tool.1", ToolName: "f", IsError: true},
	}}
	model := ai.Model{ID: "m", API: "mistral-conversations", Reasoning: true}
	opts := ai.SimpleStreamOptions{
		StreamOptions: ai.StreamOptions{APIKey: "key", SessionID: "session"},
		Reasoning:     ai.ThinkingHigh,
	}
	stream := mistralconversations.API(server.URL).StreamSimple(context.Background(), model, input, opts)
	var ends int
	for e := range stream {
		if e.Type == ai.EventToolCallEnd {
			ends++
		}
	}
	msg, err := stream.Result()
	if err != nil || len(msg.Content) != 4 || msg.Text() != "answer" || msg.StopReason != ai.StopReasonToolUse || ends != 2 {
		t.Fatal(msg, err)
	}
	if msg.Content[0].(ai.ThinkingContent).Thinking != "why" {
		t.Fatal(msg.Content)
	}
	first, second := msg.Content[2].(ai.ToolCall), msg.Content[3].(ai.ToolCall)
	if string(first.Arguments) != `{"x":1}` || string(second.Arguments) != `{"y":2}` || len(second.ID) != 9 {
		t.Fatal(first, second)
	}
	if u := msg.Usage; u.Input != 9 || u.CacheRead != 3 || u.TotalTokens != 17 {
		t.Fatal(u)
	}
}

func TestEffortAndLength(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["reasoning_effort"] != "high" || body["prompt_mode"] != nil || r.Header.Get("X-Affinity") != "" {
			t.Error(body)
		}
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"partial"},"finish_reason":"model_length"}]}`)
		fmt.Fprintln(w)
	}))
	defer server.Close()
	m := ai.Model{ID: "m", Reasoning: true, ThinkingLevelMap: map[ai.ThinkingLevel]string{ai.ThinkingHigh: "high"}}
	opts := ai.SimpleStreamOptions{Reasoning: ai.ThinkingHigh, StreamOptions: ai.StreamOptions{SessionID: "skip", CacheRetention: ai.CacheNone}}
	msg, err := mistralconversations.API(server.URL).StreamSimple(context.Background(), m, ai.Context{}, opts).Result()
	if err != nil || msg.StopReason != ai.StopReasonLength || msg.Text() != "partial" {
		t.Fatal(msg, err)
	}
}
