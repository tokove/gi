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

func TestOverflowSummaryFitsModelWindow(t *testing.T) {
	const window = 1024
	text := strings.Repeat("oversized text ", 750) + "the end"
	var seen strings.Builder
	summaries, calls := 0, 0
	cfg := agent.LoopConfig{
		Model: ai.Model{ID: "test", ContextWindow: window, MaxTokens: 128},
		Stream: func(_ context.Context, _ ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			if opts.ToolChoice != ai.ToolChoiceNone {
				calls++
				if calls == 1 {
					return failStream(ai.ErrContextOverflow)
				}
				if calls != 2 || len(in.Messages) != 1 || !strings.Contains(in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text, "done") {
					t.Fatal("expected one retry with the final checkpoint")
				}
				return reply(ai.Stop)
			}
			size := compaction.EstimateTokens(ai.User(in.SystemPrompt)) + compaction.EstimateContextTokens(in.Messages) + opts.MaxTokens
			if size > window {
				return failStream(ai.ErrContextOverflow)
			}
			prompt := in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text
			if summaries > 0 && !strings.Contains(prompt, "<previous-summary>") {
				t.Fatal("missing previous checkpoint")
			}
			summaries++
			part, _, _ := strings.Cut(strings.TrimPrefix(prompt, "<conversation>\n"), "\n</conversation>")
			seen.WriteString(strings.TrimPrefix(part, "[User]: "))
			return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
				yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: ai.AssistantMessage{
					StopReason: ai.Stop, Content: []ai.Content{ai.TextContent{Text: "done"}}, Usage: ai.Usage{TotalTokens: 50},
				}})
			})
		},
	}
	a := agent.New(agent.Options{LoopConfig: cfg})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, Compaction: &compaction.Settings{Enabled: true, KeepRecentTokens: 100}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Prompt(context.Background(), text); err != nil {
		t.Fatal(err)
	}
	entries := s.SessionManager().GetBranch("")
	if calls != 2 || summaries < 2 || seen.String() != text || entries[len(entries)-2].Usage.TotalTokens != 50*summaries {
		t.Fatal(calls, summaries, seen.Len())
	}
}

func TestSingleInputOverflowRecovery(t *testing.T) {
	for _, mode := range []string{"builtin", "custom", "failed", "repeated", "disabled", "short", "image", "system"} {
		t.Run(mode, func(t *testing.T) {
			text := strings.Repeat("input ", 100)
			if mode == "short" {
				text = "small"
			}
			var images []ai.ImageContent
			if mode == "image" {
				images = append(images, ai.ImageContent{Data: "image"})
			}
			var initial agent.Context
			if mode == "system" {
				initial.Messages = []ai.Message{ai.SystemMessage{Text: "instructions"}}
			}
			calls, summaries := 0, 0
			cfg := agent.LoopConfig{
				Model: ai.Model{ID: "test", ContextWindow: 1024},
				Stream: func(_ context.Context, _ ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
					if opts.ToolChoice == ai.ToolChoiceNone {
						summaries++
						prompt := in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text
						if !strings.Contains(prompt, text) || strings.Contains(prompt, "partial") {
							t.Fatal("wrong summary input")
						}
						if mode == "failed" {
							return failStream(ai.ErrContextOverflow)
						}
						return reply(ai.Stop, ai.TextContent{Text: "recap"})
					}
					calls++
					if calls == 1 {
						return failStream(ai.ErrContextOverflow, ai.TextContent{Text: "partial"})
					}
					msgs := in.Messages
					if mode == "system" && msgs[0].(ai.SystemMessage).Text == "instructions" {
						msgs = msgs[1:]
					}
					if calls > 2 || len(msgs) != 1 || !strings.Contains(msgs[0].(ai.UserMessage).Content[0].(ai.TextContent).Text, "recap") {
						t.Fatal("invalid recovery request", msgs)
					}
					if mode == "repeated" {
						return failStream(ai.ErrContextOverflow)
					}
					return reply(ai.Stop, ai.TextContent{Text: "done"})
				},
			}
			settings := compaction.Settings{Enabled: mode != "disabled", KeepRecentTokens: 10}
			if mode == "custom" {
				cfg.Model.ContextWindow = 100
				settings.KeepRecentTokens = 20000
			}
			a := agent.New(agent.Options{InitialState: initial, LoopConfig: cfg})
			opts := agent.AgentSessionConfig{Agent: a, Compaction: &settings}
			if mode == "custom" {
				opts.Summarize = func(_ context.Context, msgs []ai.Message) (string, error) {
					summaries++
					if len(msgs) != 1 || msgs[0].(ai.UserMessage).Content[0].(ai.TextContent).Text != text {
						t.Fatal("incomplete input")
					}
					return "recap", nil
				}
			}
			s, err := agent.NewAgentSession(opts)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			err = s.Prompt(context.Background(), text, images...)
			m := s.SessionManager()
			entries := m.GetBranch("")
			switch mode {
			case "disabled", "short", "image", "failed":
				want := 0
				if mode == "failed" {
					want = 1
				}
				if !errors.Is(err, ai.ErrContextOverflow) || calls != 1 || summaries != want || len(m.BuildSessionContext()) != 2 {
					t.Fatal(err, calls, summaries)
				}
				return
			case "repeated":
				if !errors.Is(err, ai.ErrContextOverflow) {
					t.Fatal(err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
			}
			if calls != 2 || summaries != 1 {
				t.Fatal(calls, summaries)
			}
			n := len(entries)
			if entries[n-2].FirstKeptEntryID != entries[n-4].ID || entries[n-3].TargetID != entries[n-4].ID ||
				entries[n-5].Message.(ai.UserMessage).Content[0].(ai.TextContent).Text != text {
				t.Fatal("lost original input or invalid omission boundary")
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
