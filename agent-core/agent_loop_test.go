package agent_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

func reply(reason ai.StopReason, blocks ...ai.Content) ai.EventStream {
	return ai.NewEventStream(func(yield func(ai.StreamEvent) bool) {
		m := ai.AssistantMessage{Model: "test"}
		if !yield(ai.StreamEvent{Type: ai.EventStart, Partial: m}) {
			return
		}
		m.Content = blocks
		if !yield(ai.StreamEvent{Type: ai.EventTextDelta, Partial: m, Delta: m.Text()}) {
			return
		}
		m.StopReason = reason
		yield(ai.StreamEvent{Type: ai.EventDone, Message: m})
	})
}

func lookup() agent.Tool {
	return agent.Tool{Tool: ai.Tool{
		Name:       "lookup",
		Parameters: []byte(`{"type":"object","properties":{"key":{"type":"string"}},"required":["key"]}`),
	}}
}

func invoke(id string) ai.ToolCall {
	return ai.ToolCall{ID: id, Name: "lookup", Arguments: []byte(`{"key":"value"}`)}
}

func TestLoop(t *testing.T) {
	tool := lookup()
	tool.Execute = func(ctx context.Context, id string, args map[string]any, update func(agent.ToolResult)) (agent.ToolResult, error) {
		if args["key"] != "value" || id != "one" {
			t.Error(args, id)
		}
		update(agent.ToolResult{Details: "working"})
		return agent.ToolResult{Content: []ai.Content{ai.TextContent{Text: "result"}}}, nil
	}
	var stages []string
	calls := 0
	cfg := agent.LoopConfig{
		Model:         ai.Model{ID: "test"},
		StreamOptions: ai.SimpleStreamOptions{Reasoning: ai.ThinkingHigh},
		TransformContext: func(ctx context.Context, m []ai.Message) ([]ai.Message, error) {
			stages = append(stages, "transform")
			m[1] = ai.User("transformed")
			return m, nil
		},
		ConvertToLLM: func(ctx context.Context, m []ai.Message) ([]ai.Message, error) {
			stages = append(stages, "convert")
			if m[1].(ai.UserMessage).Content[0].(ai.TextContent).Text != "transformed" {
				t.Error("wrong transform order")
			}
			return m, nil
		},
		Stream: func(_ context.Context, m ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.EventStream {
			stages = append(stages, "stream")
			if m.ID != "test" || opts.Reasoning != ai.ThinkingHigh || in.SystemPrompt != "system" || len(in.Tools) != 1 {
				t.Fatal("missing request fields")
			}
			calls++
			if calls == 1 {
				return reply(ai.StopReasonToolUse, invoke("one"))
			}
			if calls != 2 || len(in.Messages) != 3 {
				t.Fatal(in.Messages)
			}
			result := in.Messages[2].(ai.ToolResultMessage)
			if result.IsError || result.ToolCallID != "one" || result.Details != "checked" {
				t.Fatal(result)
			}
			return reply(ai.StopReasonStop, ai.TextContent{Text: "done"})
		},
		BeforeToolCall: func(_ context.Context, c agent.ToolCallContext) (agent.BeforeToolCallResult, error) {
			if c.Args["key"] != "value" || len(c.Context.Messages) != 3 {
				t.Fatal(c)
			}
			return agent.BeforeToolCallResult{}, nil
		},
		AfterToolCall: func(_ context.Context, c agent.ToolCallContext, r agent.ToolResult) (agent.AfterToolCallResult, error) {
			return agent.AfterToolCallResult{Details: "checked"}, nil
		},
	}
	var events []agent.EventType
	input := agent.Context{SystemPrompt: "system", Tools: []agent.Tool{tool}}
	added, err := agent.RunLoop(context.Background(), []ai.Message{ai.User("original")}, input, cfg, func(e agent.Event) {
		events = append(events, e.Type)
		if e.Type == agent.EventAgentEnd && len(e.Messages) != 5 {
			t.Error("missing messages")
		}
	})
	if err != nil || len(added) != 5 || added[0].(agent.ToolStateChanges).ToolsAdded[0].Name != "lookup" || added[1].(ai.UserMessage).Content[0].(ai.TextContent).Text != "original" {
		t.Fatal(err, added)
	}
	want := []agent.EventType{
		agent.EventAgentStart, agent.EventTurnStart, agent.EventMessageStart, agent.EventMessageEnd,
		agent.EventMessageStart, agent.EventMessageEnd,
		agent.EventMessageStart, agent.EventMessageUpdate, agent.EventMessageEnd,
		agent.EventToolExecutionStart, agent.EventToolExecutionUpdate, agent.EventToolExecutionEnd,
		agent.EventMessageStart, agent.EventMessageEnd, agent.EventTurnEnd,
		agent.EventTurnStart, agent.EventMessageStart, agent.EventMessageUpdate, agent.EventMessageEnd, agent.EventTurnEnd, agent.EventAgentEnd,
	}
	if !slices.Equal(events, want) {
		t.Fatal(events)
	}
	if strings.Join(stages, ",") != "transform,convert,stream,transform,convert,stream" {
		t.Fatal(stages)
	}
}

func TestRequestAPIKey(t *testing.T) {
	var stages []string
	calls := 0
	cfg := agent.LoopConfig{
		Model:         ai.Model{Provider: "p"},
		StreamOptions: ai.SimpleStreamOptions{StreamOptions: ai.StreamOptions{APIKey: "fallback"}},
		ConvertToLLM: func(_ context.Context, messages []ai.Message) ([]ai.Message, error) {
			stages = append(stages, "convert")
			return messages, nil
		},
		GetAPIKey: func(_ context.Context, provider string) (string, error) {
			stages = append(stages, provider)
			if calls == 0 {
				return "temporary", nil
			}
			return "", nil
		},
		Stream: func(_ context.Context, _ ai.Model, _ ai.Context, opts ai.SimpleStreamOptions) ai.EventStream {
			stages = append(stages, "stream")
			calls++
			if calls == 1 && opts.APIKey != "temporary" || calls == 2 && opts.APIKey != "fallback" {
				t.Fatalf("wrong key on request %d", calls)
			}
			return reply(ai.StopReasonStop)
		},
		FinishTurn: func(context.Context, agent.TurnContext) (agent.TurnDecision, error) {
			if calls == 1 {
				return agent.ContinueTurn, nil
			}
			return agent.EndTurn, nil
		},
	}
	input := agent.Context{Messages: []ai.Message{ai.User("start")}}
	_, err := agent.ContinueLoop(context.Background(), input, cfg, nil)
	if err != nil || strings.Join(stages, ",") != "convert,p,stream,convert,p,stream" {
		t.Fatal(err, stages)
	}
}

func TestCancelAPIKeyLookup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := agent.LoopConfig{
		GetAPIKey: func(c context.Context, _ string) (string, error) {
			cancel()
			if !errors.Is(c.Err(), context.Canceled) {
				t.Fatal("lookup did not receive request cancellation")
			}
			return "late", nil
		},
		Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.EventStream {
			t.Fatal("model called after cancellation")
			return nil
		},
	}
	msgs, err := agent.RunLoop(ctx, []ai.Message{ai.User("start")}, agent.Context{}, cfg, nil)
	if !errors.Is(err, context.Canceled) || len(msgs) != 2 || msgs[1].(ai.AssistantMessage).StopReason != ai.StopReasonAborted {
		t.Fatal(err, msgs)
	}
}

