package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

func TestRunToolCall(t *testing.T) {
	var order []string
	var late func(agent.ToolResult)
	call := invoke("call")
	original := `{"legacy":"test","number":9007199254740993}`
	call.Arguments = []byte(original)
	tool := lookup()
	tool.PrepareArguments = func(args map[string]any) (map[string]any, error) {
		order = append(order, "prepare")
		if args["number"] != json.Number("9007199254740993") {
			t.Fatal(args)
		}
		args["key"] = args["legacy"]
		delete(args, "legacy")
		return args, nil
	}
	tool.Execute = func(_ context.Context, id string, args map[string]any, update func(agent.ToolResult)) (agent.ToolResult, error) {
		order = append(order, "execute")
		if id != "call" || args["key"] != "test" {
			t.Error(id, args)
		}
		late = update
		update(agent.ToolResult{Details: "partial"})
		return agent.ToolResult{StructuredContent: "raw", Usage: &ai.Usage{TotalTokens: 19}}, nil
	}
	opts := agent.RunToolCallOptions{
		Tools:            []agent.Tool{tool},
		Context:          agent.Context{Messages: []ai.Message{ai.User("start")}},
		AssistantMessage: ai.AssistantMessage{Model: "original"},
		BeforeToolCall: func(_ context.Context, c agent.ToolCallContext) (agent.BeforeToolCallResult, error) {
			order = append(order, "before")
			if c.Args["key"] != "test" || string(c.ToolCall.Arguments) != original || c.AssistantMessage.Model != "original" || len(c.Context.Messages) != 1 {
				t.Fatal(c)
			}
			return agent.BeforeToolCallResult{}, nil
		},
		OnUpdate: func(partial agent.ToolResult) {
			order = append(order, "progress")
			if partial.Details != "partial" {
				t.Fatal(partial)
			}
		},
		AfterToolCall: func(_ context.Context, c agent.ToolCallContext, r agent.ToolResult) (agent.AfterToolCallResult, error) {
			order = append(order, "after")
			if r.StructuredContent != "raw" {
				t.Fatal(r)
			}
			return agent.AfterToolCallResult{StructuredContent: "final"}, nil
		},
	}
	outcome := agent.RunToolCall(context.Background(), call, opts)
	if outcome.Result.IsError || outcome.Result.StructuredContent != "final" || outcome.Result.Usage.TotalTokens != 19 || string(outcome.ToolCall.Arguments) != original {
		t.Fatal(outcome)
	}
	late(agent.ToolResult{})
	if !slices.Equal(order, []string{"prepare", "before", "execute", "progress", "after"}) {
		t.Fatal(order)
	}
}

func TestAfterToolCallPatch(t *testing.T) {
	tool := lookup()
	tool.Execute = func(context.Context, string, map[string]any, func(agent.ToolResult)) (agent.ToolResult, error) {
		return agent.ToolResult{Content: []ai.Content{ai.TextContent{Text: "old"}}, StructuredContent: "old", Details: "keep", Usage: &ai.Usage{Input: 9}, IsError: true, Terminate: true}, nil
	}
	off := false
	for _, patch := range []agent.AfterToolCallResult{{}, {Content: []ai.Content{}, IsError: &off, Terminate: &off}} {
		out := agent.RunToolCall(context.Background(), invoke("call"), agent.RunToolCallOptions{
			Tools: []agent.Tool{tool},
			AfterToolCall: func(context.Context, agent.ToolCallContext, agent.ToolResult) (agent.AfterToolCallResult, error) {
				return patch, nil
			},
		}).Result
		keep := patch.Content == nil
		if out.Details != "keep" || out.Usage == nil || out.Usage.Input != 9 || out.IsError != keep || out.Terminate != keep ||
			(len(out.Content) > 0) != keep || (out.StructuredContent != nil) != keep {
			t.Fatal(out)
		}
	}
}

func TestRejectedToolCalls(t *testing.T) {
	for _, stage := range []string{"canceled", "truncated", "malformed", "missing", "invalid", "prepare error", "prepare panic", "blocked", "hook panic"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tool := lookup()
			call := invoke("call")
			prepared, authorized := false, false
			tool.PrepareArguments = func(args map[string]any) (map[string]any, error) {
				prepared = true
				switch stage {
				case "prepare error":
					return nil, errors.New("secret")
				case "prepare panic":
					panic("secret")
				case "invalid":
					return map[string]any{}, nil
				}
				return args, nil
			}
			tool.Execute = func(context.Context, string, map[string]any, func(agent.ToolResult)) (agent.ToolResult, error) {
				t.Fatal("executed rejected call")
				return agent.ToolResult{}, nil
			}
			opts := agent.RunToolCallOptions{
				Tools:            []agent.Tool{tool},
				MissingToolError: func(call ai.ToolCall) string { return "disabled" },
				BeforeToolCall: func(context.Context, agent.ToolCallContext) (agent.BeforeToolCallResult, error) {
					authorized = true
					if stage == "hook panic" {
						panic("secret")
					}
					return agent.BeforeToolCallResult{Block: true, Terminate: true}, nil
				},
			}
			switch stage {
			case "canceled":
				cancel()
			case "truncated":
				opts.AssistantMessage.StopReason = ai.StopReasonLength
			case "malformed":
				call.ArgumentsError = "secret"
			case "missing":
				opts.Tools = nil
			}
			out := agent.RunToolCall(ctx, call, opts)
			if !out.Result.IsError || out.Duration != 0 {
				t.Fatal(out)
			}
			message := out.Result.Content[0].(ai.TextContent).Text
			if strings.Contains(message, "secret") || stage == "missing" && message != "disabled" {
				t.Fatal(message)
			}
			if authorized != (stage == "blocked" || stage == "hook panic") || out.Result.Terminate != (stage == "blocked") {
				t.Fatal(stage, out)
			}
			if prepared != (authorized || stage == "invalid" || strings.HasPrefix(stage, "prepare")) {
				t.Fatal(stage, prepared)
			}
		})
	}
}
