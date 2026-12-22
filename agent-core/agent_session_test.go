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
	"github.com/tokove/gi/ai/api/openaicompletions"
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
	if len(m.Entries()) != 6 {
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
	if len(m.Entries()) != 6 {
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
	if len(entries) != 8 || entries[7].ParentID != entries[6].ID {
		t.Fatal(entries)
	}
}

func TestCompactionCountsHostInstructionsAndTools(t *testing.T) {
	a := agent.New(agent.Options{InitialState: agent.Context{
		SystemPrompt: "host", Tools: []agent.Tool{lookup()},
		Messages: []ai.Message{ai.User("old"), ai.SystemMessage{Text: "more"}, ai.User("new")},
	}})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a,
		Compaction: &compaction.Settings{KeepRecentTokens: 1},
		Summarize:  func(context.Context, []ai.Message) (string, error) { return "summary", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if changed, err := s.Compact(context.Background()); err != nil || !changed {
		t.Fatal(changed, err)
	}
	m := s.SessionManager()
	entry, _ := m.Entry(m.LeafID())
	system := agent.ToolStateChanges{SystemMessage: ai.SystemMessage{Text: "host\n\nmore"}, ToolsAdded: []ai.Tool{lookup().Tool}}
	if want := compaction.EstimateTokens(system) + 2; entry.TokensBefore != want || want <= 5 {
		t.Fatalf("tokens before %d, want %d", entry.TokensBefore, want)
	}
}

func TestModelCompactionBudgets(t *testing.T) {
	zero, reserve, negative := 0, 20, -1
	settings := compaction.Settings{
		Enabled: true, ReserveTokens: 10, KeepRecentTokens: 1,
		ModelOverrides: map[string]compaction.ModelOverride{
			"local/tiny": {ReserveTokens: &reserve},
			"local/zero": {ReserveTokens: &zero},
			"local/keep": {KeepRecentTokens: &zero},
			"local/bad":  {KeepRecentTokens: &negative},
		},
	}
	if _, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: agent.New(agent.Options{}), Compaction: &settings}); err == nil {
		t.Fatal("accepted negative model budget")
	}
	delete(settings.ModelOverrides, "local/bad")
	for _, tc := range []struct {
		name         string
		provider, id string
		usage, keep  int
		compact      bool
	}{
		{"local/tiny_over_budget", "local", "tiny", 80, 1, true},
		{"local/tiny_within_budget", "local", "tiny", 79, 1, false},
		{"other/tiny", "other", "tiny", 80, 1, false},
		{"local/zero", "local", "zero", 95, 1, false},
		{"local/keep", "local", "keep", 95, 20000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings.KeepRecentTokens = tc.keep
			a := agent.New(agent.Options{
				InitialState: agent.Context{Messages: []ai.Message{
					ai.User("old"), ai.AssistantMessage{StopReason: ai.Stop, Usage: ai.Usage{TotalTokens: tc.usage}},
				}},
				LoopConfig: agent.LoopConfig{
					Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
						return reply(ai.Stop)
					},
				},
			})
			count := 0
			s, err := agent.NewAgentSession(agent.AgentSessionConfig{
				Agent: a, Compaction: &settings,
				Summarize: func(context.Context, []ai.Message) (string, error) {
					count++
					return "recap", nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := a.SetModel(ai.Model{Provider: tc.provider, ID: tc.id, ContextWindow: 100}); err != nil {
				t.Fatal(err)
			}
			reserve = 0
			defer func() { reserve = 20 }()
			if err := s.Prompt(context.Background(), "next"); err != nil || count > 1 || (count == 1) != tc.compact {
				t.Fatal(err, count)
			}
		})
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
	if len(entries) != 8 || entries[2].Type != agent.SessionThinkingLevelChange || entries[5].Summary != "recap" || entries[5].FirstKeptEntryID != entries[4].ID || entries[5].TokensBefore != 92+compaction.EstimateTokens(entries[3].Message) {
		t.Fatal(entries)
	}
	// The old declaration is outside the retained prefix, so the loop
	// declares the active tool again after compaction.
	for _, i := range []int{3, 6} {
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
	if _, err := m.AppendCompaction("new summary", entries[7].ID, 123); err != nil {
		t.Fatal(err)
	}
	active := m.BuildSessionContext()
	if len(active) != 2 || !strings.Contains(active[0].(ai.UserMessage).Content[0].(ai.TextContent).Text, "new summary") {
		t.Fatal(active)
	}
	if len(m.Entries()) != 9 {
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
	if entries[5].FirstKeptEntryID != entries[1].ID {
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
	if _, err := s.NavigateTree("1"); !errors.Is(err, agent.ErrBusy) {
		t.Fatal(err)
	}
	a.Abort()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(s.SessionManager().Entries()) != 3 || len(a.State().Messages) != 2 {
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
	if changed || !errors.Is(err, cause) || len(s.SessionManager().Entries()) != 3 || len(a.State().Messages) != 2 {
		t.Fatal("failed summary changed history", changed, err)
	}
}

func TestCompactionIgnoresUsageFromEarlierContext(t *testing.T) {
	requests := 0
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
			requests++
			if requests == 2 {
				return reply(ai.Stop, ai.TextContent{Text: "done"})
			}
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
		Summarize: func(context.Context, []ai.Message) (string, error) {
			if requests != 1 {
				t.Fatal("stale usage triggered compaction", requests)
			}
			calls++
			return "updated", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Prompt(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("missing post-run compaction", calls)
	}
	entry, _ := m.Entry(m.LeafID())
	if entry.Type != agent.SessionCompaction || entry.TokensBefore != 87 {
		t.Fatal(entry)
	}
	if err := session.Prompt(context.Background(), "two"); err != nil {
		t.Fatal(err)
	}
	entries := m.Entries()
	if calls != 1 || requests != 2 {
		t.Fatal("unexpected repeated compaction", calls, requests)
	}
	if entries[1].Message.(ai.AssistantMessage).Usage.TotalTokens != 90 {
		t.Fatal("original usage was changed")
	}
}

func TestSessionRestoreSelection(t *testing.T) {
	m := &agent.SessionManager{}
	if _, err := m.AppendModelChange("local", "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendThinkingLevelChange(ai.ThinkingLow); err != nil {
		t.Fatal(err)
	}
	appendMessage(t, m, ai.User("old"))
	appendMessage(t, m, ai.AssistantMessage{Provider: "local", Model: "second", StopReason: ai.Stop})
	kept := appendMessage(t, m, ai.User("kept"))
	if _, err := m.AppendCompaction("summary", kept, 100); err != nil {
		t.Fatal(err)
	}
	p := m.BuildSessionProjection()
	if p.Provider != "local" || p.ModelID != "second" || p.ThinkingLevel != ai.ThinkingLow || len(p.Messages) != 2 {
		t.Fatal(p)
	}

	models := ai.NewModels()
	called := false
	cfg := agent.LoopConfig{
		Model:         ai.Model{Provider: "original", ID: "base"},
		StreamOptions: ai.SimpleStreamOptions{Reasoning: ai.ThinkingHigh},
		Stream: func(_ context.Context, model ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			called = true
			if model.ID != "second" || model.ContextWindow != 100000 || o.Reasoning != ai.ThinkingLow || len(in.Messages) != 2 {
				t.Fatal(model, o, in)
			}
			return reply(ai.Stop)
		},
	}
	a := agent.New(agent.Options{LoopConfig: cfg})
	opts := agent.AgentSessionConfig{Agent: a, SessionManager: m, Models: models}
	if _, err := agent.NewAgentSession(opts); err == nil {
		t.Fatal("missing model accepted")
	}
	if state := a.State(); state.Model.ID != "base" || len(state.Messages) != 0 || state.ThinkingLevel != ai.ThinkingHigh {
		t.Fatal("partial restore", state)
	}
	if err := models.SetProvider(ai.Provider{
		ID: "local", API: openaicompletions.API("https://example.invalid"),
		Models: []ai.Model{{ID: "second", API: "test", ContextWindow: 100000}},
	}); err != nil {
		t.Fatal(err)
	}
	cfg.StreamOptions.APIKey = "test-only"
	if _, err := agent.NewAgentSession(agent.AgentSessionConfig{
		Agent: agent.New(agent.Options{LoopConfig: cfg}), SessionManager: m, Models: models,
	}); err == nil {
		t.Fatal("restored a different provider with an explicit key")
	}
	s, err := agent.NewAgentSession(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if a.State().Model.ID != "second" || a.State().ThinkingLevel != ai.ThinkingLow {
		t.Fatal(a.State())
	}
	if err := s.Continue(context.Background()); err != nil || !called {
		t.Fatal(err, called)
	}
}

func TestSessionNavigateTree(t *testing.T) {
	first := ai.Model{Provider: "local", ID: "first"}
	second := ai.Model{Provider: "local", ID: "second"}
	a := agent.New(agent.Options{LoopConfig: agent.LoopConfig{
		Model: first,
		Stream: func(_ context.Context, model ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			if len(in.Messages) != 1 {
				t.Fatal(in)
			}
			return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
				yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: ai.AssistantMessage{
					Provider: model.Provider, Model: model.ID, StopReason: ai.Stop,
				}})
			})
		},
	}})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a})
	if err != nil {
		t.Fatal(err)
	}
	m := s.SessionManager()
	parent := m.LeafID()
	if _, err := m.AppendThinkingLevelChange(ai.ThinkingHigh); !errors.Is(err, agent.ErrBusy) {
		t.Fatal(err)
	}
	if _, err := m.AppendModelChange("p", "id"); !errors.Is(err, agent.ErrBusy) {
		t.Fatal(err)
	}
	if err := a.PromptMessages(context.Background(), ai.UserMessage{Content: []ai.Content{
		ai.TextContent{Text: "edit"}, ai.ImageContent{}, ai.TextContent{Text: " me"},
	}}); err != nil {
		t.Fatal(err)
	}
	original := m.LeafID()
	entry, _ := m.Entry(original)
	if err := a.SetModel(second); err != nil {
		t.Fatal(err)
	}
	if err := a.SetThinkingLevel(ai.ThinkingHigh); err != nil {
		t.Fatal(err)
	}
	selected := m.LeafID()
	if p := m.BuildSessionProjection(); p.ModelID != "second" || p.ThinkingLevel != ai.ThinkingHigh {
		t.Fatal(p)
	}
	a.Steer(ai.User("pending"))
	if _, err := s.NavigateTree(original); !errors.Is(err, agent.ErrBusy) || !a.HasQueuedMessages() {
		t.Fatal("queued input lost", err)
	}
	a.ClearAllQueues()
	if _, err := s.NavigateTree("missing"); err == nil || m.LeafID() != selected {
		t.Fatal("invalid target changed leaf", err)
	}
	text, err := s.NavigateTree(entry.ParentID)
	if err != nil || text != "edit me" || m.LeafID() != parent {
		t.Fatal(text, err, m.LeafID())
	}
	if state := a.State(); len(state.Messages) != 0 || state.Model.ID != "second" || state.ThinkingLevel != ai.ThinkingHigh {
		t.Fatal(state)
	}
	if err := s.Prompt(context.Background(), "edited"); err != nil {
		t.Fatal(err)
	}
	if p := m.BuildSessionProjection(); p.ModelID != "second" || p.ThinkingLevel != ai.ThinkingHigh || len(p.Messages) != 2 {
		t.Fatal(p)
	}
	if _, err := s.NavigateTree(original); err != nil || m.LeafID() != original || len(a.State().Messages) != 2 {
		t.Fatal(err, a.State())
	}
	if p := m.BuildSessionProjection(); p.ModelID != "first" || p.ThinkingLevel != ai.ThinkingOff {
		t.Fatal("modified original branch", p)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NavigateTree(original); !errors.Is(err, agent.ErrSessionClosed) {
		t.Fatal(err)
	}
	if err := a.SetModel(first); err != nil || m.LeafID() != original {
		t.Fatal(err)
	}
	b := agent.New(agent.Options{LoopConfig: agent.LoopConfig{Model: second}})
	resumed, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: b, SessionManager: m})
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	if b.State().Model.ID != "second" || b.State().ThinkingLevel != ai.ThinkingOff {
		t.Fatal(b.State())
	}
}

func TestSessionResetLeafStartsWithOwnSettings(t *testing.T) {
	var m agent.SessionManager
	old := appendMessage(t, &m, ai.User("other branch"))
	if err := m.ResetLeaf(); err != nil {
		t.Fatal(err)
	}
	a := agent.New(agent.Options{
		InitialState: agent.Context{Messages: []ai.Message{ai.User("stale")}},
		LoopConfig:   agent.LoopConfig{Model: ai.Model{Provider: "local", ID: "new"}},
	})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, SessionManager: &m})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := m.BuildSessionProjection()
	if len(a.State().Messages) != 0 || len(p.Messages) != 0 || p.ModelID != "new" || len(m.GetBranch(old)) != 1 {
		t.Fatal(p)
	}
	if text, err := s.NavigateTree(old); err != nil || text != "other branch" || m.LeafID() != "" {
		t.Fatal(text, err, m.LeafID())
	}
}

