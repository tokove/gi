package wire

import (
	"github.com/tokove/gi/ai"
	"testing"
)

func TestRequestBudget(t *testing.T) {
	for _, tc := range []struct{ window, input, request, want int }{
		{100000, 40000, 0, 54000}, // proportional margin
		{100000, 60000, 0, 32768}, // fixed margin, capped output
		{8192, 1000, 8192, 3096},
		{8192, 8000, 0, 1},
		{8192, 1000, 35, 35},
		{0, 1000, 0, 64000},
	} {
		m := ai.Model{ContextWindow: tc.window, MaxTokens: 64000}
		in := ai.Context{Messages: []ai.Message{ai.AssistantMessage{StopReason: ai.StopReasonStop, Usage: ai.Usage{TotalTokens: tc.input}}}}
		got := BaseOptions(m, in, ai.SimpleStreamOptions{StreamOptions: ai.StreamOptions{MaxTokens: tc.request}})
		if got.MaxTokens != tc.want {
			t.Errorf("%+v got %d", tc, got.MaxTokens)
		}
	}
}

func TestRequestEstimate(t *testing.T) {
	in := ai.Context{SystemPrompt: "abcd", Messages: []ai.Message{
		ai.UserMessage{Timestamp: 20, Content: []ai.Content{ai.TextContent{Text: "😀😀"}}},
		ai.AssistantMessage{Timestamp: 10, Usage: ai.Usage{TotalTokens: 900}},
	}}
	if n := estimateContextTokens(in); n != 4 {
		t.Fatal(n)
	}
	in.Tools = []ai.Tool{{Name: "echo", Parameters: []byte("{}")}}
	if n := estimateContextTokens(in); n <= 4 {
		t.Fatal(n)
	}
	in.Messages = append(in.Messages, ai.AssistantMessage{Timestamp: 21, Usage: ai.Usage{Input: 20, CacheRead: 10}},
		ai.AssistantMessage{StopReason: ai.StopReasonError, Timestamp: 22, Usage: ai.Usage{TotalTokens: 800}},
		ai.ToolResultMessage{Content: []ai.Content{ai.ImageContent{}}})
	if n := estimateContextTokens(in); n != 30+1372 {
		t.Fatal(n)
	}
}