func TestToolPolicy(t *testing.T) {
	for _, name := range []string{"invalid", "unknown", "denied", "hook error", "truncated", "duplicate", "failure", "panic"} {
		t.Run(name, func(t *testing.T) {
			tool := lookup()
			var executions atomic.Int32
			tool.Execute = func(context.Context, string, map[string]any, func(agent.ToolResult)) (agent.ToolResult, error) {
				executions.Add(1)
				if name == "panic" {
					panic("secret")
				}
				return agent.ToolResult{}, errors.New("secret")
			}
			call := invoke("id")
			reason := ai.StopReasonToolUse
			switch name {
			case "truncated":
				reason = ai.StopReasonLength
			case "invalid":
				call.Arguments = []byte(`{"other":true}`)
			case "unknown":
				call.Name = "unknown"
			}
			cfg := agent.LoopConfig{
				BeforeToolCall: func(context.Context, agent.ToolCallContext) (agent.BeforeToolCallResult, error) {
					if name == "hook error" {
						return agent.BeforeToolCallResult{}, errors.New("secret")
					}
					return agent.BeforeToolCallResult{Block: name == "denied"}, nil
				},
				Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.EventStream {
					if name == "duplicate" {
						return reply(reason, call, call)
					}
					return reply(reason, call)
				},
				FinishTurn: func(context.Context, agent.TurnContext) (agent.TurnDecision, error) { return agent.EndTurn, nil },
			}
			input := agent.Context{Tools: []agent.Tool{tool}, Messages: []ai.Message{ai.User("go")}}
			messages, err := agent.ContinueLoop(context.Background(), input, cfg, nil)
			if err != nil || len(messages) < 3 {
				t.Fatal(messages, err)
			}
			for _, m := range messages[2:] {
				r := m.(ai.ToolResultMessage)
				if !r.IsError || strings.Contains(r.Content[0].(ai.TextContent).Text, "secret") {
					t.Fatal("unsafe result")
				}
			}
			want := int32(0)
			if name == "failure" || name == "panic" {
				want = 1
			}
			if executions.Load() != want {
				t.Fatal(executions.Load())
			}
		})
	}
}

