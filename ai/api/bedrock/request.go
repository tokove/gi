package bedrock

import (
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

func request(m ai.Model, in ai.Context, x ai.StreamOptions, cfg Options) object {
	msgs := []object{}
	for _, msg := range ai.TransformMessages(in.Messages, m, wire.ToolID) {
		role := msg.Role()
		var parts []object
		switch v := msg.(type) {
		case ai.UserMessage:
			parts = content(v.Content)
		case ai.AssistantMessage:
			parts = content(v.Content)
		case ai.ToolResultMessage:
			role = "user"
			status := "success"
			if v.IsError {
				status = "error"
			}
			parts = []object{{"toolResult": object{"toolUseId": v.ToolCallID, "status": status, "content": content(v.Content)}}}
		default:
			continue
		}
		if n := len(msgs); n > 0 && msgs[n-1]["role"] == role {
			prev := msgs[n-1]
			prev["content"] = append(prev["content"].([]object), parts...)
		} else {
			msgs = append(msgs, object{"role": role, "content": parts})
		}
	}
	body := object{"messages": msgs}
	if in.SystemPrompt != "" {
		system := []object{{"text": in.SystemPrompt}}
		if (x.CacheRetention == ai.CacheLong || x.CacheRetention == ai.CacheShort) && strings.Contains(m.ID, "claude") {
			point := object{"type": "default"}
			if x.CacheRetention == ai.CacheLong && !m.DisableLongCacheRetention {
				point["ttl"] = "1h"
			}
			system = append(system, object{"cachePoint": point})
		}
		body["system"] = system
	}
	inference := object{}
	if x.MaxTokens > 0 {
		inference["maxTokens"] = x.MaxTokens
	}
	if x.Temperature != nil && !m.DisableTemperature && cfg.Reasoning == "" {
		inference["temperature"] = *x.Temperature
	}
	if len(inference) > 0 {
		body["inferenceConfig"] = inference
	}
	if len(in.Tools) > 0 && cfg.ToolChoice != ai.ToolChoiceNone {
		tools := make([]object, len(in.Tools))
		for i, t := range in.Tools {
			tools[i] = object{"toolSpec": object{"name": t.Name, "description": t.Description, "inputSchema": object{"json": t.Parameters}}}
		}
		body["toolConfig"] = object{"tools": tools}
	}
	if cfg.Reasoning != "" && m.Reasoning {
		fields := object{}
		switch {
		case strings.Contains(m.ID, "claude"):
			if m.AdaptiveThinking || strings.Contains(m.ID, "4-6") || strings.Contains(m.ID, "4-7") || strings.Contains(m.ID, "4-8") {
				fields["thinking"] = object{"type": "adaptive"}
				fields["output_config"] = object{"effort": cfg.Reasoning}
			} else {
				budget := cfg.ThinkingBudget
				if x.MaxTokens > 0 {
					budget = min(budget, x.MaxTokens-1024)
				}
				if budget >= 1024 {
					fields["thinking"] = object{"type": "enabled", "budget_tokens": budget}
					fields["anthropic_beta"] = []string{"interleaved-thinking-2025-05-14"}
				}
			}
		case strings.Contains(m.ID, "gpt-oss"):
			fields["reasoning_effort"] = cfg.Reasoning
		case strings.Contains(m.ID, "gpt-"):
			fields["reasoning"] = object{"effort": cfg.Reasoning}
		}
		if len(fields) > 0 {
			body["additionalModelRequestFields"] = fields
		}
	}
	return body
}

func content(blocks []ai.Content) []object {
	var out []object
	for _, block := range blocks {
		switch b := block.(type) {
		case ai.TextContent:
			if strings.TrimSpace(b.Text) != "" {
				out = append(out, object{"text": b.Text})
			}
		case ai.ThinkingContent:
			if b.Redacted {
				out = append(out, object{"reasoningContent": object{"redactedContent": b.ThinkingSignature}})
			} else if b.ThinkingSignature != "" {
				out = append(out, object{"reasoningContent": object{"reasoningText": object{"text": b.Thinking, "signature": b.ThinkingSignature}}})
			}
		case ai.ImageContent:
			out = append(out, object{"image": object{"format": strings.TrimPrefix(b.MIMEType, "image/"), "source": object{"bytes": b.Data}}})
		case ai.ToolCall:
			out = append(out, object{"toolUse": object{"toolUseId": b.ID, "name": b.Name, "input": b.Arguments}})
		}
	}
	if len(out) == 0 {
		return []object{{"text": "(empty)"}}
	}
	return out
}
