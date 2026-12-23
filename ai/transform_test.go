package ai_test

import (
	"testing"

	"github.com/tokove/gi/ai"
)

func TestSystemSections(t *testing.T) {
	initial := ai.SystemMessage{Text: "base", Sections: []ai.SystemSection{{Name: "z", Text: "old"}, {Name: "a", Text: "keep"}}}
	patch := ai.SystemMessage{Sections: []ai.SystemSection{{Name: "z", Text: "new"}}}
	in := ai.Context{Messages: []ai.Message{initial, ai.User("hi"), patch}}
	folded := ai.ResolveTranscript(in, false)
	if folded.SystemPrompt != "base\n\nnew\n\nkeep" || len(folded.Messages) != 1 {
		t.Fatal(folded)
	}
	mid := ai.ResolveTranscript(in, true)
	if mid.Messages[0].(ai.SystemMessage).Text != "base\n\nold\n\nkeep" || mid.Messages[2].(ai.SystemMessage).Text != "Updated system prompt section \"z\":\n\nnew" {
		t.Fatal(mid)
	}
	in.Messages = append(in.Messages, ai.SystemMessage{Sections: []ai.SystemSection{{Name: "z", Remove: true}}}, patch)
	if got := ai.ResolveTranscript(in, false).SystemPrompt; got != "base\n\nkeep\n\nnew" || initial.Sections[0].Text != "old" {
		t.Fatal(got)
	}
}

func TestTransformMessages(t *testing.T) {
	from := ai.AssistantMessage{Model: "one", API: "api", Provider: "p", Content: []ai.Content{
		ai.ThinkingContent{ThinkingSignature: "secret"}, ai.TextContent{Text: "answer", TextSignature: "signature"},
		ai.ToolCall{ID: "a", ThoughtSignature: "secret"}, ai.ToolCall{ID: "b"},
	}}
	input := []ai.Message{
		from,
		ai.SystemMessage{Text: "next"},
		ai.ToolResultMessage{ToolCallID: "b"},
		ai.UserMessage{Content: []ai.Content{ai.ImageContent{}, ai.ImageContent{}}},
		ai.AssistantMessage{StopReason: ai.StopReasonAborted},
	}
	out := ai.TransformMessages(input, ai.Model{ID: "two"}, func(id string) string { return "_" + id })
	if len(out) != 5 {
		t.Fatal(out)
	}
	blocks := out[0].(ai.AssistantMessage).Content
	if len(blocks) != 3 || blocks[0].(ai.TextContent).TextSignature != "" || blocks[1].(ai.ToolCall).ThoughtSignature != "" {
		t.Fatal(blocks)
	}
	result := out[1].(ai.ToolResultMessage)
	missing := out[2].(ai.ToolResultMessage)
	if result.ToolCallID != "_b" || missing.ToolCallID != "_a" || !missing.IsError {
		t.Fatal(result, missing)
	}
	if out[3].Role() != "system" || len(out[4].(ai.UserMessage).Content) != 1 {
		t.Fatal(out)
	}
	same := ai.TransformMessages(input, ai.Model{ID: "one", API: "api", Provider: "p"}, nil)
	if same[0].(ai.AssistantMessage).Content[0].(ai.ThinkingContent).ThinkingSignature != "secret" || from.Content[2].(ai.ToolCall).ID != "a" {
		t.Fatal("modified history")
	}
}
func TestCostTier(t *testing.T) {
	m := ai.Model{CostTiers: []ai.CostTier{{InputTokensAbove: 100, ModelCost: ai.ModelCost{Output: 2}}}}
	if ai.CalculateCost(m, ai.Usage{Input: 95, CacheRead: 6, Output: 1000000}).Total != 2 {
		t.Fatal("wrong rate")
	}
}