func TestSummaryContextTransforms(t *testing.T) {
	for _, mode := range []string{"checkpoint", "split", "branch", "custom", "blocked", "blocked branch"} {
		t.Run(mode, func(t *testing.T) {
			var m agent.SessionManager
			root := appendMessage(t, &m, ai.User("private old"))
			keep := appendMessage(t, &m, ai.User("private new"))
			if _, err := m.AppendCompaction("private recap", keep, 50); err != nil {
				t.Fatal(err)
			}
			appendMessage(t, &m, ai.User("private last"))
			if mode == "split" {
				appendMessage(t, &m, ai.AssistantMessage{Content: []ai.Content{ai.TextContent{Text: "kept"}}})
			}
			blocked := strings.HasPrefix(mode, "blocked")
			cause := errors.New("conversion failed")
			calls := 0
			cfg := agent.LoopConfig{
				TransformContext: func(_ context.Context, msgs []ai.Message) ([]ai.Message, error) {
					for i, msg := range msgs {
						if u, ok := msg.(ai.UserMessage); ok {
							msgs[i] = ai.User(strings.ReplaceAll(u.Content[0].(ai.TextContent).Text, "private", "filtered"))
						}
					}
					return msgs, nil
				},
				ConvertToLLM: func(_ context.Context, msgs []ai.Message) ([]ai.Message, error) {
					if blocked {
						return nil, cause
					}
					for i, msg := range msgs {
						if u, ok := msg.(ai.UserMessage); ok {
							msgs[i] = ai.User(strings.ReplaceAll(u.Content[0].(ai.TextContent).Text, "filtered", "public"))
						}
					}
					return msgs, nil
				},
				Stream: func(_ context.Context, _ ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
					calls++
					text := in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text
					if strings.Contains(text, "private") || !strings.Contains(text, "public") || calls == 1 && !strings.Contains(text, "public recap") {
						t.Fatal("summary bypassed conversion", text)
					}
					return reply(ai.Stop, ai.TextContent{Text: "summary"})
				},
			}
			opts := agent.AgentSessionConfig{Agent: agent.New(agent.Options{LoopConfig: cfg}), SessionManager: &m,
				Compaction: &compaction.Settings{KeepRecentTokens: 1}}
			if mode == "custom" {
				opts.Summarize = func(_ context.Context, msgs []ai.Message) (string, error) {
					calls++
					for _, msg := range msgs {
						if !strings.Contains(msg.(ai.UserMessage).Content[0].(ai.TextContent).Text, "public") {
							t.Fatal("unfiltered custom summary")
						}
					}
					return "summary", nil
				}
			}
			s, err := agent.NewAgentSession(opts)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			before := m.LeafID()
			if strings.HasSuffix(mode, "branch") {
				_, err = s.NavigateTreeWithSummary(context.Background(), root, compaction.BranchSummaryOptions{})
			} else {
				_, err = s.Compact(context.Background())
			}
			if blocked {
				if !errors.Is(err, cause) || calls != 0 || m.LeafID() != before {
					t.Fatal(err, calls, m.LeafID())
				}
				return
			}
			want := 1
			if mode == "split" {
				want = 2
			}
			original, _ := m.Entry(keep)
			if err != nil || calls != want || original.Message.(ai.UserMessage).Content[0].(ai.TextContent).Text != "private new" {
				t.Fatal(err, calls, original)
			}
		})
	}
}

