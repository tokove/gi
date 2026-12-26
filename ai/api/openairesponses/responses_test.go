package openairesponses_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/openairesponses"
)

func TestCodexCacheAffinity(t *testing.T) {
	prefix := strings.Repeat("x", 63) + "界"
	for _, tc := range []struct {
		name, session string
		retention     ai.CacheRetention
		want          string
	}{
		{"no session", "", ai.CacheShort, ""},
		{"disabled", "one-off", ai.CacheNone, ""},
		{"default", "app:chat/42", "", "app:chat/42"},
		{"long", prefix + "suffix", ai.CacheLong, prefix},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				key, present := body["prompt_cache_key"]
				var wantHeaders []string
				if tc.want != "" {
					wantHeaders = []string{tc.want}
				}
				if present != (tc.want != "") || present && key != tc.want {
					t.Errorf("prompt_cache_key = %v, want %q", key, tc.want)
				}
				if _, ok := body["prompt_cache_retention"]; ok {
					t.Error("unexpected prompt_cache_retention on Codex")
				}
				for _, name := range []string{"Session-Id", "X-Client-Request-Id"} {
					if got := r.Header.Values(name); !slices.Equal(got, wantHeaders) {
						t.Errorf("%s = %q, want %q", name, got, wantHeaders)
					}
				}
				fmt.Fprint(w, "data: "+`{"type":"response.completed","response":{"status":"completed"}}`+"\n\n")
			}))
			defer server.Close()
			opts := ai.StreamOptions{
				APIKey: "test", Headers: http.Header{"Chatgpt-Account-Id": {"account"}},
				SessionID: tc.session, CacheRetention: tc.retention,
			}
			if _, err := openairesponses.CodexAPI(server.URL).Stream(context.Background(), ai.Model{}, ai.Context{}, opts).Result(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCodexTerminalEventWithoutBlankLine(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `data: {"type":"response.output_text.delta","delta":"hello"}

data: {"type":"response.completed","response":{"status":"completed","usage":{"output_tokens":1}}}`)
	}))
	defer server.Close()
	var events []string
	opts := ai.StreamOptions{
		APIKey: "test", Headers: http.Header{"Chatgpt-Account-Id": {"account"}},
		OnProviderStreamEvent: func(_ context.Context, e map[string]any, _ ai.Model) error {
			events = append(events, fmt.Sprint(e["type"]))
			return nil
		},
	}
	msg, err := openairesponses.CodexAPI(server.URL).Stream(context.Background(), ai.Model{}, ai.Context{}, opts).Result()
	if err != nil || msg.StopReason != ai.StopReasonStop || msg.Text() != "hello" || msg.Usage.Output != 1 {
		t.Fatal(msg, err)
	}
	if !slices.Equal(events, []string{"response.output_text.delta", "response.completed"}) {
		t.Fatal("unexpected provider event order", events)
	}
}

