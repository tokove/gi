package ai_test

import (
	"errors"
	"testing"

	"github.com/tokove/gi/ai"
)

func TestTranscript(t *testing.T) {
	reply := ai.AssistantMessage{Content: []ai.Content{
		ai.ThinkingContent{Thinking: "private"},
		ai.TextContent{Text: "Hello"},
		ai.ToolCall{Name: "lookup"},
		ai.TextContent{Text: "!"},
	}}
	if got := reply.Text(); got != "Hello!" {
		t.Fatalf("visible text = %q", got)
	}
	messages := []ai.Message{ai.SystemMessage{}, ai.User("hello"), reply, ai.ToolResultMessage{}}
	for i, role := range []string{"system", "user", "assistant", "toolResult"} {
		if messages[i].Role() != role {
			t.Fatalf("message %d: got role %s", i, messages[i].Role())
		}
	}
}

func TestResult(t *testing.T) {
	cause := errors.New("disconnected")
	for _, tc := range []struct {
		event ai.EventType
		err   error
	}{
		{ai.EventDone, nil},
		{ai.EventError, cause},
	} {
		stream := ai.AssistantMessageEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
			if !yield(ai.AssistantMessageEvent{Type: ai.EventStart}) {
				return
			}
			if yield(ai.AssistantMessageEvent{Type: tc.event, Message: ai.AssistantMessage{Model: "test"}, Err: tc.err}) {
				t.Fatal("consumer continued after a terminal event")
			}
		})
		got, err := stream.Result()
		if got.Model != "test" || !errors.Is(err, tc.err) {
			t.Fatalf("result: %v, %v", got, err)
		}
	}
	truncated := ai.AssistantMessageEventStream(func(func(ai.AssistantMessageEvent) bool) {})
	if _, err := truncated.Result(); err == nil {
		t.Fatal("accepted truncated response")
	}
}
