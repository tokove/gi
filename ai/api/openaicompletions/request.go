// Package openaicompletions implements streaming OpenAI-compatible Chat Completions.
package openaicompletions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/tokove/gi/ai"
)

// API returns a protocol binding for a trusted service root, including its
// version path if required. The binding is safe for concurrent requests.
func API(baseURL string) ai.StreamFunc {
	endpoint := strings.TrimRight(baseURL, "/") + "/chat/completions"
	return func(ctx context.Context, model ai.Model, input ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
			s := responseStream{yield: yield, msg: ai.AssistantMessage{
				Model: model.ID, Provider: model.Provider, API: model.API,
			}}
			err := s.request(ctx, endpoint, model, input, opts)
			if err != nil && !errors.Is(err, errStopped) {
				if ctx.Err() != nil {
					err = ctx.Err()
				}
				if s.active != "" {
					s.flushText()
				}
				// Incomplete calls must never be offered for execution.
				s.msg.Content = slices.DeleteFunc(s.msg.Content, func(block ai.Content) bool {
					_, isCall := block.(ai.ToolCall)
					return isCall
				})
				yield(ai.ErrorEvent(s.msg, err))
			}
		})
	}
}

func (s *responseStream) request(ctx context.Context, endpoint string, model ai.Model, input ai.Context, opts ai.SimpleStreamOptions) error {
	body, err := encode(model, input, opts)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	if opts.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+opts.APIKey)
	}
	client := opts.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		// Error bodies can contain prompt data and authentication details.
		return fmt.Errorf("chat completions: HTTP %d", res.StatusCode)
	}
	if !s.yield(ai.AssistantMessageEvent{Type: ai.EventStart, Message: s.msg, Partial: s.msg}) {
		return errStopped
	}
	return s.read(res.Body)
}

func encode(model ai.Model, input ai.Context, opts ai.SimpleStreamOptions) ([]byte, error) {
	messages := make([]map[string]any, 0, len(input.Messages)+1)
	if input.SystemPrompt != "" {
		messages = append(messages, map[string]any{"role": "system", "content": input.SystemPrompt})
	}
	for i, m := range input.Messages {
		msg, err := encodeMessage(m, model)
		if err != nil {
			return nil, fmt.Errorf("message %d: %w", i, err)
		}
		messages = append(messages, msg)
	}
	body := map[string]any{
		"model": model.ID, "messages": messages, "stream": true,
		"stream_options": map[string]bool{"include_usage": true},
	}
	if opts.Temperature != nil {
		body["temperature"] = *opts.Temperature
	}
	if opts.MaxTokens > 0 {
		body["max_tokens"] = opts.MaxTokens
	}
	if opts.Thinking != nil {
		mode := "disabled"
		if *opts.Thinking {
			mode = "enabled"
		}
		body["thinking"] = map[string]string{"type": mode}
	}
	if len(input.Tools) > 0 {
		tools := make([]map[string]any, 0, len(input.Tools))
		for _, t := range input.Tools {
			if t.Name == "" || !jsonObject(t.Parameters) {
				return nil, fmt.Errorf("invalid schema or name for tool %q", t.Name)
			}
			fn := map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Parameters}
			tools = append(tools, map[string]any{"type": "function", "function": fn})
		}
		body["tools"] = tools
	}
	return json.Marshal(body)
}

func jsonObject(b []byte) bool {
	b = bytes.TrimSpace(b)
	return len(b) > 0 && b[0] == '{' && json.Valid(b)
}

func encodeMessage(m ai.Message, model ai.Model) (map[string]any, error) {
	switch msg := m.(type) {
	case ai.SystemMessage:
		return map[string]any{"role": "system", "content": msg.Text}, nil
	case ai.UserMessage:
		if len(msg.Content) == 1 {
			if text, ok := msg.Content[0].(ai.TextContent); ok {
				return map[string]any{"role": "user", "content": text.Text}, nil
			}
		}
		var parts []map[string]any
		for _, block := range msg.Content {
			switch v := block.(type) {
			case ai.TextContent:
				parts = append(parts, map[string]any{"type": "text", "text": v.Text})
			case ai.ImageContent:
				if !slices.Contains(model.Input, "image") {
					return nil, errors.New("model does not accept images")
				}
				image := map[string]string{"url": "data:" + v.MIMEType + ";base64," + v.Data}
				parts = append(parts, map[string]any{"type": "image_url", "image_url": image})
			default:
				return nil, fmt.Errorf("unsupported user content %T", block)
			}
		}
		return map[string]any{"role": "user", "content": parts}, nil
	case ai.AssistantMessage:
		out := map[string]any{"role": "assistant", "content": msg.Text()}
		var calls []map[string]any
		var reasoning strings.Builder
		for _, block := range msg.Content {
			switch v := block.(type) {
			case ai.TextContent:
			case ai.ThinkingContent:
				if msg.Provider == model.Provider && msg.Model == model.ID {
					reasoning.WriteString(v.Thinking)
				}
			case ai.ToolCall:
				if v.Name == "" || v.ID == "" || !jsonObject(v.Arguments) {
					return nil, errors.New("invalid tool call")
				}
				fn := map[string]string{"name": v.Name, "arguments": string(v.Arguments)}
				calls = append(calls, map[string]any{"id": v.ID, "type": "function", "function": fn})
			default:
				return nil, fmt.Errorf("unsupported assistant content %T", block)
			}
		}
		if len(calls) > 0 {
			out["tool_calls"] = calls
		}
		if reasoning.Len() > 0 {
			out["reasoning_content"] = reasoning.String()
		}
		return out, nil
	case ai.ToolResultMessage:
		if msg.ToolCallID == "" {
			return nil, errors.New("missing tool call ID")
		}
		var text strings.Builder
		for _, block := range msg.Content {
			t, ok := block.(ai.TextContent)
			if !ok {
				return nil, fmt.Errorf("unsupported tool result %T", block)
			}
			text.WriteString(t.Text)
		}
		return map[string]any{"role": "tool", "tool_call_id": msg.ToolCallID, "content": text.String()}, nil
	default:
		return nil, fmt.Errorf("unsupported message %T", m)
	}
}
