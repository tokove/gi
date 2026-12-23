package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

func TestStreamProxy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/stream" || r.Header.Get("Authorization") != "Bearer proxy-key" {
			t.Error("unexpected request")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || strings.Contains(string(body), "private") || strings.Contains(string(body), "proxy-key") {
			t.Error("request exposed private data or failed to read")
		}
		var req struct {
			Model   struct{ ID string }
			Context struct {
				Messages []struct {
					Role       string
					ToolsAdded []ai.Tool
					Content    json.RawMessage
				}
			}
			Options struct {
				MaxTokens           int
				MaxRetryDelayMS     int `json:"maxRetryDelayMs"`
				SessionID           string
				Transport           string
				Metadata            map[string]string
				SamplingParams      map[string]float64
				DisableContinuation bool
			}
		}
		if json.Unmarshal(body, &req) != nil || req.Model.ID != "model" || req.Options.MaxTokens != 200 ||
			req.Options.MaxRetryDelayMS != 100 || req.Options.SessionID != "s" ||
			req.Options.Transport != "sse" || req.Options.Metadata["key"] != "value" ||
			req.Options.SamplingParams["top_p"] != 0.9 || !req.Options.DisableContinuation {
			t.Error("incorrect request options")
		}
		msgs := req.Context.Messages
		if len(msgs) != 4 || msgs[0].Role != "system" || string(msgs[0].Content) != "\"base\"" || len(msgs[0].ToolsAdded) != 1 ||
			msgs[3].Role != "toolResult" || !strings.Contains(string(msgs[2].Content), "toolCall") {
			t.Error("incorrect transcript")
		}
		io.WriteString(w, `data: {"type":"start"}

data: {"type":"thinking_start","contentIndex":0}
data: {"type":"thinking_delta","contentIndex":0,"delta":"think"}
data: {"type":"thinking_end","contentIndex":0,"contentSignature":"signature"}
data: {"type":"text_start","contentIndex":1}
data: {"type":"text_delta","contentIndex":1,"delta":"hi"}
data: {"type":"toolcall_start","contentIndex":2,"id":"id","toolName":"lookup"}
data: {"type":"toolcall_delta","contentIndex":2,"delta":"{\"value\":\"hel"}
data: {"type":"text_end","contentIndex":1,"contentSignature":"text-id"}
data: {"type":"toolcall_delta","contentIndex":2,"delta":"lo\"}"}
data: {"type":"toolcall_end","contentIndex":2,"toolCall":{"id":"id","name":"lookup","namespace":"dynamic","arguments":{"value":"hello"}}}
data: {"type":"done","reason":"toolUse","usage":{"input":10,"totalTokens":12,"cost":{"total":0.5}},"providerThinkingLevel":"high"}`)
	}))
	defer server.Close()
	input := ai.Context{SystemPrompt: "base", Tools: []ai.Tool{lookup().Tool},
		Messages: []ai.Message{ai.User("hello"), ai.AssistantMessage{Content: []ai.Content{invoke("prev")}},
			ai.ToolResultMessage{ToolCallID: "prev", ToolName: "lookup", Details: "private"}}}
	opts := agent.ProxyStreamOptions{ProxyURL: server.URL, AuthToken: "proxy-key"}
	opts.APIKey = "private"
	opts.Transport = "sse"
	opts.Metadata = map[string]any{"key": "value"}
	opts.SamplingParams = map[string]any{"top_p": 0.9}
	opts.DisableContinuation = true
	opts.MaxTokens = 200
	opts.SessionID = "s"
	opts.MaxRetryDelay = 100 * time.Millisecond
	stream := agent.StreamProxy(context.Background(), ai.Model{ID: "model", Headers: http.Header{"X-Key": {"private"}}}, input, opts)
	var events []ai.StreamEvent
	for e := range stream {
		events = append(events, e)
	}
	m, err := stream.Result()
	if err != nil || len(events) != 12 || len(m.Content) != 3 || m.StopReason != ai.StopReasonToolUse || m.ProviderThinkingLevel != "high" ||
		m.Usage.TotalTokens != 12 || m.Usage.Cost.Total != 0.5 {
		t.Fatal(m, err, len(events))
	}
	if m.Content[0].(ai.ThinkingContent).ThinkingSignature != "signature" || m.Content[1].(ai.TextContent).TextSignature != "text-id" ||
		m.Content[2].(ai.ToolCall).Namespace != "dynamic" || events[10].Block.(ai.ToolCall).Namespace != "dynamic" {
		t.Fatal(m)
	}
	preview := events[7].Partial.Content[2].(ai.ToolCall)
	if string(preview.Arguments) != `{"value":"hel"}` || preview.Namespace != "" || events[4].Partial.Content[1].(ai.TextContent).Text != "" {
		t.Fatal(preview)
	}
}

func TestProxyFailures(t *testing.T) {
	const start = "data: {\"type\":\"start\"}\n"
	for _, tc := range []struct{ name, body string }{
		{"eof", start},
		{"bad json", start + "data: {"},
		{"missing block", start + `data: {"type":"text_delta","contentIndex":0}`},
		{"unfinished tool", start + "data: {\"type\":\"toolcall_start\",\"contentIndex\":0}\n" + `data: {"type":"done","reason":"toolUse"}`},
		{"remote", `data: {"type":"error","reason":"error","errorMessage":"failed","usage":{"input":3}}`},
		{"http", "private"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.name == "http" {
					w.WriteHeader(403)
				}
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			m, err := agent.StreamProxy(context.Background(), ai.Model{}, ai.Context{}, agent.ProxyStreamOptions{ProxyURL: server.URL}).Result()
			if err == nil || strings.Contains(err.Error(), "private") || m.StopReason != ai.StopReasonError || tc.name == "remote" && m.Usage.Input != 3 {
				t.Fatal(m, err)
			}
		})
	}
}

func TestProxyCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "data: {\"type\":\"start\"}\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))
	defer server.Close()
	stream := agent.StreamProxy(ctx, ai.Model{}, ai.Context{}, agent.ProxyStreamOptions{ProxyURL: server.URL})
	for e := range stream {
		if e.Type == ai.EventStart {
			cancel()
		}
	}
	m, err := stream.Result()
	if !errors.Is(err, context.Canceled) || m.StopReason != ai.StopReasonAborted {
		t.Fatal(m, err)
	}
}
