package ai_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/tokove/gi/ai"
)

func TestTranscript(t *testing.T) {
	if ai.User("hello").Timestamp <= 0 {
		t.Fatal("user timestamp missing")
	}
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

func TestStreamResult(t *testing.T) {
	cause := errors.New("disconnected")
	for _, tc := range []struct {
		event ai.EventType
		err   error
	}{
		{ai.EventDone, nil},
		{ai.EventError, cause},
	} {
		stream := ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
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
	truncated := ai.NewEventStream(func(func(ai.AssistantMessageEvent) bool) {})
	if _, err := truncated.Result(); err == nil {
		t.Fatal("accepted truncated response")
	}
}

func TestStreamEarlyBreak(t *testing.T) {
	calls := 0
	s := ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
		calls++
		if yield(ai.AssistantMessageEvent{Type: ai.EventStart}) {
			t.Fatal("producer kept running")
		}
	})
	for range s {
		break
	}
	if _, err := s.Result(); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestStreamConcurrentResult(t *testing.T) {
	ready, release := make(chan struct{}), make(chan struct{})
	cause := errors.New("disconnected")
	s := ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
		close(ready)
		<-release
		yield(ai.ErrorEvent(ai.AssistantMessage{Model: "m"}, cause))
	})
	var wg sync.WaitGroup
	read := func() {
		defer wg.Done()
		m, err := s.Result()
		if m.Model != "m" || !errors.Is(err, cause) {
			t.Error(m, err)
		}
	}
	wg.Add(1)
	go read()
	<-ready
	_, err := s.Result()
	close(release)
	wg.Wait()
	if !errors.Is(err, ai.ErrStreamInUse) {
		t.Fatal(err)
	}
	for range 8 {
		wg.Add(1)
		go read()
	}
	wg.Wait()
}
