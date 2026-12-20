// This example runs a real Chat Completions adapter against a scripted
// loopback server. It uses no API key and makes no external requests.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/api/openaicompletions"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := run(ctx, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, out io.Writer) error {
	server := httptest.NewServer(http.HandlerFunc(scriptedModel))
	defer server.Close()
	models := ai.NewModels()
	p := ai.Provider{
		ID:       "local",
		Models:   []ai.Model{{ID: "demo", API: "openai-completions"}},
		API:      openaicompletions.API(server.URL),
		Defaults: ai.StreamOptions{HTTPClient: server.Client()},
	}
	if err := models.SetProvider(p); err != nil {
		return err
	}
	model, err := models.GetModel("local", "demo")
	if err != nil {
		return err
	}

	tool := agent.Tool{
		Tool: ai.Tool{
			Name:        "stock",
			Description: "Look up available units by product code.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"}},"required":["code"]}`),
		},
		Execute: func(ctx context.Context, id string, args map[string]any, update func(agent.ToolResult)) (agent.ToolResult, error) {
			if args["code"] != "P1" {
				return agent.ToolResult{}, errors.New("unknown product")
			}
			return agent.ToolResult{Content: []ai.Content{ai.TextContent{Text: "12"}}}, ctx.Err()
		},
	}
	a := agent.New(agent.Options{
		InitialState: agent.Context{Tools: []agent.Tool{tool}},
		LoopConfig:   agent.LoopConfig{Model: model, Stream: models.StreamSimple},
	})
	unsubscribe := a.Subscribe(func(e agent.Event) {
		if e.Type == agent.ToolExecutionStart {
			fmt.Fprintln(out, "Calling", e.ToolCall.Name)
		}
		if e.Type == agent.MessageUpdate && e.AssistantMessageEvent.Type == ai.EventTextDelta {
			fmt.Fprint(out, e.AssistantMessageEvent.Delta)
		}
	})
	defer unsubscribe()
	session, err := agent.NewAgentSession(agent.AgentSessionConfig{Agent: a})
	if err != nil {
		return err
	}
	defer session.Close()
	if err := session.Prompt(ctx, "How many P1 units are in stock?"); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nRecorded %d messages (including tool declarations).\n", len(session.SessionManager().BuildSessionContext()))
	return nil
}

// scriptedModel checks that the second request contains the paired tool
// result. Any other transcript fails instead of triggering another tool call.
func scriptedModel(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Tools    []struct{ Function struct{ Name string } }
		Messages []struct {
			Role    string
			Content json.RawMessage
			ID      string                `json:"tool_call_id"`
			Calls   []struct{ ID string } `json:"tool_calls"`
		}
	}
	if r.URL.Path != "/chat/completions" || json.NewDecoder(r.Body).Decode(&request) != nil ||
		len(request.Tools) != 1 || request.Tools[0].Function.Name != "stock" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	m := request.Messages
	switch {
	case len(m) == 1 && m[0].Role == "user":
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function",`+
			`"function":{"name":"stock","arguments":"{\"code\":\"P1\"}"}}]},"finish_reason":"tool_calls"}]}`)
	case len(m) == 3 && m[1].Role == "assistant" && len(m[1].Calls) == 1 && m[1].Calls[0].ID == "call_1" &&
		m[2].Role == "tool" && m[2].ID == "call_1" && string(m[2].Content) == `"12"`:
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"12 units available."},"finish_reason":"stop"}]}`)
	default:
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	fmt.Fprint(w, "\ndata: [DONE]\n\n")
}
