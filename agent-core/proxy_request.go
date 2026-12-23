package agent

import (
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/tokove/gi/ai"
)

// Serialize only Pi's model-facing fields. In particular, tool details may
// contain private host objects and the provider key is never a proxy option.
func proxyRequest(model ai.Model, input ai.Context, opts ProxyStreamOptions) ([]byte, error) {
	messages := make([]map[string]any, 0, len(input.Messages)+1)
	if input.SystemPrompt != "" || len(input.Tools) > 0 {
		system := map[string]any{"role": "system", "content": input.SystemPrompt, "timestamp": 0}
		if len(input.Tools) > 0 {
			tools := make([]map[string]any, len(input.Tools))
			for i, t := range input.Tools {
				tools[i] = map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Parameters}
			}
			system["toolsAdded"] = tools
		}
		messages = append(messages, system)
	}
	for _, msg := range input.Messages {
		m := map[string]any{}
		var content []ai.Content
		switch v := msg.(type) {
		case ai.SystemMessage:
			m["content"], m["timestamp"] = v.Text, v.Timestamp
			if len(v.Sections) > 0 {
				// Pi replays object keys in declaration order. A Go map would sort them.
				sections := []byte{'{'}
				for i, s := range v.Sections {
					if i > 0 {
						sections = append(sections, ',')
					}
					key, _ := json.Marshal(s.Name)
					value := []byte("null")
					if !s.Remove {
						value, _ = json.Marshal(s.Text)
					}
					sections = append(sections, key...)
					sections = append(sections, ':')
					sections = append(sections, value...)
				}
				m["sections"] = json.RawMessage(append(sections, '}'))
			}
		case ai.UserMessage:
			content, m["timestamp"] = v.Content, v.Timestamp
		case ai.AssistantMessage:
			content, m["timestamp"] = v.Content, v.Timestamp
			m["provider"], m["model"], m["api"] = v.Provider, v.Model, v.API
			m["stopReason"] = v.StopReason
			u := v.Usage
			m["usage"] = map[string]any{"input": u.Input, "output": u.Output, "cacheRead": u.CacheRead, "cacheWrite": u.CacheWrite, "totalTokens": u.TotalTokens,
				"cost": map[string]any{"input": u.Cost.Input, "output": u.Cost.Output, "cacheRead": u.Cost.CacheRead, "cacheWrite": u.Cost.CacheWrite, "total": u.Cost.Total}}
			if v.ResponseID != "" {
				m["responseId"] = v.ResponseID
			}
			if v.ResponseModel != "" {
				m["responseModel"] = v.ResponseModel
			}
			if v.ProviderThinkingLevel != "" {
				m["providerThinkingLevel"] = v.ProviderThinkingLevel
			}
			if v.ThinkingLevel != "" {
				m["thinkingLevel"] = v.ThinkingLevel
			}
		case ai.ToolResultMessage:
			content, m["timestamp"] = v.Content, v.Timestamp
			m["toolCallId"], m["toolName"], m["isError"] = v.ToolCallID, v.ToolName, v.IsError
		default:
			return nil, errors.New("agent: unsupported proxy message")
		}
		m["role"] = msg.Role()
		if msg.Role() != "system" {
			blocks := make([]map[string]any, len(content))
			for i, block := range content {
				b := proxyContent(block)
				if b == nil {
					return nil, errors.New("agent: unsupported proxy content")
				}
				blocks[i] = b
			}
			m["content"] = blocks
		}
		messages = append(messages, m)
	}
	options := map[string]any{}
	if opts.SamplingOverrides != nil || opts.StreamOptions.SamplingParams != nil {
		params := make(ai.SamplingParams, len(opts.StreamOptions.SamplingParams)+len(opts.SamplingOverrides))
		maps.Copy(params, opts.StreamOptions.SamplingParams)
		maps.Copy(params, opts.SamplingOverrides)
		options["samplingParams"] = params
	}
	if opts.Metadata != nil {
		options["metadata"] = opts.Metadata
	}
	if opts.Transport != "" {
		options["transport"] = opts.Transport
	}
	if opts.DisableContinuation {
		options["disableContinuation"] = true
	}
	if opts.Temperature != nil {
		options["temperature"] = *opts.Temperature
	}
	if opts.MaxTokens > 0 {
		options["maxTokens"] = opts.MaxTokens
	}
	if opts.Reasoning != "" {
		options["reasoning"] = opts.Reasoning
	}
	if opts.CacheRetention != "" {
		options["cacheRetention"] = opts.CacheRetention
	}
	if opts.SessionID != "" {
		options["sessionId"] = opts.SessionID
	}
	if opts.MaxRetryDelay > 0 {
		options["maxRetryDelayMs"] = opts.MaxRetryDelay / time.Millisecond
	}
	if opts.ThinkingBudgets != nil {
		options["thinkingBudgets"] = opts.ThinkingBudgets
	}
	if len(opts.Headers) > 0 {
		headers := make(map[string]string, len(opts.Headers))
		for k, v := range opts.Headers {
			headers[k] = strings.Join(v, ", ")
		}
		options["headers"] = headers
	}
	c := model.Cost
	return json.Marshal(map[string]any{
		"model": map[string]any{"id": model.ID, "provider": model.Provider, "api": model.API, "name": model.Name,
			"input": model.Input, "reasoning": model.Reasoning, "contextWindow": model.ContextWindow, "maxTokens": model.MaxTokens,
			"cost": map[string]any{"input": c.Input, "output": c.Output, "cacheRead": c.CacheRead, "cacheWrite": c.CacheWrite}},
		"context": map[string]any{"messages": messages},
		"options": options,
	})
}

func proxyContent(block ai.Content) map[string]any {
	switch v := block.(type) {
	case ai.TextContent:
		b := map[string]any{"type": "text", "text": v.Text}
		if v.TextSignature != "" {
			b["textSignature"] = v.TextSignature
		}
		return b
	case ai.ThinkingContent:
		b := map[string]any{"type": "thinking", "thinking": v.Thinking}
		if v.ThinkingSignature != "" {
			b["thinkingSignature"] = v.ThinkingSignature
		}
		if v.Redacted {
			b["redacted"] = true
		}
		return b
	case ai.ImageContent:
		return map[string]any{"type": "image", "data": v.Data, "mimeType": v.MIMEType}
	case ai.ToolCall:
		b := map[string]any{"type": "toolCall", "id": v.ID, "name": v.Name, "arguments": v.Arguments}
		if v.ThoughtSignature != "" {
			b["thoughtSignature"] = v.ThoughtSignature
		}
		if v.Namespace != "" {
			b["namespace"] = v.Namespace
		}
		if v.ArgumentsError != "" {
			b["argumentsError"] = v.ArgumentsError
		}
		return b
	}
	return nil
}
