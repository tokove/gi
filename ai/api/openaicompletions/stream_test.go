package openaicompletions_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/openaicompletions"
)

var testModel = ai.Model{Provider: "test", ID: "chat", Reasoning: true, API: "openai-completions"}

func serve(t *testing.T, h http.HandlerFunc) ai.StreamFunc {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return openaicompletions.Compat{ThinkingFormat: "deepseek"}.API(server.URL + "/v1/").StreamSimple
}

func TestStream(t *testing.T) {
	const transcript = `: keepalive

data: {"id":"abc","model":"actual","choices":[{"delta":{"role":"assistant","reasoning_content":"think"}}]}

data: {"choices":[{"delta":{"content":"Hi"}}]}

data: {"choices":[{"delta":{"content":"!"}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"one","function":{"name":"look","arguments":"{"}},{"index":1,"id":"two","function":{"name":"time","arguments":"{}"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"up","arguments":"\u0022id\u0022:9007199254740993}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],
data: "usage":{"prompt_tokens":20,"prompt_tokens_details":{"cached_tokens":5},"completion_tokens":6,"completion_tokens_details":{"reasoning_tokens":3},"total_tokens":26}}

data: [DONE]

`
	stream := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer key" {
			t.Error("incorrect HTTP request")
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		if payload["model"] != "chat" || payload["stream"] != true || payload["temperature"] != float64(0) || payload["max_tokens"] != float64(100) {
			t.Error("incorrect request options")
		}
		b, _ := json.Marshal(payload)
		for _, want := range []string{`"content":"policy"`, `"content":"greet"`, `"thinking":{"type":"enabled"}`, `"parameters":{"type":"object"}`, `"include_usage":true`} {
			if !strings.Contains(string(b), want) {
				t.Errorf("missing %s", want)
			}
		}
		io.WriteString(w, strings.ReplaceAll(transcript, "\n", "\r\n"))
	})
	zero, on := 0.0, true
	opts := ai.SimpleStreamOptions{StreamOptions: ai.StreamOptions{APIKey: "key", Temperature: &zero, MaxTokens: 100}, Thinking: &on}
	input := ai.Context{SystemPrompt: "policy", Messages: []ai.Message{ai.User("greet")}, Tools: []ai.Tool{{Name: "lookup", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	var snapshots []ai.AssistantMessage
	var events []ai.EventType
	var reply ai.AssistantMessage
	for e := range stream(context.Background(), testModel, input, opts) {
		if e.Err != nil {
			t.Fatal(e.Err)
		}
		events = append(events, e.Type)
		snapshots = append(snapshots, e.Partial)
		if e.Type == ai.EventDone {
			reply = e.Message
		}
		if e.Type == ai.EventToolCallEnd && e.Block.(ai.ToolCall).ID == "one" && e.ContentIndex != 2 {
			t.Fatal("wrong tool index")
		}
	}
	want := []ai.EventType{ai.EventStart, ai.EventThinkingStart, ai.EventThinkingDelta, ai.EventThinkingEnd,
		ai.EventTextStart, ai.EventTextDelta, ai.EventTextDelta, ai.EventTextEnd,
		ai.EventToolCallStart, ai.EventToolCallDelta, ai.EventToolCallStart, ai.EventToolCallDelta, ai.EventToolCallDelta,
		ai.EventToolCallEnd, ai.EventToolCallEnd, ai.EventDone}
	if !reflect.DeepEqual(events, want) {
		t.Fatal(events)
	}
	if reply.Timestamp <= 0 {
		t.Fatal("missing timestamp")
	}
	for _, snapshot := range snapshots[:len(snapshots)-1] {
		if snapshot.Timestamp != reply.Timestamp {
			t.Fatalf("timestamp changed: %d vs %d", snapshot.Timestamp, reply.Timestamp)
		}
	}
	if snapshots[4].Text() != "" || snapshots[5].Text() != "Hi" || snapshots[6].Text() != "Hi!" || snapshots[2].Content[0].(ai.ThinkingContent).Thinking != "think" {
		t.Fatal("snapshot changed")
	}
	early := snapshots[9].Content[2].(ai.ToolCall)
	late := snapshots[12].Content[2].(ai.ToolCall)
	if early.Name != "look" || string(early.Arguments) != "{}" || late.Name != "lookup" || string(late.Arguments) != `{"id":9007199254740993}` {
		t.Fatal(early, late)
	}
	if reply.ResponseID != "abc" || reply.ResponseModel != "actual" || reply.StopReason != ai.StopReasonToolUse || reply.Text() != "Hi!" {
		t.Fatal(reply)
	}
	if reply.Usage != (ai.Usage{Input: 15, CacheRead: 5, Output: 6, Reasoning: 3, TotalTokens: 26}) {
		t.Fatal(reply.Usage)
	}
	call := reply.Content[2].(ai.ToolCall)
	if call.Name != "lookup" || string(call.Arguments) != `{"id":9007199254740993}` || reply.Content[3].(ai.ToolCall).ID != "two" {
		t.Fatal(reply.Content)
	}
}

func TestToolReplay(t *testing.T) {
	stream := serve(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "local-only") || strings.Contains(string(b), "timestamp") {
			t.Error("host metadata reached model")
		}
		for _, want := range []string{`"role":"assistant"`, `"reasoning_content":"plan"`, `"tool_calls":[`, `"role":"tool"`, `"tool_call_id":"abc"`, `"content":"result"`} {
			if !strings.Contains(string(b), want) {
				t.Errorf("missing %s", want)
			}
		}
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}

data: [DONE]

`)
	})
	in := ai.Context{Messages: []ai.Message{
		ai.User("question"),
		ai.AssistantMessage{Model: "chat", Provider: "test", API: testModel.API, Content: []ai.Content{ai.ThinkingContent{Thinking: "plan"}, ai.ToolCall{ID: "abc", Name: "test", Arguments: json.RawMessage("{}")}}},
		ai.ToolResultMessage{ToolCallID: "abc", Timestamp: 123, Details: map[string]any{"local-only": true}, Content: []ai.Content{ai.TextContent{Text: "result"}}},
	}}
	msg, err := stream(context.Background(), testModel, in, ai.SimpleStreamOptions{}).Result()
	if err != nil || msg.Text() != "done" {
		t.Fatal(msg, err)
	}
}

func TestFailures(t *testing.T) {
	for _, tc := range []struct {
		status        int
		data, partial string
	}{
		{401, "secret", ""},
		{200, "data: bad secret\n\n", ""},
		{200, "data: " + `{"error":{"message":"secret"}}` + "\n\n", ""},
		{200, "data: [DONE]\n\n", ""},
		{200, "data: " + `{"choices":[{"delta":{"content":"part"}}]}` + "\n\n", "part"},
		{200, "data: " + `{"choices":[{"delta":{"tool_calls":[{"function":{"name":"y","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n", ""},
	} {
		stream := serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); io.WriteString(w, tc.data) })
		msg, err := stream(context.Background(), testModel, ai.Context{}, ai.SimpleStreamOptions{}).Result()
		if tc.status == 401 {
			var responseErr *ai.HTTPError
			if !errors.As(err, &responseErr) || responseErr.StatusCode != 401 {
				t.Fatal("missing HTTP status", err)
			}
		}
		if err == nil || strings.Contains(err.Error(), "secret") || msg.StopReason != ai.StopReasonError || msg.Text() != tc.partial {
			t.Fatal(msg, err)
		}
		for _, block := range msg.Content {
			if _, ok := block.(ai.ToolCall); ok {
				t.Fatal("call on failed stream")
			}
		}
	}
}

func TestStopReading(t *testing.T) {
	for _, tc := range []struct {
		name  string
		abort bool
	}{
		{"cancel", true},
		{"early_break", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			closed := make(chan struct{})
			stream := serve(t, func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				close(closed)
			})
			var stopped bool
			for e := range stream(ctx, testModel, ai.Context{}, ai.SimpleStreamOptions{}) {
				if e.Type == ai.EventStart {
					if !tc.abort {
						break
					}
					cancel()
				}
				if e.Type == ai.EventError {
					stopped = errors.Is(e.Err, context.Canceled) && e.Message.StopReason == ai.StopReasonAborted
				}
			}
			if stopped != tc.abort {
				t.Fatal("unexpected cancellation result")
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("response not closed")
			}
		})
	}
}

func TestMalformedToolDoesNotDiscardSiblings(t *testing.T) {
	stream := serve(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"x","function":{"name":"a","arguments":"{secret"}},{"index":1,"id":"y","function":{"name":"b","arguments":"{}"}},{"index":2,"id":"z","function":{"name":"c"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`)
	})
	m, err := stream(context.Background(), testModel, ai.Context{}, ai.SimpleStreamOptions{}).Result()
	if err != nil || m.StopReason != ai.StopReasonToolUse || len(m.Content) != 3 {
		t.Fatal(m, err)
	}
	for i, b := range m.Content {
		call := b.(ai.ToolCall)
		if (call.ArgumentsError != "") != (i == 0) || string(call.Arguments) != "{}" || strings.Contains(call.ArgumentsError, "secret") {
			t.Error(call)
		}
	}
}

func TestProtocolOptionsAndCompatibility(t *testing.T) {
	requests := make(chan map[string]any, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`)
	}))
	defer server.Close()
	ctx := context.Background()
	b := openaicompletions.Compat{UseMaxCompletionTokens: true, DisableStreamUsage: true}.API(server.URL)
	m := testModel
	m.ThinkingLevelMap = map[ai.ThinkingLevel]string{ai.ThinkingMedium: "high"}
	input := ai.Context{Messages: []ai.Message{ai.AssistantMessage{Provider: m.Provider, Model: m.ID, Content: []ai.Content{ai.ThinkingContent{Thinking: "private"}}}}}
	raw := ai.StreamOptions{ProtocolOptions: openaicompletions.Options{ReasoningEffort: "medium"}, MaxTokens: 42}
	if _, err := b.Stream(ctx, m, input, raw).Result(); err != nil {
		t.Fatal(err)
	}
	wire := <-requests
	if wire["thinking"] != nil || wire["reasoning_effort"] != "medium" || wire["max_completion_tokens"] != float64(42) || wire["stream_options"] != nil || strings.Contains(fmt.Sprint(wire), "private") {
		t.Fatal(wire)
	}
	if _, err := b.StreamSimple(ctx, m, input, ai.SimpleStreamOptions{Reasoning: ai.ThinkingMedium}).Result(); err != nil {
		t.Fatal(err)
	}
	wire = <-requests
	if wire["thinking"] != nil || wire["reasoning_effort"] != "high" {
		t.Fatal(wire)
	}
	ds := openaicompletions.Compat{ThinkingFormat: "deepseek"}.API(server.URL)
	if _, err := ds.StreamSimple(ctx, m, input, ai.SimpleStreamOptions{Reasoning: ai.ThinkingOff}).Result(); err != nil {
		t.Fatal(err)
	}
	wire = <-requests
	if wire["thinking"].(map[string]any)["type"] != "disabled" || wire["reasoning_effort"] != nil {
		t.Fatal(wire)
	}
}

