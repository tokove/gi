package compaction_test

import (
	"context"
	"errors"
	"slices"
	"strings"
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

func TestSummaryOutputBudget(t *testing.T) {
	model := ai.Model{ContextWindow: 1024, MaxTokens: 900}
	calls := 0
	stream := func(_ context.Context, got ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		calls++
		size := compaction.EstimateTokens(ai.User(in.SystemPrompt)) + compaction.EstimateContextTokens(in.Messages)
		if got.MaxTokens != model.MaxTokens || opts.MaxTokens <= 0 || size+opts.MaxTokens > model.ContextWindow {
			t.Errorf("input %d plus output %d, model limit %d", size, opts.MaxTokens, got.MaxTokens)
		}
		return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
			yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: ai.AssistantMessage{
				StopReason: ai.Stop, Content: []ai.Content{ai.TextContent{Text: "ok"}},
			}})
		})
	}
	msgs := []ai.Message{ai.User(strings.Repeat("x", 1200))}
	p := compaction.Preparation{Messages: msgs, TurnPrefix: msgs}
	if _, err := compaction.Compact(context.Background(), p, model, stream, ai.SimpleStreamOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := compaction.GenerateBranchSummary(context.Background(), msgs, compaction.Details{}, model, stream, ai.SimpleStreamOptions{}, compaction.BranchSummaryOptions{}); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatal(calls)
	}
}

func TestSummaryRejectsPromptWithoutOutputSpace(t *testing.T) {
	model := ai.Model{ContextWindow: 20}
	stream := func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		t.Fatal("sent a summary request larger than the window")
		return nil
	}
	msgs := []ai.Message{ai.User("last request")}
	_, err := compaction.GenerateBranchSummary(context.Background(), msgs, compaction.Details{}, model, stream, ai.SimpleStreamOptions{}, compaction.BranchSummaryOptions{})
	if !errors.Is(err, ai.ErrContextOverflow) {
		t.Fatal(err)
	}
}

func TestOversizedCheckpointFailureIsAtomic(t *testing.T) {
	calls := 0
	stream := func(_ context.Context, _ ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		calls++
		if opts.MaxTokens > 256 || len(in.Tools) != 0 {
			t.Fatal("unexpected summary options")
		}
		return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
			stop := ai.Stop
			if calls > 1 {
				stop = ai.Length
			}
			yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: ai.AssistantMessage{
				StopReason: stop, Content: []ai.Content{ai.TextContent{Text: "partial"}},
			}})
		})
	}
	input := []ai.Message{ai.User(strings.Repeat("large input ", 1000))}
	p := compaction.PrepareCompaction(input, len(input))
	result, err := compaction.Compact(context.Background(), p, ai.Model{ContextWindow: 1024}, stream, ai.SimpleStreamOptions{})
	if err == nil || result.Summary != "" || calls != 2 {
		t.Fatal(err, result, calls)
	}
}

