package agent_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/agent-core/compaction"
	"github.com/tokove/gi/ai"
)

func TestOverflowRecovery(t *testing.T) {
	for _, mode := range []string{"error", "truncated", "repeated", "disabled", "limit", "complete", "failed summary", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			calls, summaries := 0, 0
			cause := errors.New("summary failed")
			cfg := agent.LoopConfig{
				Model: ai.Model{ID: "test", ContextWindow: 1000, MaxTokens: 30},
				Stream: func(_ context.Context, model ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
					calls++
					if calls > 2 {
						t.Fatal("unbounded recovery")
					}
					if calls == 2 {
						if len(in.Messages) != 2 || !strings.Contains(in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text, "recap") || in.Messages[1].(ai.UserMessage).Content[0].(ai.TextContent).Text != "new" {
							t.Fatal(in.Messages)
						}
						if mode != "repeated" {
							return reply(ai.Stop, ai.TextContent{Text: "answer"})
						}
					}
					if mode == "truncated" || mode == "limit" || mode == "complete" {
						return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
							msg := ai.AssistantMessage{Model: model.ID, StopReason: ai.Length, Usage: ai.Usage{Output: 5}, Content: []ai.Content{ai.TextContent{Text: "response"}}}
							if mode == "complete" {
								msg.StopReason = ai.Stop
								msg.Usage.Input = 1001
							}
							yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: msg})
						})
					}
					return failStream(ai.ErrContextOverflow, ai.TextContent{Text: "partial"})
				},
			}
			if mode == "limit" {
				cfg.StreamOptions.MaxTokens = 5
			}
			a := agent.New(agent.Options{InitialState: agent.Context{Messages: []ai.Message{ai.User("old")}}, LoopConfig: cfg})
			s, err := agent.NewAgentSession(agent.AgentSessionConfig{
				Agent: a, Compaction: &compaction.Settings{Enabled: mode != "disabled", KeepRecentTokens: 1},
				Retry: &ai.RetryPolicy{},
				Summarize: func(_ context.Context, prefix []ai.Message) (string, error) {
					summaries++
					if mode == "failed summary" {
						return "", cause
					}
					if mode != "complete" && (len(prefix) != 1 || prefix[0].(ai.UserMessage).Content[0].(ai.TextContent).Text != "old") {
						t.Fatal(prefix)
					}
					return "recap", nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			starts := 0
			var ends []agent.Event
			a.Subscribe(func(e agent.Event) {
				switch e.Type {
				case agent.AutoRetryStart:
					t.Fatal("overflow retried as transient")
				case agent.CompactionStart:
					if e.Reason != agent.CompactionOverflow {
						t.Fatal(e)
					}
					starts++
					if mode == "cancel" {
						a.Abort()
					}
				case agent.CompactionEnd:
					ends = append(ends, e)
					if e.Compaction != nil && s.SessionManager().LeafID() != e.Compaction.ID {
						t.Fatal("event before commit")
					}
					_ = a.State()
				}
			})
			err = s.Prompt(context.Background(), "new")
			m := s.SessionManager()
			switch mode {
			case "disabled", "limit":
				if starts != 0 || calls != 1 || summaries != 0 || (mode == "disabled") != errors.Is(err, ai.ErrContextOverflow) {
					t.Fatal(calls, starts, err)
				}
				return
			case "cancel", "failed summary":
				want := cause
				if mode == "cancel" {
					want = context.Canceled
				}
				if calls != 1 || !errors.Is(err, want) || len(ends) != 1 || ends[0].Success || ends[0].WillRetry || ends[0].Aborted != (mode == "cancel") || len(m.BuildSessionContext()) != 3 {
					t.Fatal(calls, err, ends)
				}
				return
			case "complete":
				if err != nil || calls != 1 || len(ends) != 1 || ends[0].WillRetry || ends[0].Compaction == nil {
					t.Fatal(err, calls, ends)
				}
				return
			case "repeated":
				if !errors.Is(err, ai.ErrContextOverflow) || len(ends) != 2 || ends[1].WillRetry || ends[1].Err == nil {
					t.Fatal(err, ends)
				}
			default:
				if err != nil || len(ends) != 1 || a.State().Err != nil {
					t.Fatal(err, ends)
				}
			}
			if calls != 2 || starts != 1 || summaries != 1 || !ends[0].WillRetry || ends[0].Compaction == nil {
				t.Fatal(calls, starts, summaries, ends)
			}
			entries := m.Entries()
			i := len(entries) - 3
			if entries[i].Type != agent.SessionContextEdit || entries[i].TargetID != entries[i-1].ID || entries[i+1].Type != agent.SessionCompaction || len(m.BuildSessionContext()) != 3 {
				t.Fatal(entries)
			}
		})
	}
}