func TestUsageFallbackAndCost(t *testing.T) {
	stream := serve(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop","usage":{"prompt_tokens":20,"cached_tokens":7,"prompt_cache_hit_tokens":5,"prompt_tokens_details":{"cached_tokens":4,"cache_write_tokens":6},"completion_tokens":10,"reasoning_tokens":8}}]}

data: [DONE]

`)
	})
	m := testModel
	m.Cost = ai.ModelCost{Input: 1, Output: 2, CacheRead: 0.25, CacheWrite: 1.5}
	reply, err := stream(context.Background(), m, ai.Context{}, ai.SimpleStreamOptions{}).Result()
	if err != nil {
		t.Fatal(err)
	}
	u := reply.Usage
	if u.Input != 10 || u.Output != 10 || u.Reasoning != 8 || u.CacheWrite != 6 || u.CacheRead != 4 || u.TotalTokens != 30 {
		t.Fatal(u)
	}
	if u.Cost.Input != 10e-6 || u.Cost.Output != 20e-6 || u.Cost.CacheRead != 1e-6 || u.Cost.CacheWrite != 9e-6 || u.Cost.Total < 39.999e-6 || u.Cost.Total > 40.001e-6 {
		t.Fatal(u.Cost)
	}
}

func TestToolChoice(t *testing.T) {
	bodies := make(chan json.RawMessage, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Choice json.RawMessage `json:"tool_choice"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies <- body.Choice
		io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`)
	}))
	defer server.Close()
	api := openaicompletions.API(server.URL)
	in := ai.Context{Tools: []ai.Tool{{Name: "lookup", Parameters: json.RawMessage("{}")}}}
	ctx := context.Background()
	for _, choice := range []ai.ToolChoice{"", ai.ToolChoiceAuto, ai.ToolChoiceNone} {
		_, err := api.StreamSimple(ctx, testModel, in, ai.SimpleStreamOptions{ToolChoice: choice}).Result()
		if err != nil {
			t.Fatal(err)
		}
		got := <-bodies
		if choice == "" && got != nil || choice != "" && string(got) != fmt.Sprintf("%q", choice) {
			t.Fatalf("got %s for %q", got, choice)
		}
	}
	for _, tc := range []struct {
		opts openaicompletions.Options
		want string
	}{
		{openaicompletions.Options{ToolChoice: "required"}, `"required"`},
		{openaicompletions.Options{ToolName: "lookup"}, `{"function":{"name":"lookup"},"type":"function"}`},
	} {
		_, err := api.Stream(ctx, testModel, in, ai.StreamOptions{ProtocolOptions: tc.opts}).Result()
		if err != nil {
			t.Fatal(err)
		}
		if got := <-bodies; string(got) != tc.want {
			t.Fatalf("got %s, want %s", got, tc.want)
		}
	}
	for _, opts := range []openaicompletions.Options{{ToolName: "missing"}, {ToolName: "lookup", ToolChoice: "auto"}, {ToolChoice: "invalid"}} {
		if _, err := api.Stream(ctx, testModel, in, ai.StreamOptions{ProtocolOptions: opts}).Result(); err == nil {
			t.Error("invalid choice accepted")
		}
	}
	if _, err := api.StreamSimple(ctx, testModel, in, ai.SimpleStreamOptions{ToolChoice: "required"}).Result(); err == nil || len(bodies) > 0 {
		t.Error("sent invalid request")
	}
}

func TestOverflowResponses(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   bool
	}{
		{400, `{"error":{"code":"context_length_exceeded","message":"secret"}}`, true},
		{400, `{"error":{"message":"secret","param":"too many tokens"}}`, false},
		{413, "secret", true},
		{429, "too many tokens: secret", false},
		{400, "Rate limit: too many tokens", false},
		{200, "data: " + `{"error":{"message":"secret: maximum context length is 100 tokens"}}` + "\n\n", true},
		{200, "data: " + `{"choices":[{"finish_reason":"model_context_window_exceeded"}]}` + "\n\n", true},
	} {
		stream := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status); io.WriteString(w, tc.body) })
		m, err := stream(context.Background(), testModel, ai.Context{}, ai.SimpleStreamOptions{}).Result()
		if err == nil || errors.Is(err, ai.ErrContextOverflow) != tc.want || ai.IsContextOverflow(m, 0) != tc.want {
			t.Fatalf("%d: %v %v", tc.status, m, err)
		}
		if strings.Contains(err.Error()+m.ErrorMessage, "secret") {
			t.Fatal("leaked provider data")
		}
		if tc.status != 200 {
			var httpErr *ai.HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != tc.status {
				t.Errorf("lost status %d", tc.status)
			}
		}
	}
}

func TestInterleavedPartialArguments(t *testing.T) {
	stream := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		for _, piece := range []struct {
			index int
			args  string
		}{
			{0, `{"path":"a","content":"pa`}, {1, `{"n":12`}, {0, `ckage`}, {1, `3}`},
		} {
			fmt.Fprintf(w, "data: "+`{"choices":[{"delta":{"tool_calls":[{"index":%d,"id":"id%d","function":{"name":"f","arguments":%q}}]}}]}`+"\n\n", piece.index, piece.index, piece.args)
		}
		io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`)
	})
	s := stream(context.Background(), testModel, ai.Context{}, ai.SimpleStreamOptions{})
	var previews []ai.ToolCall
	for e := range s {
		if e.Type == ai.EventToolCallDelta {
			previews = append(previews, e.Partial.Content[e.ContentIndex].(ai.ToolCall))
		}
	}
	reply, err := s.Result()
	if err != nil || len(previews) != 4 || len(reply.Content) != 2 {
		t.Fatal(previews, reply, err)
	}
	for i, want := range []string{`{"path":"a","content":"pa"}`, `{"n":12}`, `{"path":"a","content":"package"}`, `{"n":123}`} {
		if string(previews[i].Arguments) != want {
			t.Errorf("preview %d: %s", i, previews[i].Arguments)
		}
	}
	if reply.Content[0].(ai.ToolCall).ArgumentsError == "" || reply.Content[1].(ai.ToolCall).ArgumentsError != "" {
		t.Fatal("preview bypassed strict final validation")
	}
}
