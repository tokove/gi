// Package openaicompletions implements streaming OpenAI-compatible Chat Completions.
package openaicompletions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

// HTTPError allows callers to distinguish a rate limit from an auth failure
// without exposing the service's response body.
type HTTPError = wire.HTTPError

// Options are protocol-specific settings for ai.StreamOptions.ProtocolOptions.
type Options struct {
	ReasoningEffort string
	// ToolChoice supports auto, none, or required. Set ToolName instead to
	// request a specific function from the current tool list.
	ToolChoice string
	ToolName   string
}

// Compat captures endpoint differences without looking up a vendor by name.
type Compat struct {
	PromptCache bool
	// ThinkingFormat "deepseek" uses an explicit thinking switch.
	// "zai" and "together" enable reasoning through provider-specific fields.
	// "openrouter" sends the effort in the reasoning object.
	// The zero value uses OpenAI's reasoning_effort field alone.
	ThinkingFormat         string
	DisableStreamUsage     bool
	UseMaxCompletionTokens bool
}

// API binds the standard Chat Completions protocol to a trusted service root.
func API(baseURL string) ai.ProviderStreams { return Compat{}.API(baseURL) }

// API binds the configured protocol. Returned functions are concurrency-safe.
func (compat Compat) API(baseURL string) ai.ProviderStreams {
	endpoint := strings.TrimRight(baseURL, "/") + "/chat/completions"
	raw := func(ctx context.Context, model ai.Model, input ai.Context, opts ai.StreamOptions) ai.AssistantMessageEventStream {
		return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
			s := responseStream{model: model, yield: yield, msg: ai.AssistantMessage{
				Model: model.ID, Provider: model.Provider, API: model.API,
			}}
			err := s.request(ctx, endpoint, model, input, opts, compat)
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
	simple := func(ctx context.Context, model ai.Model, input ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		resolved := opts.StreamOptions
		effort, _ := wire.Reasoning(model, opts)
		resolved.SamplingParams = ai.ResolveSamplingParams(model, wire.ThinkingLevel(opts), opts.SamplingParams)
		if effort == "" && model.Reasoning {
			effort = model.ThinkingLevelMap[ai.ThinkingOff]
		}
		switch opts.ToolChoice {
		case "", ai.ToolChoiceAuto, ai.ToolChoiceNone:
		default:
			return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
				msg := ai.AssistantMessage{Model: model.ID, Provider: model.Provider, API: model.API}
				yield(ai.ErrorEvent(msg, errors.New("chat completions: invalid portable tool choice")))
			})
		}
		resolved.ProtocolOptions = Options{ReasoningEffort: effort, ToolChoice: string(opts.ToolChoice)}
		return raw(ctx, model, input, resolved)
	}
	return ai.ProviderStreams{Stream: raw, StreamSimple: simple}
}

func (s *responseStream) request(ctx context.Context, endpoint string, model ai.Model, input ai.Context, opts ai.StreamOptions, compat Compat) error {
	body, err := encode(model, input, opts, compat)
	if err != nil {
		return err
	}
	response, err := wire.Post(ctx, model, endpoint, body, wire.Bearer(opts.APIKey), opts)
	if err != nil {
		return err
	}
	defer response.Close()
	if !s.yield(ai.AssistantMessageEvent{Type: ai.EventStart, Message: s.msg, Partial: s.msg}) {
		return errStopped
	}
	return s.read(response)
}

func encode(model ai.Model, input ai.Context, opts ai.StreamOptions, compat Compat) ([]byte, error) {
	input = ai.ResolveTranscript(input, model.SupportsMidConvoSystemMessages)
	messages := make([]map[string]any, 0, len(input.Messages)+1)
	if input.SystemPrompt != "" {
		messages = append(messages, map[string]any{"role": "system", "content": input.SystemPrompt})
	}
	for i, m := range ai.TransformMessages(input.Messages, model, nil) {
		msg, err := encodeMessage(m, model, compat)
		if err != nil {
			return nil, fmt.Errorf("message %d: %w", i, err)
		}
		messages = append(messages, msg)
	}
	body := map[string]any{
		"model": model.ID, "messages": messages, "stream": true,
	}
	if !compat.DisableStreamUsage {
		body["stream_options"] = map[string]bool{"include_usage": true}
	}
	if opts.CacheRetention != ai.CacheNone && opts.SessionID != "" && compat.PromptCache {
		body["prompt_cache_key"] = opts.SessionID
		if opts.CacheRetention == ai.CacheLong {
			body["prompt_cache_retention"] = "24h"
		}
	}
	if opts.Temperature != nil {
		body["temperature"] = *opts.Temperature
	}
	if opts.MaxTokens > 0 {
		key := "max_tokens"
		if compat.UseMaxCompletionTokens {
			key = "max_completion_tokens"
		}
		body[key] = opts.MaxTokens
	}
	var native Options
	if opts.ProtocolOptions != nil {
		var ok bool
		native, ok = opts.ProtocolOptions.(Options)
		if !ok {
			return nil, errors.New("chat completions: expected openaicompletions.Options")
		}
	}
	switch native.ToolChoice {
	case "":
		if native.ToolName != "" {
			found := slices.ContainsFunc(input.Tools, func(t ai.Tool) bool { return t.Name == native.ToolName })
			if !found {
				return nil, fmt.Errorf("chat completions: unknown tool %q", native.ToolName)
			}
			body["tool_choice"] = map[string]any{"type": "function", "function": map[string]string{"name": native.ToolName}}
		}
	case "auto", "none", "required":
		if native.ToolName != "" {
			return nil, errors.New("chat completions: choose a policy or a named tool")
		}
		if native.ToolChoice == "required" && len(input.Tools) == 0 {
			return nil, errors.New("chat completions: required tool choice needs tools")
		}
		body["tool_choice"] = native.ToolChoice
	default:
		return nil, errors.New("chat completions: invalid tool choice")
	}
	if model.Reasoning && compat.ThinkingFormat == "openrouter" {
		effort := native.ReasoningEffort
		if effort == "" {
			effort = "none"
		}
		body["reasoning"] = map[string]string{"effort": effort}
	} else if native.ReasoningEffort != "" && !model.DisableReasoningEffort {
		body["reasoning_effort"] = native.ReasoningEffort
	}
	enabled := native.ReasoningEffort != "" && native.ReasoningEffort != "none"
	switch {
	case model.Reasoning && compat.ThinkingFormat == "together":
		body["reasoning"] = map[string]bool{"enabled": enabled}
	case model.Reasoning && compat.ThinkingFormat == "zai":
		if enabled {
			body["thinking"] = map[string]any{"type": "enabled", "clear_thinking": false}
		} else {
			body["thinking"] = map[string]string{"type": "disabled"}
		}
	case model.Reasoning && compat.ThinkingFormat == "deepseek":
		mode := "enabled"
		if !enabled {
			mode = "disabled"
			delete(body, "reasoning_effort")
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
		if compat.ThinkingFormat == "zai" {
			body["tool_stream"] = true
		}
	}
	for k, v := range ai.ResolveSamplingParams(model, ai.ThinkingLevel(native.ReasoningEffort), opts.SamplingParams) {
		body[k] = v
	}
	return json.Marshal(body)
}

func jsonObject(b []byte) bool {
	b = bytes.TrimSpace(b)
	return len(b) > 0 && b[0] == '{' && json.Valid(b)
}

func encodeMessage(m ai.Message, model ai.Model, compat Compat) (map[string]any, error) {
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
				if compat.ThinkingFormat == "deepseek" && msg.Provider == model.Provider && msg.Model == model.ID {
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
