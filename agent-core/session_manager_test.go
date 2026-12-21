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

func TestSystemSectionsSurviveCompactionAndReset(t *testing.T) {
	m := &agent.SessionManager{}
	appendMessage(t, m, agent.ToolStateChanges{SystemMessage: ai.SystemMessage{Sections: []ai.SystemSection{{Name: "rules", Text: "old"}, {Name: "extra", Text: "drop"}}}})
	appendMessage(t, m, ai.User("old"))
	id := appendMessage(t, m, ai.User("keep"))
	appendMessage(t, m, ai.SystemMessage{Sections: []ai.SystemSection{{Name: "rules", Text: "new"}, {Name: "extra", Remove: true}}})
	if _, err := m.AppendCompaction("summary", id, 10); err != nil {
		t.Fatal(err)
	}
	msgs := m.BuildSessionContext()
	if ai.GetSystemMessageText(ai.GetCurrentSystemMessage(msgs)) != "new" || len(msgs[0].(ai.SystemMessage).Sections) != 2 {
		t.Fatal(msgs)
	}
	a := agent.New(agent.Options{InitialState: agent.Context{Messages: msgs}})
	if err := a.Reset(); err != nil {
		t.Fatal(err)
	}
	if got := a.State().Messages; len(got) != 1 || compaction.EstimateContextTokens(got) != 1 || ai.GetSystemMessageText(got[0].(ai.SystemMessage)) != "new" {
		t.Fatal(got)
	}
}

func appendMessage(t *testing.T, m *agent.SessionManager, msg ai.Message) string {
	t.Helper()
	id, err := m.AppendMessage(msg)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSessionBranches(t *testing.T) {
	var m agent.SessionManager
	root := appendMessage(t, &m, ai.User("root"))
	left := appendMessage(t, &m, ai.User("left"))
	if err := m.Branch(root); err != nil {
		t.Fatal(err)
	}
	right := appendMessage(t, &m, ai.User("right"))
	if err := m.Branch("unknown"); err == nil || m.LeafID() != right {
		t.Fatal("invalid branch changed leaf")
	}
	if e, ok := m.Entry(right); !ok || e.ParentID != root {
		t.Fatal(e)
	}
	if p := m.GetBranch(""); len(p) != 2 || p[0].ID != root || p[1].ID != right {
		t.Fatal(p)
	}
	if p := m.GetBranch(left); len(p) != 2 || p[1].ID != left {
		t.Fatal(p)
	}
	if children := m.Children(root); len(children) != 2 || children[0].ID != left || children[1].ID != right {
		t.Fatal(children)
	}
	if err := m.ResetLeaf(); err != nil {
		t.Fatal(err)
	}
	if m.LeafID() != "" || len(m.BuildSessionContext()) != 0 {
		t.Fatal("expected empty root")
	}
	another := appendMessage(t, &m, ai.User("another"))
	roots := m.Tree()
	if len(roots) != 2 || roots[1].Entry.ID != another || len(roots[0].Children) != 2 || len(m.Entries()) != 4 {
		t.Fatal(roots)
	}
	roots[0].Children = nil
	if len(m.Tree()[0].Children) != 2 {
		t.Fatal("tree aliases manager")
	}
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: agent.New(agent.Options{}), SessionManager: &m})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !errors.Is(m.Branch(root), agent.ErrBusy) || !errors.Is(m.ResetLeaf(), agent.ErrBusy) {
		t.Fatal("modified attached history")
	}
}

func TestBranchLocalCompaction(t *testing.T) {
	var m agent.SessionManager
	root := appendMessage(t, &m, ai.User("root"))
	a := appendMessage(t, &m, ai.User("a"))
	summary, err := m.AppendCompaction("left", a, 40)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Branch(root); err != nil {
		t.Fatal(err)
	}
	b := appendMessage(t, &m, ai.User("b"))
	if _, err := m.AppendCompaction("wrong", a, 0); err == nil {
		t.Fatal("accepted sibling retention point")
	}
	if active := m.BuildSessionContext(); len(active) != 2 || active[0].(ai.UserMessage).Content[0].(ai.TextContent).Text != "root" {
		t.Fatal(active)
	}
	if _, err := m.AppendCompaction("right", b, 30); err != nil {
		t.Fatal(err)
	}
	if err := m.Branch(summary); err != nil {
		t.Fatal(err)
	}
	active := m.BuildSessionContext()
	if len(active) != 2 || active[0].(ai.UserMessage).Content[0].(ai.TextContent).Text != "Summary of earlier conversation:\nleft" || active[1].(ai.UserMessage).Content[0].(ai.TextContent).Text != "a" {
		t.Fatal(active)
	}
	if err := m.Branch(a); err != nil {
		t.Fatal(err)
	}
	if m.BuildSessionContext()[0].(ai.UserMessage).Content[0].(ai.TextContent).Text != "root" {
		t.Fatal("summary leaked backward")
	}
}

