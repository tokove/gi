package agent_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/agent-core/compaction"
	"github.com/tokove/gi/ai"
)

func TestSessionRestore(t *testing.T) {
	ctx := context.Background()
	m := &agent.SessionManager{}
	tool := lookup()
	tool.Execute = func(context.Context, string, map[string]any, func(agent.ToolResult)) (agent.ToolResult, error) {
		return agent.ToolResult{Content: []ai.Content{ai.TextContent{Text: "ok"}}}, nil
	}
	requests := 0
	opts := agent.Options{
		InitialState: agent.Context{SystemPrompt: "system", Tools: []agent.Tool{tool}},
		LoopConfig: agent.LoopConfig{
			Stream: func(ctx context.Context, model ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
				requests++
				if requests == 1 {
					return reply(ai.ToolUse, invoke("call"))
				}
				if requests == 4 {
					if len(in.Messages) != 5 || in.SystemPrompt != "new" || len(in.Tools) != 1 {
						t.Fatal(in)
					}
					if in.Messages[2].(ai.ToolResultMessage).ToolCallID != "call" {
						t.Fatal(in.Messages)
					}
				}
				return reply(ai.Stop, ai.TextContent{Text: "done"})
			},
		},
	}
	a := agent.New(opts)
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, SessionManager: m})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: agent.New(opts), SessionManager: m}); !errors.Is(err, agent.ErrBusy) {
		t.Fatal(err)
	}
	if err := s.Prompt(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	if len(m.Entries()) != 5 {
		t.Fatal("stream deltas should not be recorded", m.Entries())
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Prompt(ctx, "closed"); !errors.Is(err, agent.ErrSessionClosed) {
		t.Fatal(err)
	}
	if err := a.Prompt(ctx, "detached"); err != nil {
		t.Fatal(err)
	}
	if len(m.Entries()) != 5 {
		t.Fatal("subscriber not removed")
	}
	opts.InitialState.SystemPrompt = "new"
	restored, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: agent.New(opts), SessionManager: m})
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if err := restored.Prompt(ctx, "next"); err != nil {
		t.Fatal(err)
	}
	entries := m.Entries()
	if len(entries) != 7 || entries[6].ParentID != entries[5].ID {
		t.Fatal(entries)
	}
}

