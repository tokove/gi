package agent_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/agent-core/compaction"
	"github.com/tokove/gi/ai"
)

func failStream(err error, blocks ...ai.Content) ai.AssistantMessageEventStream {
	return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
		yield(ai.ErrorEvent(ai.AssistantMessage{Content: blocks}, err))
	})
}

func TestSessionAPIKeyPerAttempt(t *testing.T) {
	var lookups []string
	calls := 0
	cfg := agent.LoopConfig{
		Model: ai.Model{Provider: "initial"},
		PrepareRequest: func(context.Context, agent.PrepareRequestContext) (agent.RequestUpdate, error) {
			if calls == 0 {
				return agent.RequestUpdate{Model: &ai.Model{Provider: "first"}}, nil
			}
			return agent.RequestUpdate{Model: &ai.Model{Provider: "second"}}, nil
		},
		GetAPIKey: func(_ context.Context, provider string) (string, error) {
			lookups = append(lookups, provider)
			if provider == "first" {
				return "temporary", nil
			}
			return "", nil
		},
		Stream: func(_ context.Context, model ai.Model, _ ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			calls++
			if calls == 1 {
				if model.Provider != "first" || opts.APIKey != "temporary" {
					t.Fatal("missing first provider credential")
				}
				return failStream(io.ErrUnexpectedEOF)
			}
			if model.Provider != "second" || opts.APIKey != "" {
				t.Fatal("retry reused the first provider credential")
			}
			return reply(ai.Stop)
		},
	}
	a := agent.New(agent.Options{LoopConfig: cfg})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, Retry: &ai.RetryPolicy{Enabled: true, MaxRetries: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Prompt(context.Background(), "start"); err != nil || calls != 2 || !slices.Equal(lookups, []string{"first", "second"}) {
		t.Fatal(err, calls, lookups)
	}
}

func TestRetryRebuildsPreparedMessages(t *testing.T) {
	calls := 0
	a := agent.New(agent.Options{LoopConfig: agent.LoopConfig{
		PrepareRequest: func(_ context.Context, req agent.PrepareRequestContext) (agent.RequestUpdate, error) {
			req.Context.Messages = append(req.Context.Messages, ai.User("temporary"))
			return agent.RequestUpdate{Context: &req.Context}, nil
		},
		Stream: func(_ context.Context, _ ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			calls++
			if len(in.Messages) != 2 || in.Messages[1].(ai.UserMessage).Content[0].(ai.TextContent).Text != "temporary" {
				t.Fatalf("attempt %d: unexpected prepared messages %v", calls, in.Messages)
			}
			if calls < 3 {
				return failStream(io.ErrUnexpectedEOF)
			}
			return reply(ai.Stop)
		},
	}})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, Retry: &ai.RetryPolicy{Enabled: true, MaxRetries: 2}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Prompt(context.Background(), "start"); err != nil || calls != 3 {
		t.Fatal(calls, err)
	}
	if got := s.SessionManager().BuildSessionContext(); len(got) != 2 || got[1].Role() != "assistant" {
		t.Fatal(got)
	}
}

func TestSessionRequestMessagesStayLocal(t *testing.T) {
	for _, replace := range []bool{false, true} {
		calls := 0
		cfg := agent.LoopConfig{
			PrepareRequest: func(_ context.Context, req agent.PrepareRequestContext) (agent.RequestUpdate, error) {
				req.Context.Messages = append(req.Context.Messages, ai.User("temporary"))
				return agent.RequestUpdate{Context: &req.Context}, nil
			},
			FinishTurn: func(context.Context, agent.TurnContext) (agent.TurnDecision, error) {
				if calls == 1 {
					return agent.ContinueTurn, nil
				}
				return "", nil
			},
			Stream: func(_ context.Context, _ ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
				calls++
				var users []string
				for _, msg := range in.Messages {
					if u, ok := msg.(ai.UserMessage); ok {
						users = append(users, u.Content[0].(ai.TextContent).Text)
					}
				}
				want := []string{"original", "temporary"}
				if replace && calls > 1 {
					want = []string{"replacement", "prepared", "temporary"}
				}
				if replace && calls == 3 {
					want = []string{"replacement", "prepared", "queued", "temporary"}
				}
				if !slices.Equal(users, want) {
					t.Errorf("replace %v request %d: got %v, want %v", replace, calls, users, want)
				}
				if calls == 2 {
					return failStream(io.ErrUnexpectedEOF)
				}
				return reply(ai.Stop)
			},
		}
		if replace {
			cfg.PrepareNextTurn = func(_ context.Context, turn agent.TurnContext) (agent.TurnUpdate, error) {
				turn.Context.Messages = []ai.Message{ai.User("replacement")}
				return agent.TurnUpdate{Context: &turn.Context, Messages: []ai.Message{ai.User("prepared")}}, nil
			}
		}
		a := agent.New(agent.Options{LoopConfig: cfg})
		if replace {
			a.Subscribe(func(e agent.Event) {
				if e.Type == agent.AutoRetryStart {
					a.Steer(ai.User("queued"))
				}
			})
		}
		s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, Retry: &ai.RetryPolicy{Enabled: true, MaxRetries: 1}})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Prompt(context.Background(), "original"); err != nil || calls != 3 {
			t.Fatal(err, calls)
		}
		want := 3
		if replace {
			want += 2
		}
		if got := s.SessionManager().BuildSessionContext(); len(got) != want || got[0].(ai.UserMessage).Content[0].(ai.TextContent).Text != "original" {
			t.Fatal("request changed history", got)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRetryAfterTool(t *testing.T) {
	tool := lookup()
	executions, calls := 0, 0
	tool.Execute = func(context.Context, string, map[string]any, func(agent.ToolResult)) (agent.ToolResult, error) {
		executions++
		return agent.ToolResult{Content: []ai.Content{ai.TextContent{Text: "done"}}}, nil
	}
	a := agent.New(agent.Options{InitialState: agent.Context{Tools: []agent.Tool{tool}}, LoopConfig: agent.LoopConfig{
		Stream: func(_ context.Context, _ ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			calls++
			switch calls {
			case 1:
				return reply(ai.ToolUse, invoke("once"))
			case 2:
				return failStream(io.ErrUnexpectedEOF, invoke("partial"))
			}
			if len(in.Messages) != 3 || in.Messages[2].(ai.ToolResultMessage).ToolCallID != "once" {
				t.Fatal(in.Messages)
			}
			return reply(ai.Stop, ai.TextContent{Text: "final"})
		},
	}})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, Retry: &ai.RetryPolicy{Enabled: true, MaxRetries: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var events []agent.EventType
	a.Subscribe(func(e agent.Event) {
		switch e.Type {
		case agent.AgentEnd:
			if e.WillRetry != (e.Err != nil) {
				t.Error(e)
			}
		case agent.AutoRetryStart:
			if e.Attempt != 1 || e.MaxAttempts != 1 || e.Err != io.ErrUnexpectedEOF {
				t.Error(e)
			}
		case agent.AutoRetryEnd:
			if !e.Success || e.Attempt != 1 {
				t.Error(e)
			}
		default:
			return
		}
		events = append(events, e.Type)
	})
	if err := s.Prompt(context.Background(), "lookup"); err != nil {
		t.Fatal(err)
	}
	if calls != 3 || executions != 1 || !slices.Equal(events, []agent.EventType{agent.AgentEnd, agent.AutoRetryStart, agent.AutoRetryEnd, agent.AgentEnd}) {
		t.Fatal(calls, executions, events)
	}
	m := s.SessionManager()
	entries := m.Entries()
	i := len(entries) - 2
	if entries[i].Type != agent.SessionContextEdit || entries[i].TargetID != entries[i-1].ID || entries[i-1].Message.(ai.AssistantMessage).StopReason != ai.Error || len(m.BuildSessionContext()) != 5 || len(a.State().Messages) != 5 {
		t.Fatal(entries)
	}
}

func TestSessionRetryLimits(t *testing.T) {
	for _, mode := range []string{"disabled", "quota", "exhausted", "transform", "key", "abort", "plain"} {
		t.Run(mode, func(t *testing.T) {
			calls, ends := 0, 0
			p := &ai.RetryPolicy{Enabled: mode != "disabled", MaxRetries: 2}
			if mode == "abort" {
				p = nil
			}
			cause := errors.New("503 overloaded")
			if mode == "quota" {
				cause = errors.New("429 insufficient_quota")
			}
			cfg := agent.LoopConfig{Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
				calls++
				return failStream(cause)
			}}
			if mode == "transform" {
				cfg.TransformContext = func(context.Context, []ai.Message) ([]ai.Message, error) { return nil, cause }
			}
			if mode == "key" {
				cfg.StreamOptions.APIKey = "fallback"
				cfg.GetAPIKey = func(context.Context, string) (string, error) { return "", cause }
			}
			a := agent.New(agent.Options{LoopConfig: cfg})
			s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, Retry: p})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			a.Subscribe(func(e agent.Event) {
				if e.Type == agent.AutoRetryEnd {
					ends++
					if e.Success {
						t.Error("false success")
					}
				}
				if e.Type == agent.AutoRetryStart && mode == "abort" {
					if e.Delay != 2*time.Second || e.MaxAttempts != 3 || !errors.Is(a.Continue(context.Background()), agent.ErrBusy) {
						t.Error(e)
					}
					a.Abort()
				}
			})
			prompt := s.Prompt
			if mode == "plain" {
				prompt = a.Prompt
			}
			err = prompt(context.Background(), "run")
			want, finished := 1, 0
			switch mode {
			case "exhausted":
				want, finished = 3, 1
			case "transform", "key":
				want = 0
			case "abort":
				cause = context.Canceled
				finished = 1
			}
			if !errors.Is(err, cause) || calls != want || finished != ends || a.State().IsStreaming {
				t.Fatal(err, calls, ends)
			}
		})
	}
}