func TestCompactionReasons(t *testing.T) {
	for _, reason := range []agent.CompactionReason{agent.CompactionManual, agent.CompactionThreshold} {
		t.Run(string(reason), func(t *testing.T) {
			a := agent.New(agent.Options{InitialState: agent.Context{Messages: []ai.Message{ai.User("one"), ai.User("two")}}, LoopConfig: agent.LoopConfig{
				Model: ai.Model{ContextWindow: 10}, Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
					return reply(ai.Stop)
				},
			}})
			s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, Compaction: &compaction.Settings{Enabled: true, ReserveTokens: 9, KeepRecentTokens: 1},
				Summarize: func(context.Context, []ai.Message) (string, error) { return "summary", nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var events []agent.Event
			a.Subscribe(func(e agent.Event) {
				if e.Type == agent.CompactionStart || e.Type == agent.CompactionEnd {
					events = append(events, e)
				}
			})
			if reason == agent.CompactionManual {
				_, err = s.Compact(context.Background())
			} else {
				err = s.Continue(context.Background())
			}
			if err != nil || len(events) != 2 || events[0].Reason != reason || events[1].Reason != reason || events[1].Compaction == nil || !events[1].Success || events[1].WillRetry {
				t.Fatal(err, events)
			}
		})
	}
}

func TestPostRunQueueAndSettlement(t *testing.T) {
	for _, mode := range []string{"agent_end", "compaction", "failed summary", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			calls, settled := 0, 0
			cause := errors.New("summary unavailable")
			var a *agent.Agent
			a = agent.New(agent.Options{LoopConfig: agent.LoopConfig{
				Model: ai.Model{ContextWindow: 100},
				Stream: func(_ context.Context, _ ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
					calls++
					if calls > 1 {
						last := in.Messages[len(in.Messages)-1].(ai.UserMessage)
						if last.Content[0].(ai.TextContent).Text != []string{"first", "second", "third"}[calls-2] {
							t.Fatal(in.Messages)
						}
						return reply(ai.Stop, ai.TextContent{Text: "ok"})
					}
					if mode == "agent_end" {
						return reply(ai.Stop, ai.TextContent{Text: "done"})
					}
					return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
						yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: ai.AssistantMessage{StopReason: ai.Stop, Content: []ai.Content{ai.TextContent{Text: "done"}}, Usage: ai.Usage{TotalTokens: 90}}})
					})
				},
			}})
			queue := func() {
				a.FollowUp(ai.User("third"))
				a.Steer(ai.User("first"))
				a.Steer(ai.User("second"))
			}
			s, err := agent.NewAgentSession(agent.AgentSessionConfig{
				Agent: a, Compaction: &compaction.Settings{Enabled: true, KeepRecentTokens: 1, ReserveTokens: 20},
				Summarize: func(context.Context, []ai.Message) (string, error) {
					switch mode {
					case "compaction":
						queue()
					case "failed summary":
						return "", cause
					case "cancel":
						a.Abort()
					default:
						t.Fatal("unexpected summary")
					}
					return "recap", nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var end agent.Event
			a.Subscribe(func(e agent.Event) {
				if settled > 0 {
					t.Error("event after settlement", e.Type)
				}
				switch e.Type {
				case agent.AgentEnd:
					if mode == "agent_end" && calls == 1 {
						queue()
					}
				case agent.CompactionEnd:
					end = e
				case agent.AgentSettled:
					settled++
					if e.Aborted != (mode == "cancel") || a.HasQueuedMessages() {
						t.Error(e)
					}
				}
			})
			err = s.Prompt(context.Background(), "start")
			if settled != 1 || a.State().IsStreaming {
				t.Fatal(settled)
			}
			switch mode {
			case "cancel":
				if !errors.Is(err, context.Canceled) || !end.Aborted {
					t.Fatal(end, err)
				}
			case "failed summary":
				if err != nil || !errors.Is(end.Err, cause) || calls != 1 || a.State().Messages[1].(ai.AssistantMessage).Text() != "done" {
					t.Fatal(err, end)
				}
			default:
				if err != nil || calls != 4 {
					t.Fatal(err, calls)
				}
			}
		})
	}
}
