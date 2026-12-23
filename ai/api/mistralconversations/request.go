// Package mistralconversations implements Mistral's streaming chat protocol.
package mistralconversations

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

// Options selects native Mistral settings. Pass either a tool policy
// (auto, none, required, any) or a specific ToolName.
type Options struct {
	PromptMode, ReasoningEffort string
	ToolChoice, ToolName        string
}

type object = map[string]any

// API binds a trusted service root without /v1.
func API(baseURL string) ai.ProviderStreams {
	endpoint := strings.TrimRight(baseURL, "/") + "/v1/chat/completions"
	return wire.API(func(out *wire.Output, in ai.Context, o ai.StreamOptions) (string, http.Header, any, wire.Decode, error) {
		headers := wire.Bearer(o.APIKey)
		payload, err := encode(out.Model, in, o)
		if o.CacheRetention != ai.CacheNone && o.SessionID != "" {
			headers.Set("X-Affinity", o.SessionID)
		}
		d := decoder{calls: make(map[string]*call)}
		return endpoint, headers, payload, d.accept, err
	}, func(m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.StreamOptions {
		base := wire.BaseOptions(m, in, o)
		native := Options{ToolChoice: string(o.ToolChoice)}
		if !m.Reasoning {
			base.ProtocolOptions = native
			return base
		}
		level := o.Reasoning
		if level == "" && o.Thinking != nil && *o.Thinking {
			level = ai.ThinkingHigh
		}
		if level != "" {
			level = ai.ClampThinkingLevel(m, level)
		}
		if level == "" || level == ai.ThinkingOff {
			native.ReasoningEffort = m.ThinkingLevelMap[ai.ThinkingOff]
		} else if m.ThinkingLevelMap == nil {
			native.PromptMode = "reasoning"
		} else {
			native.ReasoningEffort = m.ThinkingLevelMap[level]
			if native.ReasoningEffort == "" {
				native.ReasoningEffort = "high"
			}
		}
		base.ProtocolOptions = native
		return base
	})
}

func encode(m ai.Model, in ai.Context, o ai.StreamOptions) (object, error) {
	in = ai.ResolveTranscript(in, m.SupportsMidConversationSystemMessages)
	native, ok := o.ProtocolOptions.(Options)
	if !ok && o.ProtocolOptions != nil {
		return nil, errors.New("mistral: expected mistralconversations.Options")
	}
	var messages []object
	if in.SystemPrompt != "" {
		messages = append(messages, object{"role": "system", "content": in.SystemPrompt})
	}
	for _, msg := range ai.TransformMessages(in.Messages, m, normalizeIDs()) {
		switch v := msg.(type) {
		case ai.SystemMessage:
			messages = append(messages, object{"role": "system", "content": v.Text})
		case ai.UserMessage:
			messages = append(messages, object{"role": "user", "content": parts(v.Content)})
		case ai.AssistantMessage:
			a := object{"role": "assistant", "prefix": false}
			if blocks := parts(v.Content); len(blocks) > 0 {
				a["content"] = blocks
			}
			var calls []object
			for _, block := range v.Content {
				if t, ok := block.(ai.ToolCall); ok {
					args := string(t.Arguments)
					if args == "" {
						args = "{}"
					}
					calls = append(calls, object{
						"type": "function", "id": t.ID, "index": 0,
						"function": object{"name": t.Name, "arguments": args},
					})
				}
			}
			if len(calls) > 0 {
				a["tool_calls"] = calls
			}
			if a["content"] != nil || len(calls) > 0 {
				messages = append(messages, a)
			}
		case ai.ToolResultMessage:
			messages = append(messages, object{
				"role": "tool", "name": v.ToolName,
				"tool_call_id": v.ToolCallID,
				"content":      toolResult(v),
			})
		default:
			return nil, errors.New("mistral: unsupported message")
		}
	}
	body := object{"model": m.ID, "stream": true, "messages": messages}
	if o.MaxTokens > 0 {
		body["max_tokens"] = o.MaxTokens
	}
	if o.Temperature != nil {
		body["temperature"] = *o.Temperature
	}
	if o.CacheRetention != ai.CacheNone && o.SessionID != "" {
		body["prompt_cache_key"] = o.SessionID
	}
	if native.PromptMode != "" {
		body["prompt_mode"] = native.PromptMode
	}
	if native.ReasoningEffort != "" {
		body["reasoning_effort"] = native.ReasoningEffort
	}
	var tools []object
	for _, t := range in.Tools {
		tools = append(tools, object{
			"type":     "function",
			"function": object{"name": t.Name, "description": t.Description, "parameters": t.Parameters, "strict": false},
		})
	}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	switch native.ToolChoice {
	case "":
		if native.ToolName != "" {
			body["tool_choice"] = object{"type": "function", "function": object{"name": native.ToolName}}
		}
	case "auto", "none", "required", "any":
		if native.ToolName != "" {
			return nil, errors.New("mistral: conflicting tool choices")
		}
		body["tool_choice"] = native.ToolChoice
	default:
		return nil, errors.New("mistral: invalid tool choice")
	}
	return body, nil
}

func parts(content []ai.Content) []object {
	var blocks []object
	for _, part := range content {
		switch b := part.(type) {
		case ai.TextContent:
			blocks = append(blocks, object{"type": "text", "text": b.Text})
		case ai.ThinkingContent:
			if strings.TrimSpace(b.Thinking) != "" {
				blocks = append(blocks, object{"type": "thinking", "thinking": []object{{"type": "text", "text": b.Thinking}}})
			}
		case ai.ImageContent:
			blocks = append(blocks, object{"type": "image_url", "image_url": "data:" + b.MIMEType + ";base64," + b.Data})
		}
	}
	return blocks
}

func toolResult(v ai.ToolResultMessage) []object {
	var lines []string
	var images []object
	for _, p := range parts(v.Content) {
		if s, ok := p["text"].(string); ok {
			lines = append(lines, s)
		}
		if p["type"] == "image_url" {
			images = append(images, p)
		}
	}
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	if text == "" {
		text = "(no tool output)"
		if len(images) > 0 {
			text = "(see attached image)"
		}
	}
	if v.IsError {
		text = "[tool error] " + text
	}
	return append([]object{{"type": "text", "text": text}}, images...)
}

// Mistral requires exactly nine ASCII letters or digits. Preserve suitable
// IDs and disambiguate collisions in foreign transcripts.
func normalizeIDs() func(string) string {
	owners := make(map[string]string)
	return func(id string) string {
		cleaned := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
				return r
			}
			return -1
		}, id)
		for attempt := 0; ; attempt++ {
			candidate := cleaned
			if len(candidate) != 9 || attempt != 0 {
				candidate = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d", id, attempt))))[:9]
			}
			if owner, ok := owners[candidate]; !ok || owner == id {
				owners[candidate] = id
				return candidate
			}
		}
	}
}
