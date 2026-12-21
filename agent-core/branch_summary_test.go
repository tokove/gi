package agent_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/agent-core/compaction"
	"github.com/tokove/gi/ai"
)

func TestBranchSummaryTargetAndEdits(t *testing.T) {
	var m agent.SessionManager
	common := appendMessage(t, &m, ai.User("shared request"))
	target := appendMessage(t, &m, ai.AssistantMessage{Content: []ai.Content{ai.TextContent{Text: "other answer"}}})
	editor := appendMessage(t, &m, ai.User("edit this"))
	if err := m.Branch(common); err != nil {
		t.Fatal(err)
	}
	original := appendMessage(t, &m, ai.User("private"))
	hidden := appendMessage(t, &m, ai.User("omitted"))
	call := appendMessage(t, &m, ai.AssistantMessage{Content: []ai.Content{ai.ToolCall{ID: "1", Name: "write", Arguments: []byte(`{"path":"a.go"}`)}}})
	appendMessage(t, &m, ai.ToolResultMessage{ToolCallID: "1", Content: []ai.Content{ai.TextContent{Text: "raw tool output"}}})
	if _, err := m.AppendCompaction("checkpoint", call, 50); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendContextEdit(original, []ai.Content{ai.TextContent{Text: "public"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendContextEdit(hidden, nil); err != nil {
		t.Fatal(err)
	}
	var prompts []string
	a := agent.New(agent.Options{LoopConfig: agent.LoopConfig{Stream: func(_ context.Context, _ ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		if len(in.Tools) != 0 || o.ToolChoice != ai.ToolChoiceNone || len(in.Messages) != 1 {
			t.Fatal("bad request")
		}
		prompts = append(prompts, in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text)
		return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
			yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: ai.AssistantMessage{
				StopReason: ai.Stop, Content: []ai.Content{ai.TextContent{Text: "branch result"}}, Usage: ai.Usage{TotalTokens: 16},
			}})
		})
	}}})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, SessionManager: &m})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := m.LeafID()
	ctx := context.Background()
	opts := compaction.BranchSummaryOptions{CustomInstructions: "focus on tests"}
	text, err := s.NavigateTreeWithSummary(ctx, editor, opts)
	if err != nil || text != "edit this" || len(prompts) != 1 {
		t.Fatal(text, err, len(prompts))
	}
	for _, want := range []string{"public", "write(", "checkpoint", "focus on tests", "## Goal"} {
		if !strings.Contains(prompts[0], want) {
			t.Error("missing", want)
		}
	}
	for _, omit := range []string{"shared request", "other answer", "edit this", "private", "omitted", "raw tool output"} {
		if strings.Contains(prompts[0], omit) {
			t.Error("unexpected", omit)
		}
	}
	entry, ok := m.Entry(m.LeafID())
	if !ok || entry.Type != agent.SessionBranchSummary || entry.ParentID != target || entry.FromID != old || entry.Usage.TotalTokens != 16 || !slices.Equal(entry.Details.ModifiedFiles, []string{"a.go"}) {
		t.Fatal(entry)
	}
	if state := a.State(); len(state.Messages) != 3 || !strings.Contains(state.Messages[2].(ai.UserMessage).Content[0].(ai.TextContent).Text, "branch result") {
		t.Fatal(state)
	}
	if _, err := s.NavigateTreeWithSummary(ctx, entry.ID, opts); err != nil || len(prompts) != 1 {
		t.Fatal("same leaf", err)
	}
	opts.ReplaceInstructions = true
	if _, err := s.NavigateTreeWithSummary(ctx, old, opts); err != nil || len(prompts) != 2 {
		t.Fatal(err)
	}
	if !strings.Contains(prompts[1], "branch result") || !strings.Contains(prompts[1], "focus on tests") || strings.Contains(prompts[1], "## Goal") {
		t.Fatal(prompts[1])
	}
	nested, _ := m.Entry(m.LeafID())
	if nested.ParentID != old || !slices.Equal(nested.Details.ModifiedFiles, []string{"a.go"}) {
		t.Fatal(nested)
	}
}

func TestBranchSummaryBudget(t *testing.T) {
	const window = 1024
	var m agent.SessionManager
	root := appendMessage(t, &m, ai.User("older request"))
	appendMessage(t, &m, ai.User("last request"))
	calls := 0
	a := agent.New(agent.Options{LoopConfig: agent.LoopConfig{
		Model: ai.Model{ContextWindow: window},
		Stream: func(_ context.Context, _ ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			calls++
			prompt := in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text
			if strings.Contains(prompt, "older request") || !strings.Contains(prompt, "[User]: last") {
				t.Fatal(prompt)
			}
			return reply(ai.Stop, ai.TextContent{Text: "recent"})
		},
	}})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, SessionManager: &m})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := m.LeafID()
	ctx := context.Background()
	if _, err := s.NavigateTreeWithSummary(ctx, root, compaction.BranchSummaryOptions{ReserveTokens: window}); err == nil || m.LeafID() != old || calls != 0 {
		t.Fatal("invalid budget", err)
	}
	if _, err := s.NavigateTreeWithSummary(ctx, root, compaction.BranchSummaryOptions{ReserveTokens: window - 1}); err == nil || m.LeafID() != old || calls != 0 {
		t.Fatal("silently dropped the entire branch", err)
	}
	text, err := s.NavigateTreeWithSummary(ctx, root, compaction.BranchSummaryOptions{ReserveTokens: window - 3})
	e, _ := m.Entry(m.LeafID())
	if err != nil || text != "older request" || e.ParentID != "" || e.FromID != old || calls != 1 {
		t.Fatal(text, err, e)
	}
	if _, err := s.NavigateTree(old); err != nil || calls != 1 {
		t.Fatal("ordinary navigation made a request", err)
	}
}

func TestBranchSummaryInterrupted(t *testing.T) {
	for _, mode := range []string{"abort", "cancel", "queue", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			var m agent.SessionManager
			root := appendMessage(t, &m, ai.User("start"))
			started, release := make(chan struct{}), make(chan struct{})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			a := agent.New(agent.Options{LoopConfig: agent.LoopConfig{Stream: func(ctx context.Context, _ ai.Model, _ ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
				close(started)
				select {
				case <-ctx.Done():
				case <-release:
				}
				if mode == "truncated" {
					return reply(ai.Length, ai.TextContent{Text: "partial"})
				}
				return reply(ai.Stop, ai.TextContent{Text: "later"})
			}}})
			s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, SessionManager: &m})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			old := m.LeafID()
			done := make(chan error, 1)
			go func() { _, err := s.NavigateTreeWithSummary(ctx, root, compaction.BranchSummaryOptions{}); done <- err }()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("summary did not start")
			}
			if !a.State().IsStreaming || m.LeafID() != old || !errors.Is(a.Prompt(ctx, "busy"), agent.ErrBusy) || !errors.Is(s.Close(), agent.ErrBusy) {
				t.Fatal("not reserved")
			}
			var want error
			switch mode {
			case "abort":
				a.Abort()
				want = context.Canceled
			case "cancel":
				cancel()
				want = context.Canceled
			case "queue":
				a.FollowUp(ai.User("stay here"))
				want = agent.ErrBusy
				close(release)
			case "truncated":
				close(release)
			}
			err = <-done
			if err == nil || want != nil && !errors.Is(err, want) || m.LeafID() != old || a.State().IsStreaming || len(a.State().Messages) != 1 || a.HasQueuedMessages() != (mode == "queue") {
				t.Fatal(err, m.LeafID(), a.State())
			}
		})
	}
}
