package openairesponses_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/openairesponses"
)

func response(t *testing.T, events ...string) ai.AssistantMessageEventStream {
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

const (
	first    = `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_a","name":"echo","call_id":"a"}}`
	second   = `{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","name":"echo","call_id":"b"}}`
	delta    = `{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"x\":1}"}`
	argsDone = `{"type":"response.function_call_arguments.done","output_index":0,"arguments":"{\"x\":2}"}`
	itemDone = `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","call_id":"a","arguments":"{\"x\":3}","namespace":"tools"}}`
)

func TestRejectUnfinishedCalls(t *testing.T) {
	for _, events := range [][]string{
		{first, delta}, {first, delta, argsDone}, {first, delta, second, itemDone},
		{first, delta, first, itemDone},
		{first, delta, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","call_id":"another"}}`},
	} {
		m, err := response(t, events...).Result()
		if err == nil || m.StopReason != ai.Error || len(m.Content) != 0 {
			t.Errorf("exposed unfinished or mismatched call: %v, %v", m, err)
		}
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