func response(t *testing.T, events ...string) ai.EventStream {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for _, event := range events {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	t.Cleanup(server.Close)
	return openairesponses.API(server.URL).Stream(context.Background(), ai.Model{}, ai.Context{}, ai.StreamOptions{})
}

func replay(t *testing.T, model ai.Model, messages ...ai.Message) []any {
	t.Helper()
	stop := errors.New("captured request")
	var items []any
	opts := ai.StreamOptions{OnPayload: func(_ context.Context, body map[string]any, _ ai.Model) (map[string]any, error) {
		items = body["input"].([]any)
		return nil, stop
	}}
	_, err := openairesponses.API("").Stream(context.Background(), model, ai.Context{Messages: messages}, opts).Result()
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	return items
}

const (
	first    = `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_a","name":"echo","call_id":"a"}}`
	second   = `{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","name":"echo","call_id":"b"}}`
	delta    = `{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"x\":1}"}`
	argsDone = `{"type":"response.function_call_arguments.done","output_index":0,"arguments":"{\"x\":2}"}`
	itemDone = `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","call_id":"a","arguments":"{\"x\":3}","namespace":"tools"}}`
)

func TestResponsesCacheUsage(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		stop         ai.StopReason
		total        int
	}{
		{"completed", "completed", ai.StopReasonStop, 27},
		{"truncated", "incomplete", ai.StopReasonLength, 27},
		{"provider total", "completed", ai.StopReasonStop, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				details := ""
				if tc.status == "incomplete" {
					details = `"incomplete_details":{"reason":"max_output_tokens"},`
				}
				fmt.Fprintf(w, "data: "+`{"type":"response.%s","response":{"status":"%s",%s`+
					`"usage":{"input_tokens":20,"output_tokens":7,"total_tokens":%d,`+
					`"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3},`+
					`"output_tokens_details":{"reasoning_tokens":4}}}}`+"\n\n", tc.status, tc.status, details, tc.total)
			}))
			defer server.Close()
			model := ai.Model{Cost: ai.ModelCost{Input: 1, Output: 2, CacheRead: 0.5, CacheWrite: 4}}
			msg, err := openairesponses.API(server.URL).Stream(context.Background(), model, ai.Context{}, ai.StreamOptions{}).Result()
			if err != nil || msg.StopReason != tc.stop {
				t.Fatal(msg.StopReason, err)
			}
			want := ai.Usage{Input: 15, Output: 7, CacheRead: 2, CacheWrite: 3, Reasoning: 4, TotalTokens: tc.total}
			want.Cost = ai.CalculateCost(model, want)
			if msg.Usage != want {
				t.Errorf("got %+v, want %+v", msg.Usage, want)
			}
		})
	}
}

// Pi #6409. Azure may provide encrypted_content only in the terminal response.
func TestReasoningReplay(t *testing.T) {
	for _, terminal := range []string{"completed", "incomplete"} {
		t.Run(terminal, func(t *testing.T) {
			stream := response(t,
				`{"type":"response.output_item.added","output_index":3,"item":{"type":"reasoning","id":"rs_a"}}`,
				`{"type":"response.output_item.done","output_index":7,"item":{"type":"reasoning","id":"rs_b","summary":[],"encrypted_content":"early"}}`,
				`{"type":"response.output_item.done","output_index":3,"item":{"type":"reasoning","id":"rs_a","status":"completed","summary":[{"type":"summary_text","text":"first"},{"type":"summary_text","text":"second"}]}}`,
				fmt.Sprintf(`{"type":"response.%s","response":{"status":%q,"incomplete_details":{"reason":"max_output_tokens"},"output":[`+
					`{"type":"reasoning","id":"other","encrypted_content":"ignore"},`+
					`{"type":"reasoning","id":"rs_b","encrypted_content":"late"},`+
					`{"type":"reasoning","id":"rs_a","encrypted_content":"terminal"}]}}`, terminal, terminal))
			var snapshot ai.AssistantMessage
			for e := range stream {
				if e.Type == ai.EventThinkingEnd {
					snapshot = e.Partial
				}
			}
			msg, err := stream.Result()
			if err != nil || len(msg.Content) != 2 || msg.Content[0].(ai.ThinkingContent).Thinking != "first\n\nsecond" {
				t.Fatal(msg, err)
			}
			items := replay(t, ai.Model{}, msg)
			if len(items) != 2 {
				t.Fatal(items)
			}
			a, b := items[0].(map[string]any), items[1].(map[string]any)
			if a["id"] != "rs_a" || a["type"] != "reasoning" || a["encrypted_content"] != "terminal" ||
				a["status"] != "completed" || len(a["summary"].([]any)) != 2 || b["id"] != "rs_b" || b["encrypted_content"] != "early" {
				t.Fatal("incorrect replay", items)
			}
			if strings.Contains(snapshot.Content[0].(ai.ThinkingContent).ThinkingSignature, "terminal") {
				t.Fatal("terminal event mutated an earlier snapshot")
			}
			if got := replay(t, ai.Model{ID: "other"}, msg); len(got) != 0 {
				t.Fatal("replayed reasoning across models", got)
			}
		})
	}
}