func TestFilteredCheckpointUsesOneSummaryRequest(t *testing.T) {
	var m agent.SessionManager
	appendMessage(t, &m, ai.User("old"))
	long := strings.Repeat("long text ", 1000)
	first := appendMessage(t, &m, ai.User(long))
	if _, err := m.AppendCompaction("private checkpoint", first, 100); err != nil {
		t.Fatal(err)
	}
	last := appendMessage(t, &m, ai.User("latest"))
	calls := 0
	var seen strings.Builder
	cfg := agent.LoopConfig{
		Model: ai.Model{ContextWindow: 1024, MaxTokens: 128},
		TransformContext: func(_ context.Context, msgs []ai.Message) ([]ai.Message, error) {
			msgs[0] = ai.User("filtered checkpoint")
			return msgs, nil
		},
		Stream: func(_ context.Context, model ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			calls++
			prompt := in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text
			if strings.Contains(prompt, "private") {
				t.Fatal("wrong checkpoint")
			}
			part, _, _ := strings.Cut(strings.TrimPrefix(prompt, "<conversation>\n"), "\n</conversation>")
			seen.WriteString(part)
			return reply(ai.Stop, ai.TextContent{Text: "progress"})
		},
	}
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{
		Agent: agent.New(agent.Options{LoopConfig: cfg}), SessionManager: &m,
		Compaction: &compaction.Settings{KeepRecentTokens: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if changed, err := s.Compact(context.Background()); err != nil || !changed {
		t.Fatal(changed, err)
	}
	e, _ := m.Entry(m.LeafID())
	if calls != 1 || e.FirstKeptEntryID != last || seen.String() != "[User]: filtered checkpoint\n\n[User]: "+long {
		t.Fatal("incomplete or repeated history", calls, seen.Len())
	}
}

func TestIncrementalCompaction(t *testing.T) {
	var m agent.SessionManager
	appendMessage(t, &m, ai.User("original"))
	kept := appendMessage(t, &m, ai.User("second"))
	if _, err := m.AppendCompaction("checkpoint", kept, 100); err != nil {
		t.Fatal(err)
	}
	last := appendMessage(t, &m, ai.User("latest"))
	calls := 0
	a := agent.New(agent.Options{LoopConfig: agent.LoopConfig{
		Stream: func(_ context.Context, _ ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			calls++
			prompt := in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text
			if !strings.Contains(prompt, "<previous-summary>\ncheckpoint") || !strings.Contains(prompt, "[User]: second") || strings.Contains(prompt, "[User]: latest") || strings.Contains(prompt, "[User]: original") || strings.Contains(prompt, "Summary of earlier conversation") {
				t.Fatal(prompt)
			}
			return reply(ai.Stop, ai.TextContent{Text: "updated"})
		},
	}})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, SessionManager: &m, Compaction: &compaction.Settings{KeepRecentTokens: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if changed, err := s.Compact(context.Background()); err != nil || !changed {
		t.Fatal(changed, err)
	}
	e, _ := m.Entry(m.LeafID())
	if e.Summary != "updated" || e.FirstKeptEntryID != last || len(a.State().Messages) != 2 {
		t.Fatal(e)
	}
	if changed, err := s.Compact(context.Background()); err != nil || changed || calls != 1 {
		t.Fatal(changed, err, calls)
	}
}

func TestSplitCompactionFailureIsAtomic(t *testing.T) {
	calls := 0
	a := agent.New(agent.Options{
		InitialState: agent.Context{Messages: []ai.Message{ai.User("old"), ai.User("new"), ai.AssistantMessage{Content: []ai.Content{ai.TextContent{Text: "kept"}}}}},
		LoopConfig: agent.LoopConfig{Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			calls++
			if calls == 1 {
				return reply(ai.Stop, ai.TextContent{Text: "first"})
			}
			return reply(ai.Length, ai.TextContent{Text: "partial"})
		}},
	})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, Compaction: &compaction.Settings{KeepRecentTokens: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := s.SessionManager()
	before := m.LeafID()
	if changed, err := s.Compact(context.Background()); err == nil || changed || calls != 2 || m.LeafID() != before || len(a.State().Messages) != 3 {
		t.Fatal(changed, err, calls, m.LeafID())
	}
}