func TestSummaryFailure(t *testing.T) {
	stream := func(ctx context.Context, m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		if len(in.Tools) != 0 || o.ToolChoice != ai.ToolChoiceNone || len(in.Messages) != 1 {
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

func TestSplitCheckpoint(t *testing.T) {
	messages := []ai.Message{
		ai.SystemMessage{Text: "secret system"},
		ai.UserMessage{Content: []ai.Content{ai.ImageContent{Data: "base64"}, ai.TextContent{Text: "old task"}}},
		ai.AssistantMessage{Content: []ai.Content{
			ai.ThinkingContent{Thinking: "secret thinking"},
			ai.TextContent{Text: "old answer"},
			ai.ToolCall{Name: "read", Arguments: []byte(`{"path":"z"}`)},
		}},
		ai.ToolResultMessage{Content: []ai.Content{ai.TextContent{Text: strings.Repeat("字", 2000) + "tail"}}},
		ai.User("current task"),
		ai.AssistantMessage{Content: []ai.Content{ai.ToolCall{Name: "edit", Arguments: []byte(`{"path":"a"}`)}}},
		ai.ToolResultMessage{Content: []ai.Content{ai.TextContent{Text: "edited"}}},
		ai.AssistantMessage{Content: []ai.Content{ai.TextContent{Text: "retained"}}},
	}
	cut := compaction.FindCutPoint(messages, 3)
	if cut != 7 {
		t.Fatal(cut)
	}
	p := compaction.PrepareCompaction(messages, cut)
	p.PreviousSummary = "checkpoint"
	p.PreviousDetails = compaction.Details{ReadFiles: []string{"a", "b"}, ModifiedFiles: []string{"c"}}
	p.CustomInstructions = "check deadlines"
	var prompts []string
	stream := func(_ context.Context, _ ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		if len(in.Messages) != 1 || len(in.Tools) != 0 || o.ToolChoice != ai.ToolChoiceNone || o.CacheRetention != ai.CacheNone || o.MaxTokens != 2048 || o.ProtocolOptions != nil || o.SessionID != "route" || o.Reasoning != ai.ThinkingLow {
			t.Fatal("unexpected summary options")
		}
		prompts = append(prompts, in.Messages[0].(ai.UserMessage).Content[0].(ai.TextContent).Text)
		return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
			yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: ai.AssistantMessage{
				Content: []ai.Content{ai.TextContent{Text: "summary"}}, StopReason: ai.Stop,
				Usage: ai.Usage{TotalTokens: 10, Reasoning: 1, Cost: ai.UsageCost{Total: 1}},
			}})
		})
	}
	opts := ai.SimpleStreamOptions{Reasoning: ai.ThinkingLow, StreamOptions: ai.StreamOptions{SessionID: "route", MaxTokens: 99, ProtocolOptions: "ignored"}}
	r, err := compaction.Compact(context.Background(), p, ai.Model{Reasoning: true, MaxTokens: 2048}, stream, opts)
	if err != nil || len(prompts) != 2 {
		t.Fatal(err, len(prompts))
	}
	for _, want := range []string{"old task", "old answer", "<previous-summary>\ncheckpoint", "read(", "4 more characters truncated", "## Next Steps", "check deadlines"} {
		if !strings.Contains(prompts[0], want) {
			t.Error("missing", want)
		}
	}
	for _, omit := range []string{"secret", "base64", "tail", "current task", "retained"} {
		if strings.Contains(prompts[0], omit) {
			t.Error("included", omit)
		}
	}
	if !strings.Contains(prompts[1], "current task") || !strings.Contains(prompts[1], "## Original Request") || strings.Contains(prompts[1], "old task") || strings.Contains(prompts[1], "[Assistant]: retained") {
		t.Fatal(prompts[1])
	}
	if r.Usage.TotalTokens != 20 || r.Usage.Reasoning != 2 || r.Usage.Cost.Total != 2 || !strings.Contains(r.Summary, "Turn Context") || !slices.Equal(r.Details.ReadFiles, []string{"b", "z"}) || !slices.Equal(r.Details.ModifiedFiles, []string{"a", "c"}) {
		t.Fatal(r)
	}
}

func TestRejectToolInSummary(t *testing.T) {
	stream := func(context.Context, ai.Model, ai.Context, ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
			yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: ai.AssistantMessage{
				Content: []ai.Content{ai.TextContent{Text: "ok"}, ai.ToolCall{Name: "unexpected"}}, StopReason: ai.Stop,
			}})
		})
	}
	if _, err := compaction.Summarize(context.Background(), []ai.Message{ai.User("old")}, ai.Model{}, stream, ai.SimpleStreamOptions{}); err == nil {
		t.Fatal("accepted tool call")
	}
}

func TestInvisiblePrefixSkipsRequest(t *testing.T) {
	p := compaction.Preparation{Messages: []ai.Message{ai.SystemMessage{Text: "active settings"}, ai.AssistantMessage{Content: []ai.Content{ai.ThinkingContent{Thinking: "private"}}}}}
	r, err := compaction.Compact(context.Background(), p, ai.Model{}, nil, ai.SimpleStreamOptions{})
	if err != nil || r.Summary != "" {
		t.Fatal(err, r)
	}
}
