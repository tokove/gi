package compaction_test

import (
	"context"
	"testing"

	"github.com/tokove/gi/agent-core/compaction"
	"github.com/tokove/gi/ai"
)

func TestThreshold(t *testing.T) {
	settings := compaction.DefaultSettings()
	if compaction.ShouldCompact(10, 0, settings) || compaction.ShouldCompact(100, settings.ReserveTokens+100, settings) {
		t.Fatal("early compaction")
	}
	if !compaction.ShouldCompact(101, settings.ReserveTokens+100, settings) {
		t.Fatal("missing compaction")
	}
	settings.Enabled = false
	if compaction.ShouldCompact(500, 10, settings) {
		t.Fatal("disabled compaction")
	}
}

func TestSummaryFailure(t *testing.T) {
	stream := func(ctx context.Context, m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		if len(in.Tools) != 0 || o.ToolChoice != ai.ToolChoiceNone || len(in.Messages) != 2 {
			t.Fatal("bad summary request")
		}
		return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
			yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: ai.AssistantMessage{
				StopReason: ai.Length, Content: []ai.Content{ai.TextContent{Text: "truncated"}},
			}})
		})
	}
	if _, err := compaction.Summarize(context.Background(), []ai.Message{ai.User("old")}, ai.Model{}, stream, ai.SimpleStreamOptions{}); err == nil {
		t.Fatal("accepted partial summary")
	}
}

func TestSystemUpdateInsideToolBatch(t *testing.T) {
	input := []ai.Message{
		ai.User("old"),
		ai.AssistantMessage{Content: []ai.Content{ai.ToolCall{ID: "id", Name: "lookup"}}},
		ai.SystemMessage{Text: "updated"},
		ai.ToolResultMessage{ToolCallID: "id", Content: []ai.Content{ai.TextContent{Text: "result"}}},
	}
	if got := compaction.FindCutPoint(input, 1); got != 1 {
		t.Fatal("split tool call", got)
	}
}

func TestEstimateContextTokensUsage(t *testing.T) {
	usage := ai.Usage{Input: 10, Output: 4, CacheRead: 3, CacheWrite: 2, Reasoning: 2}
	messages := []ai.Message{
		ai.User("old"),
		ai.AssistantMessage{StopReason: ai.Stop, Usage: usage},
		ai.AssistantMessage{StopReason: ai.Aborted, Usage: ai.Usage{TotalTokens: 800}},
		ai.AssistantMessage{StopReason: ai.Error, Usage: ai.Usage{TotalTokens: 900}},
		ai.User("next"),
	}
	if got := compaction.EstimateContextTokens(messages); got != 20 {
		t.Errorf("fallback usage plus trailing message = %d, want 20", got)
	}
	usage.TotalTokens = 23
	messages[1] = ai.AssistantMessage{StopReason: ai.Stop, Usage: usage}
	if got := compaction.EstimateContextTokens(messages); got != 24 {
		t.Errorf("reported total plus trailing message = %d, want 24", got)
	}
}

func TestEstimateRetainedMessages(t *testing.T) {
	messages := []ai.Message{
		ai.User("recap"),
		ai.AssistantMessage{StopReason: ai.Stop, Usage: ai.Usage{TotalTokens: 900}, Content: []ai.Content{ai.TextContent{Text: "kept"}}},
		ai.User("new"),
	}
	if got := compaction.EstimateProjectedContextTokens(messages, 2); got != 4 {
		t.Fatalf("summary and retained messages = %d, want 4", got)
	}
}