func TestSessionAutoCompaction(t *testing.T) {
	ctx := context.Background()
	m := &agent.SessionManager{}
	for _, msg := range []ai.Message{
		ai.User("first"),
		ai.AssistantMessage{StopReason: ai.Stop, Usage: ai.Usage{TotalTokens: 90}},
	} {
		if _, err := m.AppendMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	summaries := 0
	a := agent.New(agent.Options{
		InitialState: agent.Context{SystemPrompt: "active", Tools: []agent.Tool{lookup()}},
		LoopConfig: agent.LoopConfig{
			Model: ai.Model{ContextWindow: 100},
			Stream: func(ctx context.Context, model ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
				if in.SystemPrompt != "active" || len(in.Tools) != 1 || len(in.Messages) != 2 {
					t.Fatal(in)
				}
				summary := in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text
				if !strings.Contains(summary, "recap") {
					t.Fatal("missing summary")
				}
				return reply(ai.Stop, ai.TextContent{Text: "finished"})
			},
		},
	})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{
		Agent: a, SessionManager: m,
		Compaction: &compaction.Settings{Enabled: true, KeepRecentTokens: 1, ReserveTokens: 20},
		Summarize: func(ctx context.Context, prefix []ai.Message) (string, error) {
			summaries++
			if len(prefix) != 2 {
				t.Fatal(prefix)
			}
			return "recap", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Prompt(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	entries := m.Entries()
	if len(entries) != 7 || entries[4].Summary != "recap" || entries[4].FirstKeptEntryID != entries[3].ID || entries[4].TokensBefore != 92 {
		t.Fatal(entries)
	}
	// The old declaration is outside the retained prefix, so the loop
	// declares the active tool again after compaction.
	for _, i := range []int{2, 5} {
		if change, ok := entries[i].Message.(agent.ToolStateChanges); !ok || len(change.ToolsAdded) != 1 || change.ToolsAdded[0].Name != "lookup" {
			t.Fatal(entries[i])
		}
	}
	if summaries != 1 || len(a.State().Messages) != 4 || len(m.BuildSessionContext()) != 4 {
		t.Fatal("incorrect projection")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendCompaction("new summary", entries[6].ID, 123); err != nil {
		t.Fatal(err)
	}
	active := m.BuildSessionContext()
	if len(active) != 2 || !strings.Contains(active[0].(ai.UserMessage).Content[0].(ai.TextContent).Text, "new summary") {
		t.Fatal(active)
	}
	if len(m.Entries()) != 8 {
		t.Fatal("lost original entries")
	}
}

func TestCompactPreservesToolBatch(t *testing.T) {
	messages := []ai.Message{
		ai.User("old"),
		ai.AssistantMessage{StopReason: ai.ToolUse, Content: []ai.Content{invoke("a"), invoke("b")}},
		ai.ToolResultMessage{ToolCallID: "a"},
		ai.ToolResultMessage{ToolCallID: "b", Content: []ai.Content{ai.TextContent{Text: "large output"}}},
	}
	a := agent.New(agent.Options{InitialState: agent.Context{Messages: messages}})
	cfg := agent.AgentSessionConfig{
		Agent: a, Compaction: &compaction.Settings{KeepRecentTokens: 1},
		Summarize: func(ctx context.Context, old []ai.Message) (string, error) {
			if len(old) != 1 {
				t.Fatal("split a tool batch", old)
			}
			return "old summary", nil
		},
	}
	s, err := agent.NewAgentSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := s.Compact(context.Background())
	if !changed || err != nil {
		t.Fatal(changed, err)
	}
	m := s.SessionManager()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	entries := m.Entries()
	if entries[4].FirstKeptEntryID != entries[1].ID {
		t.Fatal(entries)
	}
	if _, err := m.AppendCompaction("bad", entries[2].ID, 42); err == nil {
		t.Fatal("accepted tool result as cut point")
	}
	active := m.BuildSessionContext()
	if len(active) != 4 || active[1].Role() != "assistant" || active[3].Role() != "toolResult" {
		t.Fatal(active)
	}
}

func TestCancelCompaction(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a := agent.New(agent.Options{InitialState: agent.Context{Messages: []ai.Message{ai.User("one"), ai.User("two")}}})
	entered := make(chan struct{})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{
		Agent: a, Compaction: &compaction.Settings{KeepRecentTokens: 1},
		Summarize: func(ctx context.Context, old []ai.Message) (string, error) {
			close(entered)
			<-ctx.Done()
			return "late result", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	done := make(chan error, 1)
	go func() { _, err := s.Compact(ctx); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("did not start")
	}
	if err := s.Prompt(ctx, "overlap"); !errors.Is(err, agent.ErrBusy) {
		t.Fatal(err)
	}
	a.Abort()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(s.SessionManager().Entries()) != 2 || len(a.State().Messages) != 2 {
		t.Fatal("canceled compaction changed history")
	}
}

func TestFailedSummaryKeepsHistory(t *testing.T) {
	cause := errors.New("summary unavailable")
	a := agent.New(agent.Options{
		InitialState: agent.Context{Messages: []ai.Message{ai.User("one"), ai.User("two")}},
	})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{
		Agent: a, Compaction: &compaction.Settings{KeepRecentTokens: 1},
		Summarize: func(context.Context, []ai.Message) (string, error) { return "", cause },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	changed, err := s.Compact(context.Background())
	if changed || !errors.Is(err, cause) || len(s.SessionManager().Entries()) != 2 || len(a.State().Messages) != 2 {
		t.Fatal("failed summary changed history", changed, err)
	}
}

func TestCompactionIgnoresUsageFromEarlierContext(t *testing.T) {
	m := &agent.SessionManager{}
	if _, err := m.AppendMessage(ai.User("old")); err != nil {
		t.Fatal(err)
	}
	id, err := m.AppendMessage(ai.AssistantMessage{
		StopReason: ai.Stop, Usage: ai.Usage{TotalTokens: 90},
		Content: []ai.Content{ai.TextContent{Text: "kept"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendCompaction("recap", id, 90); err != nil {
		t.Fatal(err)
	}

	a := agent.New(agent.Options{LoopConfig: agent.LoopConfig{
		Model: ai.Model{ContextWindow: 100},
		Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
				yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: ai.AssistantMessage{
					StopReason: ai.Stop, Usage: ai.Usage{Input: 81, Output: 2, CacheRead: 3, CacheWrite: 1},
				}})
			})
		},
	}})
	calls := 0
	session, err := agent.NewAgentSession(agent.AgentSessionConfig{
		Agent: a, SessionManager: m,
		Compaction: &compaction.Settings{Enabled: true, ReserveTokens: 20, KeepRecentTokens: 1},
		Summarize:  func(context.Context, []ai.Message) (string, error) { calls++; return "updated", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Prompt(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Errorf("retained usage caused %d unnecessary summaries", calls)
	}
	if err := session.Prompt(context.Background(), "two"); err != nil {
		t.Fatal(err)
	}
	entries := m.Entries()
	if calls != 1 || entries[len(entries)-2].TokensBefore != 88 {
		t.Fatalf("fresh usage should trigger one summary at 88 tokens, got %d summaries, %d tokens", calls, entries[len(entries)-2].TokensBefore)
	}
	if entries[1].Message.(ai.AssistantMessage).Usage.TotalTokens != 90 {
		t.Fatal("original usage was changed")
	}
}
