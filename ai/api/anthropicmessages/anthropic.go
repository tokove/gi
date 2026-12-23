// Package anthropicmessages implements the Anthropic Messages streaming protocol.
package anthropicmessages

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

// Options configures native Anthropic Messages request settings.
type Options struct {
	// ThinkingEnabled overrides the default when set. False suppresses
	// per-message effort updates on models that allow disabling thinking.
	ThinkingEnabled      *bool
	ThinkingBudgetTokens int
	Effort               string
	ToolChoice           ai.ToolChoice
}

type object = map[string]any

// API binds a trusted service root. Use a root without /v1.
func API(baseURL string) ai.ProviderStreams {
	endpoint := strings.TrimRight(baseURL, "/") + "/v1/messages"
	return wire.API(func(out *wire.Output, in ai.Context, o ai.StreamOptions) (string, http.Header, any, wire.Decode, error) {
		h := http.Header{"Anthropic-Version": {"2023-06-01"}}
		if out.Model.SupportsMidConversationEffort {
			h.Set("Anthropic-Beta", "mid-conversation-output-config-2026-07-01,thinking-binding-controls-2026-08-01")
		}
		if o.APIKey != "" && o.Headers.Get("Authorization") == "" {
			h.Set("X-Api-Key", o.APIKey)
		}
		body, err := encode(out, in, o)
		var d decoder
		return endpoint, h, body, d.accept, err
	}, func(m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.StreamOptions {
		e, b := wire.Reasoning(m, o)
		adaptive := m.AdaptiveThinking || m.SupportsMidConversationEffort
		if adaptive && e == "minimal" {
			e = "low"
		}
		// A caller's output target excludes budget-based thinking. Add the
		// budget before fitting the combined request to both limits.
		if !adaptive && b > 0 && o.MaxTokens > 0 && m.MaxTokens > 0 {
			o.MaxTokens = min(o.MaxTokens, m.MaxTokens)
			o.MaxTokens += min(b, m.MaxTokens-o.MaxTokens)
		}
		if m.MaxTokens <= 0 && o.MaxTokens <= 0 {
			o.MaxTokens = 4096
		}
		base := wire.BaseOptions(m, in, o)
		if !adaptive && b > 0 {
			b = min(b, base.MaxTokens-1024)
			// An enabled budget must itself be at least 1024 tokens.
			if b < 1024 {
				b = 0
			}
		}
		native := Options{ThinkingBudgetTokens: b, Effort: e, ToolChoice: o.ToolChoice}
		if m.SupportsMidConversationEffort {
			enabled := e != ""
			native.ThinkingEnabled = &enabled
		}
		base.ProtocolOptions = native
		return base
	})
}

func validEffort(e string) bool {
	switch e {
	case "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

func effortMessage(e string) object {
	return object{"role": "system", "content": []object{}, "output_config": object{"effort": e}}
}

func encode(out *wire.Output, in ai.Context, o ai.StreamOptions) (object, error) {
	m := out.Model
	opts, ok := o.ProtocolOptions.(Options)
	if !ok && o.ProtocolOptions != nil {
		return nil, errors.New("anthropic: expected anthropicmessages.Options")
	}
	maxTokens := o.MaxTokens
	if maxTokens <= 0 {
		maxTokens = m.MaxTokens
		if maxTokens <= 0 {
			maxTokens = 4096
		}
	}
	body := object{"model": m.ID, "stream": true, "max_tokens": maxTokens}
	off, mapped := m.ThinkingLevelMap[ai.ThinkingOff]
	enabled := opts.ThinkingEnabled != nil && *opts.ThinkingEnabled
	switch {
	case m.Reasoning && opts.ThinkingEnabled != nil && !enabled && (!mapped || off != ""):
		body["thinking"] = object{"type": "disabled"}
	case m.SupportsMidConversationEffort:
		level := opts.Effort
		if level == "" {
			level = "high"
		}
		if !validEffort(level) {
			return nil, errors.New("anthropic: invalid effort")
		}
		out.Msg.ProviderThinkingLevel = level
		body["thinking"] = object{
			"type": "adaptive", "display": "summarized",
			"block_binding": object{"prefix_mismatch_behavior": "drop_block"},
		}
		// A fixed low baseline keeps the cached prefix valid under effort caps.
		body["output_config"] = object{"effort": "low"}
	case m.AdaptiveThinking && (opts.Effort != "" || enabled):
		body["thinking"] = object{"type": "adaptive"}
		if opts.Effort != "" {
			body["output_config"] = object{"effort": opts.Effort}
		}
	case opts.ThinkingBudgetTokens > 0 || enabled:
		if maxTokens <= 1024 {
			return nil, errors.New("anthropic: thinking requires max_tokens above 1024")
		}
		body["thinking"] = object{"type": "enabled", "budget_tokens": min(maxTokens-1, max(1024, opts.ThinkingBudgetTokens))}
	case o.Temperature != nil && !m.DisableTemperature:
		body["temperature"] = *o.Temperature
	}
	in = ai.ResolveTranscript(in, m.SupportsMidConversationSystemMessages)
	var system, messages, tools []object
	if in.SystemPrompt != "" {
		system = append(system, object{"type": "text", "text": in.SystemPrompt})
	}
	var cacheTarget object
	add := func(role string, blocks []object) {
		if len(blocks) == 0 {
			return
		}
		if n := len(messages); n > 0 && messages[n-1]["role"] == role {
			last := messages[n-1]
			last["content"] = append(last["content"].([]object), blocks...)
		} else {
			messages = append(messages, object{"role": role, "content": blocks})
		}
		if role == "user" {
			cacheTarget = blocks[len(blocks)-1]
		}
	}
	for _, msg := range ai.TransformMessages(in.Messages, m, wire.ToolID) {
		switch v := msg.(type) {
		case ai.SystemMessage:
			if len(messages) == 0 {
				system = append(system, object{"type": "text", "text": v.Text})
			} else {
				add("user", []object{{"type": "text", "text": v.Text}})
			}
		case ai.UserMessage:
			add("user", content(v.Content))
		case ai.AssistantMessage:
			blocks := content(v.Content)
			if len(blocks) > 0 && out.Msg.ProviderThinkingLevel != "" && v.API == "anthropic-messages" &&
				v.Provider == m.Provider && validEffort(v.ProviderThinkingLevel) {
				messages = append(messages, effortMessage(v.ProviderThinkingLevel))
			}
			add("assistant", blocks)
		case ai.ToolResultMessage:
			add("user", []object{{
				"type":        "tool_result",
				"tool_use_id": v.ToolCallID,
				"content":     content(v.Content),
				"is_error":    v.IsError,
			}})
		default:
			return nil, errors.New("anthropic: invalid message")
		}
	}
	if level := out.Msg.ProviderThinkingLevel; level != "" {
		messages = append(messages, effortMessage(level))
	}
	body["messages"] = messages
	if len(system) > 0 {
		body["system"] = system
	}
	for _, tool := range in.Tools {
		tools = append(tools, object{"name": tool.Name, "description": tool.Description, "input_schema": tool.Parameters})
	}
	if len(tools) > 0 {
		body["tools"] = tools
		switch opts.ToolChoice {
		case "":
		case ai.ToolChoiceNone, ai.ToolChoiceAuto:
			body["tool_choice"] = object{"type": opts.ToolChoice}
		default:
			return nil, errors.New("anthropic: invalid tool choice")
		}
	}
	if o.CacheRetention != ai.CacheNone {
		control := object{"type": "ephemeral"}
		if o.CacheRetention == ai.CacheLong {
			control["ttl"] = "1h"
		}
		if cacheTarget != nil {
			cacheTarget["cache_control"] = control
		}
		if len(system) > 0 {
			system[len(system)-1]["cache_control"] = control
		}
		if len(tools) > 0 {
			tools[len(tools)-1]["cache_control"] = control
		}
	}
	return body, nil
}

func content(blocks []ai.Content) []object {
	var out []object
	for _, b := range blocks {
		switch x := b.(type) {
		case ai.TextContent:
			if x.Text != "" {
				out = append(out, object{"type": "text", "text": x.Text})
			}
		case ai.ImageContent:
			out = append(out, object{"type": "image", "source": object{"type": "base64", "media_type": x.MIMEType, "data": x.Data}})
		case ai.ThinkingContent:
			if x.Redacted {
				out = append(out, object{"type": "redacted_thinking", "data": x.ThinkingSignature})
			} else if x.ThinkingSignature != "" {
				out = append(out, object{"type": "thinking", "thinking": x.Thinking, "signature": x.ThinkingSignature})
			}
		case ai.ToolCall:
			out = append(out, object{"type": "tool_use", "id": x.ID, "name": x.Name, "input": x.Arguments})
		}
	}
	return out
}

type usage struct {
	Input  *int `json:"input_tokens"`
	Output *int `json:"output_tokens"`
	Read   *int `json:"cache_read_input_tokens"`
	Write  *int `json:"cache_creation_input_tokens"`
}

func (u usage) apply(msg *ai.AssistantMessage) {
	t := &msg.Usage
	if u.Input != nil {
		t.Input = *u.Input
	}
	if u.Output != nil {
		t.Output = *u.Output
	}
	if u.Read != nil {
		t.CacheRead = *u.Read
	}
	if u.Write != nil {
		t.CacheWrite = *u.Write
	}
	t.TotalTokens = t.Input + t.Output + t.CacheRead + t.CacheWrite
}

type decoder struct{ reason ai.StopReason }

func (d *decoder) accept(o *wire.Output, data []byte) error {
	var e struct {
		Type    string
		Message struct {
			ID, Model string
			Usage     usage
		}
		Block struct {
			Type, Text, Thinking, Signature, ID, Name, Data string
			Input                                           json.RawMessage
		} `json:"content_block"`
		Delta struct {
			Type, Text, Thinking, Signature string
			Input                           string `json:"partial_json"`
			Stop                            string `json:"stop_reason"`
		}
		Usage usage
	}
	if err := json.Unmarshal(data, &e); err != nil {
		return err
	}
	switch e.Type {
	case "error":
		return o.Failure(data)
	case "message_start":
		o.Msg.ResponseID = e.Message.ID
		o.Msg.ResponseModel = e.Message.Model
		e.Message.Usage.apply(&o.Msg)
	case "content_block_start":
		b := e.Block
		switch b.Type {
		case "text":
			return o.Text(b.Text, false, "")
		case "thinking":
			return o.Text(b.Thinking, true, b.Signature)
		case "redacted_thinking":
			if err := o.Text("", true, b.Data); err != nil {
				return err
			}
			i := len(o.Msg.Content) - 1
			v := o.Msg.Content[i].(ai.ThinkingContent)
			v.Redacted = true
			o.Msg.Content[i] = v
		case "tool_use":
			if err := o.StartCall(ai.ToolCall{ID: b.ID, Name: b.Name}); err != nil {
				return err
			}
			if len(b.Input) > 0 && string(b.Input) != "{}" {
				return o.Arguments(string(b.Input))
			}
		}
	case "content_block_delta":
		switch e.Delta.Type {
		case "text_delta":
			return o.Text(e.Delta.Text, false, "")
		case "thinking_delta":
			return o.Text(e.Delta.Thinking, true, "")
		case "signature_delta":
			return o.Text("", true, e.Delta.Signature)
		case "input_json_delta":
			return o.Arguments(e.Delta.Input)
		}
	case "content_block_stop":
		return o.End()
	case "message_delta":
		e.Usage.apply(&o.Msg)
		switch e.Delta.Stop {
		case "end_turn", "stop_sequence", "pause_turn":
			d.reason = ai.StopReasonStop
		case "tool_use":
			d.reason = ai.StopReasonToolUse
		case "max_tokens":
			d.reason = ai.StopReasonLength
		case "model_context_window_exceeded":
			return ai.ErrContextOverflow
		case "":
		default:
			return o.Failure(data)
		}
	case "message_stop":
		if d.reason == "" {
			return errors.New("anthropic: missing stop reason")
		}
		return o.Finish(d.reason)
	}
	return nil
}