func TestReasoningText(t *testing.T) {
	stream := response(t,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning"}}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"one"}`,
		`{"type":"response.reasoning_summary_part.done","output_index":0}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"two"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","summary":[],"content":[{"type":"reasoning_text","text":"final"}]}}`)
	var deltas []string
	for e := range stream {
		if e.Type == ai.EventThinkingDelta {
			deltas = append(deltas, e.Delta)
		}
	}
	msg, err := stream.Result()
	if err != nil || !slices.Equal(deltas, []string{"one", "\n\n", "two"}) || msg.Content[0].(ai.ThinkingContent).Thinking != "final" {
		t.Fatal(msg, err, deltas)
	}
	if item := replay(t, ai.Model{}, msg)[0].(map[string]any); item["id"] != "rs_1" || item["content"] == nil {
		t.Fatal("lost the initial item ID or reasoning content", item)
	}
}

func TestReasoningSignatureValidation(t *testing.T) {
	msg := ai.AssistantMessage{Content: []ai.Content{ai.ThinkingContent{ThinkingSignature: "opaque"}}}
	if got := replay(t, ai.Model{}, msg)[0].(map[string]any); got["encrypted_content"] != "opaque" || got["type"] != "reasoning" {
		t.Fatal(got)
	}
	for _, sig := range []string{`{"type":"function_call","name":"test"}`, `{"type":"reasoning"`} {
		msg.Content[0] = ai.ThinkingContent{ThinkingSignature: sig}
		opts := ai.StreamOptions{OnPayload: func(context.Context, map[string]any, ai.Model) (map[string]any, error) {
			t.Fatal("invalid signature reached request")
			return nil, nil
		}}
		_, err := openairesponses.API("").Stream(context.Background(), ai.Model{}, ai.Context{Messages: []ai.Message{msg}}, opts).Result()
		if err == nil || !strings.Contains(err.Error(), "invalid reasoning signature") {
			t.Fatal(err)
		}
	}
}