func TestCompactionRetainsSystemInstructions(t *testing.T) {
	var m agent.SessionManager
	appendMessage(t, &m, ai.SystemMessage{Text: "base"})
	appendMessage(t, &m, ai.User("old"))
	appendMessage(t, &m, agent.ToolStateChanges{
		SystemMessage: ai.SystemMessage{Text: "extra"}, ToolsAdded: []ai.Tool{lookup().Tool},
	})
	first := appendMessage(t, &m, ai.User("middle"))
	appendMessage(t, &m, ai.SystemMessage{Text: "recent"})
	last := appendMessage(t, &m, ai.User("latest"))
	if _, err := m.AppendCompaction("checkpoint", first, 100); err != nil {
		t.Fatal(err)
	}
	p := m.BuildSessionProjection()
	if len(p.Entries[0].Messages) != 2 || len(p.Messages) != 5 ||
		p.Messages[0].(ai.SystemMessage).Text != "base\n\nextra" || p.Messages[3].(ai.SystemMessage).Text != "recent" {
		t.Fatal("wrong system snapshot or duplicated retained text", p.Messages)
	}
	if _, err := m.AppendCompaction("unchanged", first, 50); err == nil {
		t.Fatal("accepted a cut after only synthetic messages")
	}
	calls := 0
	a := agent.New(agent.Options{InitialState: agent.Context{SystemPrompt: "host"}, LoopConfig: agent.LoopConfig{
		Stream: func(_ context.Context, _ ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			calls++
			if calls == 1 {
				prompt := in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text
				if !strings.Contains(prompt, "checkpoint") || !strings.Contains(prompt, "middle") || strings.Contains(prompt, "recent") {
					t.Fatal(prompt)
				}
				return reply(ai.Stop, ai.TextContent{Text: "updated"})
			}
			if in.SystemPrompt != "host" || len(in.Tools) != 0 || len(in.Messages) != 3 ||
				in.Messages[0].(ai.SystemMessage).Text != "base\n\nextra\n\nrecent" {
				t.Fatal(in)
			}
			return reply(ai.Stop)
		},
	}})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, SessionManager: &m, Compaction: &compaction.Settings{KeepRecentTokens: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if ok, err := s.Compact(context.Background()); err != nil || !ok {
		t.Fatal(err)
	}
	if entry, _ := m.Entry(m.LeafID()); entry.FirstKeptEntryID != last {
		t.Fatal(entry)
	}
	if err := s.Continue(context.Background()); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
}

func TestSessionProjection(t *testing.T) {
	var m agent.SessionManager
	root := appendMessage(t, &m, ai.User("original"))
	answer := appendMessage(t, &m, ai.AssistantMessage{Model: "m", Content: []ai.Content{ai.TextContent{Text: "answer"}}})
	hidden, err := m.AppendContextEdit(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := m.BuildSessionProjection()
	if len(p.Entries) != 3 || len(p.Entries[0].Messages) != 0 || len(p.Messages) != 1 || p.Messages[0].Role() != "assistant" {
		t.Fatal(p)
	}
	replacement := []ai.Content{ai.TextContent{Text: "edited"}}
	if _, err := m.AppendContextEdit(root, replacement); err != nil {
		t.Fatal(err)
	}
	replacement[0] = ai.TextContent{Text: "changed"}
	if _, err := m.AppendContextEdit(answer, []ai.Content{}); err != nil {
		t.Fatal(err)
	}
	p = m.BuildSessionProjection()
	if len(p.Messages) != 2 || p.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text != "edited" ||
		len(p.Messages[1].(ai.AssistantMessage).Content) != 0 || p.Messages[1].(ai.AssistantMessage).Model != "m" {
		t.Fatal(p)
	}
	if p.Entries[0].SourceEntry.Message.(ai.UserMessage).Content[0].(ai.TextContent).Text != "original" {
		t.Fatal("history changed")
	}
	if err := m.Branch(hidden); err != nil || len(m.BuildSessionContext()) != 1 {
		t.Fatal(err)
	}
	if err := m.Branch(root); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendContextEdit(answer, nil); err == nil {
		t.Fatal("edited another branch")
	}
	if got := m.BuildSessionContext()[0].(ai.UserMessage).Content[0].(ai.TextContent).Text; got != "original" {
		t.Fatal(got)
	}
}

func TestBranchSummaryAndRetainedEdits(t *testing.T) {
	var m agent.SessionManager
	root := appendMessage(t, &m, ai.User("root"))
	old := appendMessage(t, &m, ai.User("old"))
	branch, err := m.BranchWithSummary(root, "progress")
	if err != nil {
		t.Fatal(err)
	}
	e, _ := m.Entry(branch)
	if e.ParentID != root || e.FromID != old {
		t.Fatal(e)
	}
	kept := appendMessage(t, &m, ai.User("before"))
	if _, err := m.AppendContextEdit(kept, []ai.Content{ai.TextContent{Text: "after"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendCompaction("summary", branch, 40); err != nil {
		t.Fatal(err)
	}
	p := m.BuildSessionProjection()
	if len(p.Messages) != 3 || p.Entries[0].SourceEntry.Type != agent.SessionCompaction {
		t.Fatal(p)
	}
	for i, part := range []string{"summary", "progress", "after"} {
		if !strings.Contains(p.Messages[i].(ai.UserMessage).Content[0].(ai.TextContent).Text, part) {
			t.Fatal(p)
		}
	}
	if _, err := m.AppendCompaction("updated", kept, 15); err != nil {
		t.Fatal(err)
	}
	if messages := m.BuildSessionContext(); len(messages) != 2 || messages[1].(ai.UserMessage).Content[0].(ai.TextContent).Text != "after" {
		t.Fatal(messages)
	}
}

func TestContextEditProtectsToolPairs(t *testing.T) {
	var m agent.SessionManager
	system := appendMessage(t, &m, ai.SystemMessage{Text: "rules"})
	call := appendMessage(t, &m, ai.AssistantMessage{Content: []ai.Content{invoke("id")}})
	result := appendMessage(t, &m, ai.ToolResultMessage{ToolCallID: "id"})
	for _, id := range []string{"missing", system, call, result} {
		if _, err := m.AppendContextEdit(id, nil); err == nil {
			t.Fatalf("omitted %s", id)
		}
	}
	if _, err := m.AppendContextEdit(result, []ai.Content{ai.TextContent{Text: "redacted"}}); err != nil {
		t.Fatal(err)
	}
	if got := m.BuildSessionContext()[2].(ai.ToolResultMessage); got.ToolCallID != "id" || len(got.Content) != 1 {
		t.Fatal(got)
	}
}

func TestContextEditInvalidatesUsage(t *testing.T) {
	var m agent.SessionManager
	first := appendMessage(t, &m, ai.User("old"))
	appendMessage(t, &m, ai.AssistantMessage{StopReason: ai.Stop, Usage: ai.Usage{TotalTokens: 99}})
	if _, err := m.AppendContextEdit(first, []ai.Content{ai.TextContent{Text: "new"}}); err != nil {
		t.Fatal(err)
	}
	a := agent.New(agent.Options{LoopConfig: agent.LoopConfig{
		Model: ai.Model{ContextWindow: 100},
		Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			return reply(ai.Stop)
		},
	}})
	session, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, SessionManager: &m,
		Compaction: &compaction.Settings{Enabled: true, ReserveTokens: 20, KeepRecentTokens: 1},
		Summarize:  func(context.Context, []ai.Message) (string, error) { t.Fatal("used stale total"); return "", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Prompt(context.Background(), "next"); err != nil {
		t.Fatal(err)
	}
}
