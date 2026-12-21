package agent_test

import (
	"context"
	"testing"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

func TestReconcilePendingToolDeclarations(t *testing.T) {
	stale := agent.ToolStateChanges{SystemMessage: ai.SystemMessage{Text: "keep"}, ToolsAdded: []ai.Tool{{Name: "stale"}}}
	cfg := agent.LoopConfig{Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		return reply(ai.Stop)
	}}
	pending := []ai.Message{stale, stale, ai.User("go")}
	msgs, err := agent.RunAgentLoop(context.Background(), pending, agent.Context{Tools: []agent.Tool{lookup()}}, cfg, nil)
	if err != nil || len(msgs) != 4 {
		t.Fatal(msgs, err)
	}
	change := msgs[1].(agent.ToolStateChanges)
	if change.Text != "keep" || len(change.ToolsAdded) != 1 || change.ToolsAdded[0].Name != "lookup" ||
		len(change.ToolsRemoved) != 1 || change.ToolsRemoved[0] != "stale" || pending[1].(agent.ToolStateChanges).ToolsAdded[0].Name != "stale" {
		t.Fatal(change)
	}
	msgs, err = agent.RunAgentLoop(context.Background(), pending[1:], agent.Context{}, cfg, nil)
	if err != nil || len(msgs) != 3 || msgs[0].(ai.SystemMessage).Text != "keep" {
		t.Fatal(msgs, err)
	}
}

func TestToolChangesBetweenTurns(t *testing.T) {
	tool := lookup()
	tool.Execute = func(context.Context, string, map[string]any, func(agent.ToolResult)) (agent.ToolResult, error) {
		t.Error("removed tool ran")
		return agent.ToolResult{}, nil
	}
	requests := 0
	cfg := agent.LoopConfig{
		PrepareNextTurn: func(_ context.Context, turn agent.TurnContext) (agent.TurnUpdate, error) {
			update := agent.TurnUpdate{Context: &turn.Context}
			if requests == 1 {
				turn.Context.Tools[0].Description = "updated"
				update.Messages = []ai.Message{ai.SystemMessage{Text: "instruction"}}
			} else {
				turn.Context.Tools = nil
			}
			return update, nil
		},
		FinishTurn: func(_ context.Context, turn agent.TurnContext) (agent.TurnDecision, error) {
			if requests == 3 {
				if len(turn.ToolResults) != 1 || !turn.ToolResults[0].IsError {
					t.Fatal(turn.ToolResults)
				}
				return agent.EndTurn, nil
			}
			return agent.ContinueTurn, nil
		},
		Stream: func(_ context.Context, _ ai.Model, in ai.Context, _ ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			requests++
			for _, msg := range in.Messages {
				if _, ok := msg.(agent.ToolStateChanges); ok {
					t.Fatal("agent metadata leaked")
				}
			}
			switch requests {
			case 1:
				if len(in.Tools) != 1 || len(in.Messages) != 1 {
					t.Fatal(in)
				}
			case 2:
				if len(in.Tools) != 1 || in.Tools[0].Description != "updated" || in.Messages[2].(ai.SystemMessage).Text != "instruction" {
					t.Fatal(in)
				}
			case 3:
				if len(in.Tools) != 0 {
					t.Fatal(in.Tools)
				}
				return reply(ai.ToolUse, invoke("removed"))
			default:
				t.Fatal("unexpected extra request")
			}
			return reply(ai.Stop)
		},
	}
	var changes []agent.ToolStateChanges
	input := agent.Context{Tools: []agent.Tool{tool}}
	_, err := agent.RunAgentLoop(context.Background(), []ai.Message{ai.User("go")}, input, cfg, func(e agent.Event) {
		if c, ok := e.Message.(agent.ToolStateChanges); ok && e.Type == agent.MessageEnd {
			changes = append(changes, c)
		}
	})
	if err != nil || len(changes) != 3 || input.Tools[0].Description != "" {
		t.Fatal(changes, err)
	}
	if len(changes[0].ToolsAdded) != 1 || len(changes[0].ToolsRemoved) != 0 ||
		changes[1].ToolsAdded[0].Description != "updated" || changes[1].ToolsRemoved[0] != "lookup" || changes[1].Text != "instruction" ||
		len(changes[2].ToolsAdded) != 0 || changes[2].ToolsRemoved[0] != "lookup" {
		t.Fatal(changes)
	}
}

func TestToolDeclarationsAcrossPrompts(t *testing.T) {
	a := agent.New(agent.Options{InitialState: agent.Context{Tools: []agent.Tool{lookup()}}, LoopConfig: agent.LoopConfig{
		Stream: func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
			return reply(ai.Stop)
		},
	}})
	ctx := context.Background()
	if err := a.Prompt(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	same := lookup()
	same.Parameters = append([]byte(" "), same.Parameters...)
	if err := a.SetTools([]agent.Tool{same}); err != nil {
		t.Fatal(err)
	}
	if err := a.Prompt(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetTools(nil); err != nil {
		t.Fatal(err)
	}
	if err := a.Prompt(ctx, "third"); err != nil {
		t.Fatal(err)
	}
	messages := a.State().Messages
	if len(messages) != 8 || messages[5].(agent.ToolStateChanges).ToolsRemoved[0] != "lookup" {
		t.Fatal(messages)
	}
}