func TestSummaryRetries(t *testing.T) {
	for _, source := range []string{"compaction", "branchSummary"} {
		t.Run(source, func(t *testing.T) {
			var m agent.SessionManager
			first := appendMessage(t, &m, ai.User("old"))
			appendMessage(t, &m, ai.User("next"))
			calls := 0
			a := agent.New(agent.Options{LoopConfig: agent.LoopConfig{
				GetAPIKey: func(context.Context, string) (string, error) {
					t.Error("summary invoked the assistant loop key lookup")
					return "", nil
				},
				Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
					calls++
					if calls == 1 {
						return failStream(io.ErrUnexpectedEOF)
					}
					return reply(ai.Stop, ai.TextContent{Text: "summary"})
				},
			}})
			s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, SessionManager: &m, Retry: &ai.RetryPolicy{Enabled: true, MaxRetries: 1}, Compaction: &compaction.Settings{KeepRecentTokens: 1}})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var events []agent.EventType
			a.Subscribe(func(e agent.Event) {
				if e.Source == source {
					events = append(events, e.Type)
				}
			})
			if source == "compaction" {
				_, err = s.Compact(context.Background())
			} else {
				_, err = s.NavigateTreeWithSummary(context.Background(), first, compaction.BranchSummaryOptions{})
			}
			e, _ := m.Entry(m.LeafID())
			if err != nil || calls != 2 || e.Summary != "summary" || !slices.Equal(events, []agent.EventType{agent.SummarizationRetryScheduled, agent.SummarizationRetryAttemptStart, agent.SummarizationRetryFinished}) {
				t.Fatal(err, calls, e, events)
			}
		})
	}
}

