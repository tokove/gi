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

func reply(reason ai.StopReason, blocks ...ai.Content) ai.AssistantMessageEventStream {
	return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
		m := ai.AssistantMessage{Model: "test"}
		if !yield(ai.AssistantMessageEvent{Type: ai.EventStart, Partial: m}) {
			return
		}
		m.Content = blocks
		if !yield(ai.AssistantMessageEvent{Type: ai.EventTextDelta, Partial: m, Delta: m.Text()}) {
			return
		}
		m.StopReason = reason
		yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: m})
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
			m[0] = ai.User("transformed")
			return m, nil
		},
		ConvertToLLM: func(ctx context.Context, m []ai.Message) ([]ai.Message, error) {
			stages = append(stages, "convert")
			if m[0].(ai.UserMessage).Content[0].(ai.TextContent).Text != "transformed" {
				t.Error("wrong transform order")
			}
			return m, nil
		},
		Stream: func(_ context.Context, m ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			stages = append(stages, "stream")
			if m.ID != "test" || opts.Reasoning != ai.ThinkingHigh || in.SystemPrompt != "system" || len(in.Tools) != 1 {
				t.Fatal("missing request fields")
			}
			calls++
			if calls == 1 {
				return reply(ai.ToolUse, invoke("one"))
			}
			if calls != 2 || len(in.Messages) != 3 {
				t.Fatal(in.Messages)
			}
			result := in.Messages[2].(ai.ToolResultMessage)
			if result.IsError || result.ToolCallID != "one" || result.Details != "checked" {
				t.Fatal(result)
			}
			return reply(ai.Stop, ai.TextContent{Text: "done"})
		},
		BeforeToolCall: func(_ context.Context, c agent.ToolCallContext) (agent.BeforeToolCallResult, error) {
			if c.Args["key"] != "value" || len(c.Context.Messages) != 2 {
				t.Fatal(c)
			}
			return agent.BeforeToolCallResult{}, nil
		},
		AfterToolCall: func(_ context.Context, c agent.ToolCallContext, r agent.ToolResult) (agent.ToolResult, error) {
			r.Details = "checked"
			return r, nil
		},
	}
	var events []agent.EventType
	input := agent.Context{SystemPrompt: "system", Tools: []agent.Tool{tool}}
	added, err := agent.RunAgentLoop(context.Background(), []ai.Message{ai.User("original")}, input, cfg, func(e agent.Event) {
		events = append(events, e.Type)
		if e.Type == agent.AgentEnd && len(e.Messages) != 4 {
			t.Error("missing messages")
		}
	})
	if err != nil || len(added) != 4 || added[0].(ai.UserMessage).Content[0].(ai.TextContent).Text != "original" {
		t.Fatal(err, added)
	}
	want := []agent.EventType{
		agent.AgentStart, agent.TurnStart, agent.MessageStart, agent.MessageEnd,
		agent.MessageStart, agent.MessageUpdate, agent.MessageEnd,
		agent.ToolExecutionStart, agent.ToolExecutionUpdate, agent.ToolExecutionEnd,
		agent.MessageStart, agent.MessageEnd, agent.TurnEnd,
		agent.TurnStart, agent.MessageStart, agent.MessageUpdate, agent.MessageEnd, agent.TurnEnd, agent.AgentEnd,
	}
	if !slices.Equal(events, want) {
		t.Fatal(events)
	}
	if strings.Join(stages, ",") != "transform,convert,stream,transform,convert,stream" {
		t.Fatal(stages)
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
			reason := ai.ToolUse
			switch name {
			case "truncated":
				reason = ai.Length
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
				Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
					if name == "duplicate" {
						return reply(reason, call, call)
					}
					return reply(reason, call)
				},
				FinishTurn: func(context.Context, agent.TurnContext) (agent.TurnDecision, error) { return agent.EndTurn, nil },
			}
			input := agent.Context{Tools: []agent.Tool{tool}, Messages: []ai.Message{ai.User("go")}}
			messages, err := agent.RunAgentLoopContinue(context.Background(), input, cfg, nil)
			if err != nil || len(messages) < 2 {
				t.Fatal(messages, err)
			}
			for _, m := range messages[1:] {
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
	for _, mode := range []agent.ToolExecutionMode{agent.Parallel, agent.Sequential} {
		t.Run(string(mode), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			tool := lookup()
			tool.ExecutionMode = mode
			secondDone := make(chan struct{})
			tool.Execute = func(ctx context.Context, id string, _ map[string]any, _ func(agent.ToolResult)) (agent.ToolResult, error) {
				if mode == agent.Parallel && id == "a" {
					select {
					case <-secondDone:
					case <-ctx.Done():
						return agent.ToolResult{}, ctx.Err()
					}
				}
				return agent.ToolResult{Terminate: true}, nil
			}
			runs := 0
			cfg := agent.LoopConfig{Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
				runs++
				if runs != 1 {
					t.Fatal("unexpected retry")
				}
				return reply(ai.ToolUse, invoke("a"), invoke("b"))
			}}
			var finished, recorded []string
			input := agent.Context{Tools: []agent.Tool{tool}}
			_, err := agent.RunAgentLoop(ctx, []ai.Message{ai.User("go")}, input, cfg, func(e agent.Event) {
				if e.Type == agent.ToolExecutionEnd {
					finished = append(finished, e.ToolCall.ID)
					if e.ToolCall.ID == "b" {
						close(secondDone)
					}
				}
				if r, ok := e.Message.(ai.ToolResultMessage); ok && e.Type == agent.MessageEnd {
					recorded = append(recorded, r.ToolCallID)
				}
			})
			want := "ab"
			if mode == agent.Parallel {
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
		Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			return reply(ai.ToolUse, invoke("first"), invoke("second"))
		},
		BeforeToolCall: func(context.Context, agent.ToolCallContext) (agent.BeforeToolCallResult, error) {
			cancel()
			return agent.BeforeToolCallResult{}, nil
		},
	}
	messages, err := agent.RunAgentLoop(ctx, []ai.Message{ai.User("run")}, agent.Context{Tools: []agent.Tool{tool}}, cfg, nil)
	if !errors.Is(err, context.Canceled) || len(messages) != 4 {
		t.Fatal(messages, err)
	}
	for _, m := range messages[2:] {
		if !m.(ai.ToolResultMessage).IsError {
			t.Fatal(m)
		}
	}
}

func TestModelFailure(t *testing.T) {
	cause := errors.New("connection lost")
	cfg := agent.LoopConfig{Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
			yield(ai.ErrorEvent(ai.AssistantMessage{}, cause))
		})
	}}
	var events []agent.EventType
	input := agent.Context{Messages: []ai.Message{ai.User("continue")}}
	messages, err := agent.RunAgentLoopContinue(context.Background(), input, cfg, func(e agent.Event) { events = append(events, e.Type) })
	if !errors.Is(err, cause) || len(messages) != 1 || messages[0].(ai.AssistantMessage).StopReason != ai.Error {
		t.Fatal(messages, err)
	}
	want := []agent.EventType{agent.AgentStart, agent.TurnStart, agent.MessageStart, agent.MessageEnd, agent.TurnEnd, agent.AgentEnd}
	if !slices.Equal(events, want) {
		t.Fatal(events)
	}
}