func TestRejectUnfinishedCalls(t *testing.T) {
	for _, events := range [][]string{
		{first, delta}, {first, delta, argsDone}, {first, delta, second, itemDone},
		{first, delta, first, itemDone},
		{first, delta, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","call_id":"another"}}`},
	} {
		m, err := response(t, events...).Result()
		if err == nil || m.StopReason != ai.StopReasonError || len(m.Content) != 0 {
			t.Errorf("exposed unfinished or mismatched call: %v, %v", m, err)
		}
	}
}

// Pi #12367. A replayed function call must match the completed output item.
func TestToolReplay(t *testing.T) {
	msg, err := response(t, first, delta, itemDone).Result()
	if err != nil {
		t.Fatal(err)
	}
	result := ai.ToolResultMessage{ToolCallID: "a", Content: []ai.Content{ai.TextContent{Text: "one"}, ai.TextContent{Text: "two"}}}
	items := replay(t, ai.Model{}, msg, result)
	call, output := items[0].(map[string]any), items[1].(map[string]any)
	if call["id"] != "fc_a" || call["status"] != "completed" || call["namespace"] != "tools" ||
		call["call_id"] != "a" || call["arguments"] != `{"x":3}` || output["call_id"] != "a" || output["output"] != "one\ntwo" {
		t.Fatal(items)
	}
	items = replay(t, ai.Model{ID: "other"}, msg, result)
	call, output = items[0].(map[string]any), items[1].(map[string]any)
	if call["id"] != nil || call["namespace"] != nil || call["call_id"] != output["call_id"] {
		t.Fatal("model-specific metadata crossed models or pairing changed", items)
	}
}

func TestToolItemIDFromFinalEvent(t *testing.T) {
	for _, id := range []string{"fc_late", "ctc_other"} {
		msg, err := response(t, second, fmt.Sprintf(`{"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","id":%q,"call_id":"b","name":"echo","arguments":"{}"}}`, id)).Result()
		if err != nil {
			t.Fatal(err)
		}
		call := msg.Content[0].(ai.ToolCall)
		if call.ID != "b" || call.ItemID != id {
			t.Fatal(call)
		}
		items := replay(t, ai.Model{}, msg)
		item := items[0].(map[string]any)
		if id == "fc_late" && item["id"] != id || id == "ctc_other" && item["id"] != nil {
			t.Fatal(item)
		}
	}
}

func TestToolResultContent(t *testing.T) {
	msg, err := response(t, first, itemDone).Result()
	if err != nil {
		t.Fatal(err)
	}
	model := ai.Model{Input: []string{"text", "image"}}
	output := func(blocks ...ai.Content) any {
		items := replay(t, model, msg, ai.ToolResultMessage{ToolCallID: "a", Content: blocks})
		if len(items) != 2 {
			t.Fatal(items)
		}
		return items[1].(map[string]any)["output"]
	}
	// Pi #8720. Whitespace-only results use the empty output placeholder.
	if output() != "(no tool output)" || output(ai.TextContent{Text: " \r\n\t"}) != "(no tool output)" {
		t.Error("empty tool result sent without a placeholder")
	}
	img := ai.ImageContent{MIMEType: "image/png", Data: "YWJj"}
	parts := output(img, ai.TextContent{Text: "a"}, ai.TextContent{Text: "b"}).([]any)
	if len(parts) != 2 || parts[0].(map[string]any)["text"] != "a\nb" ||
		parts[1].(map[string]any)["image_url"] != "data:image/png;base64,YWJj" || parts[1].(map[string]any)["detail"] != "auto" {
		t.Fatal(parts)
	}
	if parts := output(ai.TextContent{Text: " "}, img).([]any); len(parts) != 1 || parts[0].(map[string]any)["type"] != "input_image" {
		t.Fatal(parts)
	}
	model.Input = []string{"text"}
	if got := output(img); got != "(tool image omitted: model does not support images)" {
		t.Fatal(got)
	}
}

func TestFinalArguments(t *testing.T) {
	for _, tc := range []struct {
		events []string
		want   string
	}{
		{[]string{first, delta, itemDone}, `{"x":3}`},
		{[]string{first, delta, argsDone, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call"}}`}, `{"x":2}`},
		{[]string{first, delta, argsDone, itemDone}, `{"x":3}`},
	} {
		stream := response(t, tc.events...)
		var preview, end ai.ToolCall
		for e := range stream {
			if e.Type == ai.EventToolCallDelta {
				preview = e.Block.(ai.ToolCall)
			}
			if e.Type == ai.EventToolCallEnd {
				end = e.Block.(ai.ToolCall)
			}
		}
		m, err := stream.Result()
		if err != nil || string(preview.Arguments) != `{"x":1}` || string(end.Arguments) != tc.want || string(m.Content[0].(ai.ToolCall).Arguments) != tc.want {
			t.Fatal(m, preview, end, err)
		}
	}
}

func TestInterleavedCalls(t *testing.T) {
	stream := response(t, first, `{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg"}}`, second,
		`{"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"y\":"}`,
		delta, `{"type":"response.output_text.delta","output_index":1,"delta":"hi"}`,
		`{"type":"response.function_call_arguments.done","output_index":2,"arguments":"{\"y\":9007199254740993}"}`,
		`{"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","call_id":"b"}}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"type":"message"}}`, itemDone)
	var ends []int
	for e := range stream {
		if e.Type == ai.EventToolCallEnd {
			ends = append(ends, e.ContentIndex)
		}
	}
	m, err := stream.Result()
	if err != nil || len(m.Content) != 3 || len(ends) != 2 || ends[0] != 2 || ends[1] != 0 {
		t.Fatal(m, err, ends)
	}
	a, b := m.Content[0].(ai.ToolCall), m.Content[2].(ai.ToolCall)
	if a.ID != "a" || a.Namespace != "tools" || string(a.Arguments) != `{"x":3}` || b.ID != "b" || string(b.Arguments) != `{"y":9007199254740993}` || m.Text() != "hi" {
		t.Fatal(m)
	}
}