func TestToolOrdering(t *testing.T) {
	for _, mode := range []agent.ToolExecutionMode{agent.ToolParallel, agent.ToolSequential} {
		t.Run(string(mode), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			tool := lookup()
			tool.ExecutionMode = mode
			secondDone := make(chan struct{})
			tool.Execute = func(ctx context.Context, id string, _ map[string]any, _ func(agent.ToolResult)) (agent.ToolResult, error) {
				if mode == agent.ToolParallel && id == "a" {
					select {
					case <-secondDone:
					case <-ctx.Done():
						return agent.ToolResult{}, ctx.Err()
					}
				}
				return agent.ToolResult{Terminate: true}, nil
			}
			runs := 0
			cfg := agent.LoopConfig{Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.EventStream {
				runs++
				if runs != 1 {
					t.Fatal("unexpected retry")
				}
				return reply(ai.StopReasonToolUse, invoke("a"), invoke("b"))
			}}
			var finished, recorded []string
			input := agent.Context{Tools: []agent.Tool{tool}}
			_, err := agent.RunLoop(ctx, []ai.Message{ai.User("go")}, input, cfg, func(e agent.Event) {
				if e.Type == agent.EventToolExecutionEnd {
					finished = append(finished, e.ToolCall.ID)
					if e.ToolCall.ID == "b" {
						close(secondDone)
					}
				}
				if r, ok := e.Message.(ai.ToolResultMessage); ok && e.Type == agent.EventMessageEnd {
					recorded = append(recorded, r.ToolCallID)
				}
			})
			want := "ab"
			if mode == agent.ToolParallel {
				want = "ba"
			}
			if err != nil || strings.Join(finished, "") != want || strings.Join(recorded, "") != "ab" {
				t.Fatal(err, finished, recorded)
			}
		})
	}
}

func TestCancelBeforeExecution(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tool := lookup()
	tool.Execute = func(context.Context, string, map[string]any, func(agent.ToolResult)) (agent.ToolResult, error) {
		t.Error("tool executed after cancellation")
		return agent.ToolResult{}, nil
	}
	cfg := agent.LoopConfig{
		Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.EventStream {
			return reply(ai.StopReasonToolUse, invoke("first"), invoke("second"))
		},
		BeforeToolCall: func(context.Context, agent.ToolCallContext) (agent.BeforeToolCallResult, error) {
			cancel()
			return agent.BeforeToolCallResult{}, nil
		},
	}
	messages, err := agent.RunLoop(ctx, []ai.Message{ai.User("run")}, agent.Context{Tools: []agent.Tool{tool}}, cfg, nil)
	if !errors.Is(err, context.Canceled) || len(messages) != 5 {
		t.Fatal(messages, err)
	}
	for _, m := range messages[3:] {
		if !m.(ai.ToolResultMessage).IsError {
			t.Fatal(m)
		}
	}
}

func TestModelFailure(t *testing.T) {
	cause := errors.New("connection lost")
	cfg := agent.LoopConfig{Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.EventStream {
		return ai.NewEventStream(func(yield func(ai.StreamEvent) bool) {
			yield(ai.ErrorEvent(ai.AssistantMessage{}, cause))
		})
	}}
	var events []agent.EventType
	input := agent.Context{Messages: []ai.Message{ai.User("continue")}}
	messages, err := agent.ContinueLoop(context.Background(), input, cfg, func(e agent.Event) { events = append(events, e.Type) })
	if !errors.Is(err, cause) || len(messages) != 1 || messages[0].(ai.AssistantMessage).StopReason != ai.StopReasonError {
		t.Fatal(messages, err)
	}
	want := []agent.EventType{agent.EventAgentStart, agent.EventTurnStart, agent.EventMessageStart, agent.EventMessageEnd, agent.EventTurnEnd, agent.EventAgentEnd}
	if !slices.Equal(events, want) {
		t.Fatal(events)
	}
}