func TestRetryKeepsTurnRestrictions(t *testing.T) {
	calls := 0
	a := agent.New(agent.Options{InitialState: agent.Context{Tools: []agent.Tool{lookup()}}, LoopConfig: agent.LoopConfig{
		FinishTurn: func(context.Context, agent.TurnContext) (agent.TurnDecision, error) {
			if calls == 1 {
				return agent.ContinueTurn, nil
			}
			return "", nil
		},
		PrepareNextTurn: func(_ context.Context, turn agent.TurnContext) (agent.TurnUpdate, error) {
			turn.Context.Tools = nil
			turn.Context.SystemPrompt = "limited"
			return agent.TurnUpdate{Context: &turn.Context, Model: &ai.Model{ID: "routed"}}, nil
		},
		Stream: func(_ context.Context, model ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			calls++
			if calls > 1 && (len(in.Tools) != 0 || in.SystemPrompt != "limited" || model.ID != "routed") {
				t.Fatal("lost turn restrictions")
			}
			if calls == 2 {
				return failStream(io.ErrUnexpectedEOF)
			}
			return reply(ai.Stop, ai.TextContent{Text: "ok"})
		},
	}})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, Retry: &ai.RetryPolicy{Enabled: true, MaxRetries: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Prompt(context.Background(), "start"); err != nil || calls != 3 {
		t.Fatal(calls, err)
	}
}
