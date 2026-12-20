package agent_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

func TestAgentQueues(t *testing.T) {
	ctx := context.Background()
	var requests []string
	cfg := agent.LoopConfig{
		Stream: func(ctx context.Context, m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			last := in.Messages[len(in.Messages)-1].(ai.UserMessage)
			requests = append(requests, last.Content[0].(ai.TextContent).Text)
			if len(requests) > 6 {
				t.Fatal("unexpected request")
			}
			return reply(ai.Stop, ai.TextContent{Text: "ok"})
		},
	}
	a := agent.New(agent.Options{LoopConfig: cfg})
	if err := a.Continue(ctx); !errors.Is(err, agent.ErrNoMessages) {
		t.Fatal(err)
	}
	count := 0
	off := a.Subscribe(func(e agent.Event) {
		if e.Type != agent.MessageUpdate {
			return
		}
		s := a.State()
		if !s.IsStreaming || s.StreamingMessage.(ai.AssistantMessage).Text() != "ok" {
			t.Error("missing stream state")
		}
		count++
		if count == 1 {
			a.FollowUp(ai.User("last"))
			a.Steer(ai.User("first"))
			a.Steer(ai.User("second"))
			if len(a.PeekQueuedMessages()) != 3 {
				t.Error("missing queued input")
			}
		}
	})
	if err := a.Prompt(ctx, "start"); err != nil {
		t.Fatal(err)
	}
	off()
	off()
	if err := a.Continue(ctx); !errors.Is(err, agent.ErrAssistantLast) {
		t.Fatal(err)
	}
	a.Steer(ai.User("again"))
	a.Steer(ai.User("next"))
	if err := a.Continue(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(requests, []string{"start", "first", "second", "last", "again", "next"}) {
		t.Fatal(requests)
	}
	if count != 4 || a.HasQueuedMessages() || len(a.State().Messages) != 12 {
		t.Fatal(count, a.State())
	}
	snapshot := a.State()
	snapshot.Messages[0] = nil
	if a.State().Messages[0] == nil {
		t.Fatal("shared slice")
	}
	if err := a.Reset(); err != nil || len(a.State().Messages) != 0 {
		t.Fatal(err)
	}
	if err := a.ReplaceMessages([]ai.Message{ai.User("restored")}); err != nil {
		t.Fatal(err)
	}
	requests = nil
	if err := a.Continue(ctx); err != nil || !slices.Equal(requests, []string{"restored"}) {
		t.Fatal(err, requests)
	}
}

func TestAgentAbortAndExclusion(t *testing.T) {
	for _, where := range []string{"model", "tool"} {
		t.Run(where, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			entered := make(chan struct{})
			tool := lookup()
			tool.Execute = func(ctx context.Context, id string, args map[string]any, update func(agent.ToolResult)) (agent.ToolResult, error) {
				close(entered)
				<-ctx.Done()
				return agent.ToolResult{}, ctx.Err()
			}
			cfg := agent.LoopConfig{
				Stream: func(ctx context.Context, m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
					if where == "tool" {
						return reply(ai.ToolUse, invoke("id"))
					}
					return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
						close(entered)
						<-ctx.Done()
						yield(ai.ErrorEvent(ai.AssistantMessage{}, ctx.Err()))
					})
				},
			}
			a := agent.New(agent.Options{LoopConfig: cfg, InitialState: agent.Context{Tools: []agent.Tool{tool}}})
			done := make(chan error, 1)
			go func() { done <- a.Prompt(ctx, "go") }()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("never entered")
			}
			if !a.State().IsStreaming {
				t.Fatal("idle during run")
			}
			if where == "tool" && !slices.Equal(a.State().PendingToolCalls, []string{"id"}) {
				t.Fatal("missing pending call")
			}
			if !errors.Is(a.Prompt(ctx, "overlap"), agent.ErrBusy) || !errors.Is(a.Reset(), agent.ErrBusy) {
				t.Fatal("accepted overlapping mutation")
			}
			stopped, stop := context.WithCancel(ctx)
			stop()
			if !errors.Is(a.WaitForIdle(stopped), context.Canceled) {
				t.Fatal("ignored wait cancellation")
			}
			a.Abort()
			if err := a.WaitForIdle(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			s := a.State()
			if s.IsStreaming || s.StreamingMessage != nil || len(s.PendingToolCalls) != 0 || !errors.Is(s.Err, context.Canceled) {
				t.Fatal(s)
			}
			if where == "tool" {
				if len(s.Messages) != 3 || !s.Messages[2].(ai.ToolResultMessage).IsError {
					t.Fatal(s.Messages)
				}
			}
		})
	}
}

func TestIndependentAgents(t *testing.T) {
	cfg := agent.LoopConfig{
		Stream: func(ctx context.Context, m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			if len(in.Messages) != 1 {
				t.Error("shared state")
			}
			return reply(ai.Stop, ai.TextContent{Text: "ok"})
		},
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a := agent.New(agent.Options{LoopConfig: cfg})
			if err := a.Prompt(context.Background(), "go"); err != nil {
				t.Error(err)
			}
			if len(a.State().Messages) != 2 {
				t.Error("unexpected history")
			}
		}()
	}
	wg.Wait()
}
