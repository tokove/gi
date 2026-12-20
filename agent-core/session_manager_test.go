package agent_test

import (
	"errors"
	"testing"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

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
