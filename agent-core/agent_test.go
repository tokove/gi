package agent_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

func TestResetKeepsActiveInstructions(t *testing.T) {
	a := agent.New(agent.Config{InitialContext: agent.Context{
		SystemPrompt: "base",
		Messages: []ai.Message{
			ai.SystemMessage{Text: "one"}, ai.User("forget"),
			agent.ToolStateChanges{SystemMessage: ai.SystemMessage{Text: "two"}, ToolsAdded: []ai.Tool{{Name: "old"}}},
		},
		Tools: []agent.Tool{{Tool: ai.Tool{Name: "live"}}},
	}})
	for range 2 {
		if err := a.Reset(); err != nil {
			t.Fatal(err)
		}
		s := a.State()
		if s.SystemPrompt != "base" || len(s.Messages) != 1 {
			t.Fatal(s)
		}
		m := s.Messages[0].(agent.ToolStateChanges)
		if m.Text != "one\n\ntwo" || len(m.ToolsAdded) != 1 || m.ToolsAdded[0].Name != "live" {
			t.Fatal(m)
		}
	}
}

func TestQueueModeDuringRun(t *testing.T) {
	calls := 0
	a := agent.New(agent.Config{Loop: agent.LoopConfig{
		Stream: func(_ context.Context, _ ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.EventStream {
			calls++
			if len(in.Messages) != 1+(calls-1)*3 {
				t.Fatal(in.Messages)
			}
			return reply(ai.StopReasonStop)
		},
	}})
	if a.SteeringMode() != agent.QueueOneAtATime || a.FollowUpMode() != agent.QueueOneAtATime {
		t.Fatal("unexpected defaults")
	}
	a.Subscribe(func(_ context.Context, e agent.Event) {
		if e.Type == agent.EventTurnEnd && calls == 1 {
			for range 2 {
				a.Steer(ai.User("steer"))
				a.FollowUp(ai.User("follow"))
			}
			a.SetSteeringMode(agent.QueueAll)
			a.SetFollowUpMode(agent.QueueAll)
		}
	})
	if err := a.Prompt(context.Background(), "start"); err != nil || calls != 3 ||
		a.SteeringMode() != agent.QueueAll || a.FollowUpMode() != agent.QueueAll {
		t.Fatal(err, calls)
	}
}

func TestProviderSwitchWithExplicitOptions(t *testing.T) {
	ctx := context.Background()
	first := ai.Model{Provider: "first", ID: "base"}
	other := ai.Model{Provider: "other", ID: "base"}
	for _, tc := range []struct {
		name string
		opts ai.StreamOptions
	}{
		{"key", ai.StreamOptions{APIKey: "test-key"}},
		{"header", ai.StreamOptions{Headers: http.Header{"X-Custom": {"test-value"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			cfg := agent.LoopConfig{
				Model:         first,
				StreamOptions: ai.SimpleStreamOptions{StreamOptions: tc.opts},
				Stream: func(_ context.Context, model ai.Model, _ ai.Context, opts ai.SimpleStreamOptions) ai.EventStream {
					calls++
					if model.Provider != first.Provider || opts.APIKey != tc.opts.APIKey || opts.Headers.Get("X-Custom") != tc.opts.Headers.Get("X-Custom") {
						t.Fatal("unexpected provider or request credentials")
					}
					return reply(ai.StopReasonStop)
				},
			}
			a := agent.New(agent.Config{Loop: cfg})
			s, err := agent.NewSession(agent.SessionConfig{Agent: a})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			leaf := s.SessionManager().LeafID()
			if err := a.SetModel(other); err == nil || a.State().Model.Provider != first.Provider || s.SessionManager().LeafID() != leaf {
				t.Fatal("rejected switch must leave model and history unchanged")
			}
			if err := a.SetModel(ai.Model{Provider: first.Provider, ID: "alternate"}); err != nil {
				t.Fatal(err)
			}
			if err := s.Prompt(ctx, "same provider"); err != nil || calls != 1 {
				t.Fatal(err, calls)
			}

			calls = 0
			cfg.PrepareRequest = func(context.Context, agent.PrepareRequestContext) (agent.RequestUpdate, error) {
				return agent.RequestUpdate{Model: &other}, nil
			}
			if err := agent.New(agent.Config{Loop: cfg}).Prompt(ctx, "request"); err == nil || calls != 0 {
				t.Fatal("request override must fail before streaming")
			}
			cfg.PrepareRequest = nil
			cfg.FinishTurn = func(context.Context, agent.TurnContext) (agent.TurnDecision, error) {
				return agent.ContinueTurn, nil
			}
			cfg.PrepareNextTurn = func(context.Context, agent.TurnContext) (agent.TurnUpdate, error) {
				return agent.TurnUpdate{Model: &other}, nil
			}
			if err := agent.New(agent.Config{Loop: cfg}).Prompt(ctx, "next turn"); err == nil || calls != 1 {
				t.Fatal("turn override must fail before the second request")
			}
		})
	}
}

func TestProviderSwitchUsesProviderDefaults(t *testing.T) {
	ctx := context.Background()
	models := ai.NewModels()
	var providers []string
	streams := ai.ProviderStreams{
		Stream: func(context.Context, ai.Model, ai.Context, ai.StreamOptions) ai.EventStream {
			t.Fatal("unexpected raw stream")
			return nil
		},
		StreamSimple: func(_ context.Context, model ai.Model, _ ai.Context, opts ai.SimpleStreamOptions) ai.EventStream {
			providers = append(providers, model.Provider)
			if opts.APIKey != "key-"+model.Provider || opts.Headers.Get("X-Provider") != model.Provider {
				t.Fatal("wrong provider defaults")
			}
			return reply(ai.StopReasonStop)
		},
	}
	for _, id := range []string{"first", "second"} {
		if err := models.SetProvider(ai.Provider{
			ID: id, API: streams, Models: []ai.Model{{ID: "test", API: "fake"}},
			Defaults: ai.StreamOptions{APIKey: "key-" + id, Headers: http.Header{"X-Provider": {id}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	first := ai.Model{Provider: "first", ID: "test", API: "fake"}
	second := ai.Model{Provider: "second", ID: "test", API: "fake"}
	a := agent.New(agent.Config{Loop: agent.LoopConfig{Model: first, Stream: models.StreamSimple}})
	if err := a.Prompt(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetModel(second); err != nil {
		t.Fatal(err)
	}
	if err := a.Prompt(ctx, "two"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(providers, []string{"first", "second"}) {
		t.Fatal(providers)
	}
}

func TestAgentQueues(t *testing.T) {
	ctx := context.Background()
	var requests []string
	cfg := agent.LoopConfig{
		Stream: func(ctx context.Context, m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.EventStream {
			last := in.Messages[len(in.Messages)-1].(ai.UserMessage)
			requests = append(requests, last.Content[0].(ai.TextContent).Text)
			if len(requests) > 6 {
				t.Fatal("unexpected request")
			}
			return reply(ai.StopReasonStop, ai.TextContent{Text: "ok"})
		},
	}
	a := agent.New(agent.Config{Loop: cfg})
	if err := a.Continue(ctx); !errors.Is(err, agent.ErrNoMessages) {
		t.Fatal(err)
	}
	count := 0
	off := a.Subscribe(func(_ context.Context, e agent.Event) {
		if e.Type != agent.EventMessageUpdate {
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

func TestPendingInputSurvivesFailedTurnPreparation(t *testing.T) {
	for _, mode := range []string{"steer", "follow-up", "cancel", "switch", "clear"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			var enqueue func(ai.Message)
			var a *agent.Agent
			calls := 0
			cfg := agent.LoopConfig{
				Model: ai.Model{Provider: "first"},
				Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.EventStream {
					calls++
					if calls == 1 {
						enqueue(ai.User("one"))
						enqueue(ai.User("two"))
					}
					return reply(ai.StopReasonStop)
				},
				PrepareNextTurn: func(context.Context, agent.TurnContext) (agent.TurnUpdate, error) {
					if calls != 1 {
						return agent.TurnUpdate{}, nil
					}
					if mode == "clear" {
						a.ClearAllQueues()
					}
					enqueue(ai.User("late"))
					switch mode {
					case "cancel":
						a.Abort()
						return agent.TurnUpdate{}, nil
					case "switch":
						return agent.TurnUpdate{Model: &ai.Model{Provider: "other"}}, nil
					}
					return agent.TurnUpdate{}, errors.New("prepare failed")
				},
			}
			cfg.StreamOptions.APIKey = "test-key"
			a = agent.New(agent.Config{Loop: cfg, FollowUpMode: agent.QueueAll})
			enqueue = a.Steer
			if mode == "follow-up" {
				enqueue = a.FollowUp
			}
			s, err := agent.NewSession(agent.SessionConfig{Agent: a})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			err = s.Prompt(ctx, "start")
			if err == nil || calls != 1 || len(s.SessionManager().ContextMessages()) != 2 {
				t.Fatal("expected one completed turn and a preparation error", err)
			}
			want := []string{"one", "two", "late"}
			if mode == "clear" {
				want = []string{"late"}
			}
			if got := len(a.PeekQueuedMessages()); got != len(want) {
				t.Fatalf("queued %d messages, want %d", got, len(want))
			}
			if err := s.Continue(ctx); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range s.SessionManager().ContextMessages()[2:] {
				if user, ok := m.(ai.UserMessage); ok {
					got = append(got, user.Content[0].(ai.TextContent).Text)
				}
			}
			if !slices.Equal(got, want) || a.HasQueuedMessages() {
				t.Fatal("resumed input", got)
			}
		})
	}
}

func TestRequestFailureKeepsDeliveredInputOutOfQueue(t *testing.T) {
	cause := errors.New("request blocked")
	a := agent.New(agent.Config{Loop: agent.LoopConfig{
		Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.EventStream {
			t.Fatal("unexpected model request")
			return nil
		},
		PrepareRequest: func(context.Context, agent.PrepareRequestContext) (agent.RequestUpdate, error) {
			return agent.RequestUpdate{}, cause
		},
	}})
	a.Steer(ai.User("delivered"))
	if err := a.Prompt(context.Background(), "start"); !errors.Is(err, cause) {
		t.Fatal(err)
	}
	if a.HasQueuedMessages() || len(a.State().Messages) != 2 {
		t.Fatal("input should remain in history only")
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
				Stream: func(ctx context.Context, m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.EventStream {
					if where == "tool" {
						return reply(ai.StopReasonToolUse, invoke("id"))
					}
					return ai.NewEventStream(func(yield func(ai.StreamEvent) bool) {
						close(entered)
						<-ctx.Done()
						yield(ai.ErrorEvent(ai.AssistantMessage{}, ctx.Err()))
					})
				},
			}
			a := agent.New(agent.Config{Loop: cfg, InitialContext: agent.Context{Tools: []agent.Tool{tool}}})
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
				if len(s.Messages) != 4 || !s.Messages[3].(ai.ToolResultMessage).IsError {
					t.Fatal(s.Messages)
				}
			}
		})
	}
}

func TestIndependentAgents(t *testing.T) {
	cfg := agent.LoopConfig{
		Stream: func(ctx context.Context, m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.EventStream {
			if len(in.Messages) != 1 {
				t.Error("shared state")
			}
			return reply(ai.StopReasonStop, ai.TextContent{Text: "ok"})
		},
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a := agent.New(agent.Config{Loop: cfg})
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

func TestSubscriberRunCancellation(t *testing.T) {
	a := agent.New(agent.Config{Loop: agent.LoopConfig{
		Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.EventStream {
			return reply(ai.StopReasonStop)
		},
	}})
	var previous, active <-chan struct{}
	var stop func()
	a.Subscribe(func(ctx context.Context, e agent.Event) {
		if e.Type == agent.EventAgentStart {
			active = ctx.Done()
			if active == nil || active == previous {
				t.Fatal("missing or reused run signal")
			}
			select {
			case <-active:
				t.Fatal("new run already canceled")
			default:
			}
			if stop != nil {
				stop()
				select {
				case <-active:
				default:
					t.Fatal("cancellation did not reach subscriber")
				}
			}
		}
		if ctx.Done() != active {
			t.Fatal("signal changed during run")
		}
	})
	for _, mode := range []string{"abort", "parent", "complete"} {
		ctx, cancel := context.WithCancel(context.Background())
		switch mode {
		case "abort":
			stop = a.Abort
		case "parent":
			stop = cancel
		default:
			stop = nil
		}
		err := a.Prompt(ctx, "go")
		if mode == "abort" && ctx.Err() != nil {
			t.Error("abort canceled parent")
		}
		if mode == "complete" && err != nil || mode != "complete" && !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v", mode, err)
		}
		select {
		case <-active:
		default:
			t.Error("signal still open after Prompt")
		}
		cancel()
		previous = active
	}
}
