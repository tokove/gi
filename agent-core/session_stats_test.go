package agent_test

import (
	"context"
	"testing"
	"time"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/agent-core/compaction"
	"github.com/tokove/gi/ai"
)

func TestSessionStats(t *testing.T) {
	m := &agent.SessionManager{}
	u := ai.Usage{Input: 2, Output: 3, CacheRead: 4, CacheWrite: 1, TotalTokens: 111, Cost: ai.UsageCost{Total: 0.25}}
	id, err := m.AppendUsage("cache_warm", "provider", "model", u, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.AppendMessage(ai.AssistantMessage{Usage: u}); err != nil {
		t.Fatal(err)
	}
	if err := m.Branch(id); err != nil {
		t.Fatal(err)
	}
	tool := lookup()
	tool.Execute = func(context.Context, string, map[string]any, func(agent.ToolResult)) (agent.ToolResult, error) {
		return agent.ToolResult{Usage: &u, Terminate: true}, nil
	}
	a := agent.New(agent.Options{InitialState: agent.Context{Tools: []agent.Tool{tool}},
		LoopConfig: agent.LoopConfig{
			Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.EventStream {
				return reply(ai.StopReasonToolUse, invoke("call"))
			},
		}})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, SessionManager: m})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.GetContextUsage() != nil {
		t.Fatal("missing window")
	}
	var duration time.Duration
	a.Subscribe(func(e agent.Event) {
		if e.Type == agent.ToolExecutionEnd {
			duration = e.Duration
		}
		if e.Type == agent.TurnEnd && s.GetSessionStats().ToolResults != 1 {
			t.Error("missing result in listener")
		}
	})
	if err := s.Prompt(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	stats := s.GetSessionStats()
	if stats.TotalMessages != 5 || stats.ToolResults != 1 || stats.ToolCalls != 1 || stats.UserMessages != 1 || stats.AssistantMessages != 2 ||
		stats.Tokens.Total != 30 || stats.Tokens.CacheWrite != 3 || stats.Cost != 0.75 {
		t.Fatal(stats)
	}
	entries := m.Entries()
	msg := entries[len(entries)-1].Message.(ai.ToolResultMessage)
	if msg.Duration != duration || msg.Usage == nil || *msg.Usage != u {
		t.Fatal(msg)
	}
}

func TestContextUsageAfterCompaction(t *testing.T) {
	m := &agent.SessionManager{}
	if _, err := m.AppendMessage(ai.User("old")); err != nil {
		t.Fatal(err)
	}
	id, err := m.AppendMessage(ai.AssistantMessage{Usage: ai.Usage{Input: 50}, StopReason: ai.StopReasonStop})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.AppendCompaction("checkpoint", id, 51); err != nil {
		t.Fatal(err)
	}
	model := ai.Model{ContextWindow: 200}
	for _, test := range []struct {
		msg   ai.AssistantMessage
		known bool
	}{
		{ai.AssistantMessage{StopReason: ai.StopReasonError, Usage: ai.Usage{Input: 55}}, false},
		{ai.AssistantMessage{StopReason: ai.StopReasonStop}, false},
		{ai.AssistantMessage{StopReason: ai.StopReasonStop, Usage: ai.Usage{Input: 40}}, true},
	} {
		if _, err := m.AppendMessage(test.msg); err != nil {
			t.Fatal(err)
		}
		a := agent.New(agent.Options{LoopConfig: agent.LoopConfig{Model: model}})
		s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, SessionManager: m})
		if err != nil {
			t.Fatal(err)
		}
		got := s.GetContextUsage()
		if got == nil || got.ContextWindow != 200 || got.Known != test.known || got.Known && (got.Tokens != 40 || got.Percent != 20) {
			t.Fatal(got)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestContextUsageIncludesHostPrompt(t *testing.T) {
	a := agent.New(agent.Options{InitialState: agent.Context{SystemPrompt: "base", Messages: []ai.Message{ai.User("abcd")}},
		LoopConfig: agent.LoopConfig{Model: ai.Model{ContextWindow: 100}}})
	s, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a, Compaction: &compaction.Settings{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if u := s.GetSessionStats().ContextUsage; u == nil || !u.Known || u.Tokens != 2 || u.Percent != 2 {
		t.Fatal(u)
	}
}