func TestTurnAndRequestUpdates(t *testing.T) {
	ctx := context.Background()
	var order []string
	var a *agent.Agent
	enabled := true
	requests := 0
	cfg := agent.LoopConfig{
		Model:         ai.Model{ID: "base"},
		StreamOptions: ai.SimpleStreamOptions{Thinking: &enabled},
		PrepareRequest: func(_ context.Context, r agent.PrepareRequestContext) (agent.RequestUpdate, error) {
			order = append(order, "prepare")
			if requests == 0 {
				if r.Model.ID != "base" || r.ThinkingLevel != ai.ThinkingHigh || len(r.Context.Messages) != 1 {
					t.Fatal(r)
				}
				return agent.RequestUpdate{Model: &ai.Model{ID: "first"}, ThinkingLevel: ai.ThinkingLow}, nil
			}
			if r.Model.ID != "next" || r.ThinkingLevel != ai.ThinkingOff || r.Context.SystemPrompt != "temporary" {
				t.Fatal(r)
			}
			return agent.RequestUpdate{}, nil
		},
		PrepareNextTurn: func(_ context.Context, turn agent.TurnContext) (agent.TurnUpdate, error) {
			order = append(order, "next")
			if requests != 1 || len(turn.NewMessages) != 2 || turn.Message.Text() != "answer" {
				t.Fatal(turn)
			}
			if turn.Message.ThinkingLevel != ai.ThinkingLow {
				t.Fatal(turn.Message.ThinkingLevel)
			}
			turn.Context.SystemPrompt = "temporary"
			a.Steer(ai.User("late"))
			a.Steer(ai.User("later"))
			return agent.TurnUpdate{Context: &turn.Context, Model: &ai.Model{ID: "next"}, ThinkingLevel: ai.ThinkingOff, Messages: []ai.Message{ai.User("prepared")}}, nil
		},
		FinishTurn: func(_ context.Context, turn agent.TurnContext) (agent.TurnDecision, error) {
			if requests == 1 {
				return agent.ContinueTurn, nil
			}
			return agent.EndTurn, nil
		},
		Stream: func(_ context.Context, model ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.EventStream {
			requests++
			order = append(order, "stream")
			if opts.Thinking != nil {
				t.Fatal("stale thinking switch")
			}
			switch requests {
			case 1:
				if model.ID != "first" || opts.Reasoning != ai.ThinkingLow {
					t.Fatal(model, opts)
				}
			case 2:
				if model.ID != "next" || opts.Reasoning != ai.ThinkingOff || len(in.Messages) != 4 {
					t.Fatal(model, in)
				}
				for i, want := range []string{"prepared", "late"} {
					if in.Messages[i+2].(ai.UserMessage).Content[0].(ai.TextContent).Text != want {
						t.Fatal(in)
					}
				}
			default:
				t.Fatal("extra request")
			}
			return reply(ai.StopReasonStop, ai.TextContent{Text: "answer"})
		},
	}
	a = agent.New(agent.Config{Loop: cfg})
	a.Subscribe(func(_ context.Context, e agent.Event) {
		if e.Type == agent.EventTurnStart || e.Type == agent.EventTurnEnd {
			order = append(order, string(e.Type))
		}
	})
	session, err := agent.NewSession(agent.SessionConfig{Agent: a})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Prompt(ctx, "start"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "turn_start,prepare,stream,turn_end,next,turn_start,prepare,stream,turn_end" {
		t.Fatal(order)
	}
	if a.State().Model.ID != "base" || a.State().ThinkingLevel != ai.ThinkingHigh || len(a.PeekQueuedMessages()) != 1 || len(session.SessionManager().ContextMessages()) != 5 {
		t.Fatal(a.State())
	}
}

func TestPreparationStopsBeforeNextRequest(t *testing.T) {
	for _, stage := range []string{"request", "next", "cancel"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cause := errors.New("prepare failed")
			calls, starts, ends := 0, 0, 0
			cfg := agent.LoopConfig{
				PrepareRequest: func(context.Context, agent.PrepareRequestContext) (agent.RequestUpdate, error) {
					if stage == "request" {
						return agent.RequestUpdate{}, cause
					}
					return agent.RequestUpdate{}, nil
				},
				PrepareNextTurn: func(context.Context, agent.TurnContext) (agent.TurnUpdate, error) {
					if stage == "cancel" {
						cancel()
						return agent.TurnUpdate{}, nil
					}
					return agent.TurnUpdate{}, cause
				},
				FinishTurn: func(context.Context, agent.TurnContext) (agent.TurnDecision, error) { return agent.ContinueTurn, nil },
				Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.EventStream {
					calls++
					if calls > 1 {
						t.Fatal("extra request")
					}
					return reply(ai.StopReasonStop)
				},
			}
			want := cause
			if stage == "cancel" {
				want = context.Canceled
			}
			_, err := agent.RunLoop(ctx, []ai.Message{ai.User("go")}, agent.Context{}, cfg, func(e agent.Event) {
				switch e.Type {
				case agent.EventTurnStart:
					starts++
				case agent.EventTurnEnd:
					ends++
				case agent.EventAgentEnd:
					if !errors.Is(e.Err, want) {
						t.Error(e.Err)
					}
				}
			})
			if !errors.Is(err, want) || starts != 1 || ends != 1 || (stage == "request") != (calls == 0) {
				t.Fatal(err, starts, ends, calls)
			}
		})
	}
}
