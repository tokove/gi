// Package pimessages implements the Pi Messages gateway protocol.
package pimessages

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

// Options controls Pi-specific request fields in StreamOptions.ProtocolOptions.
type Options struct {
	Reasoning  ai.ThinkingLevel
	ToolChoice ai.ToolChoice
}

// API binds a gateway base URL, including its version prefix.
func API(baseURL string) ai.ProviderStreams {
	return wire.API(func(o *wire.Output, in ai.Context, opts ai.StreamOptions) (string, http.Header, any, wire.Decode, error) {
		msgs, err := messages(in)
		if err != nil {
			return "", nil, nil, nil, err
		}
		cfg, _ := opts.ProtocolOptions.(Options)
		options := map[string]any{"cacheRetention": opts.CacheRetention}
		if opts.CacheRetention == "" {
			options["cacheRetention"] = ai.CacheShort
		}
		if opts.MaxTokens > 0 {
			options["maxTokens"] = opts.MaxTokens
		}
		if opts.Temperature != nil {
			options["temperature"] = *opts.Temperature
		}
		if opts.SessionID != "" {
			options["sessionId"] = opts.SessionID
		}
		if cfg.Reasoning != "" {
			options["reasoning"] = cfg.Reasoning
		}
		if cfg.ToolChoice != "" {
			options["toolChoice"] = cfg.ToolChoice
		}
		body := map[string]any{"model": o.Model.ID, "context": map[string]any{"messages": msgs}, "options": options}
		d := decoder{blocks: wire.Blocks{}}
		return strings.TrimRight(baseURL, "/") + "/messages", wire.Bearer(opts.APIKey), body, d.decode, nil
	}, func(m ai.Model, in ai.Context, x ai.SimpleStreamOptions) ai.StreamOptions {
		opts := wire.BaseOptions(m, in, x)
		opts.ProtocolOptions = Options{Reasoning: wire.ThinkingLevel(x), ToolChoice: x.ToolChoice}
		return opts
	})
}

type decoder struct{ blocks wire.Blocks }

func (d decoder) decode(o *wire.Output, data []byte) error {
	var e struct {
		Type                                                                                             ai.EventType
		ContentIndex                                                                                     *int
		ID, ToolName, Delta, Content, ContentSignature, ResponseID, ResponseModel, ProviderThinkingLevel string
		Redacted                                                                                         bool
		ToolCall                                                                                         ai.ToolCall
		Reason                                                                                           ai.StopReason
		Usage                                                                                            ai.Usage
	}
	if err := json.Unmarshal(data, &e); err != nil {
		return err
	}
	switch e.Type {
	case ai.EventStart:
		return nil
	case ai.EventError:
		return o.Failure(data)
	case ai.EventDone:
		switch e.Reason {
		case ai.StopReasonStop, ai.StopReasonToolUse, ai.StopReasonLength:
		default:
			return o.Failure(data)
		}
		if len(d.blocks) != 0 {
			return errors.New("pi-messages: unclosed content block")
		}
		o.Msg.Usage = e.Usage
		o.Msg.ResponseID = e.ResponseID
		o.Msg.ResponseModel = e.ResponseModel
		o.Msg.ProviderThinkingLevel = e.ProviderThinkingLevel
		return o.Finish(e.Reason)
	}
	if e.ContentIndex == nil {
		return errors.New("pi-messages: missing content index")
	}
	i := *e.ContentIndex
	switch e.Type {
	case ai.EventTextStart, ai.EventThinkingStart, ai.EventToolCallStart:
		if i != len(o.Msg.Content) {
			return errors.New("pi-messages: invalid content index")
		}
		var initial ai.Content = ai.TextContent{}
		if e.Type == ai.EventThinkingStart {
			initial = ai.ThinkingContent{}
		}
		if e.Type == ai.EventToolCallStart {
			initial = ai.ToolCall{ID: e.ID, Name: e.ToolName}
		}
		return d.blocks.Start(o, i, initial)
	case ai.EventTextDelta, ai.EventThinkingDelta, ai.EventToolCallDelta:
		return d.blocks.Delta(o, i, e.Type, e.Delta, "")
	case ai.EventTextEnd:
		return d.blocks.End(o, i, ai.TextContent{Text: e.Content, TextSignature: e.ContentSignature})
	case ai.EventThinkingEnd:
		return d.blocks.End(o, i, ai.ThinkingContent{Thinking: e.Content, ThinkingSignature: e.ContentSignature, Redacted: e.Redacted})
	case ai.EventToolCallEnd:
		return d.blocks.End(o, i, e.ToolCall)
	}
	return errors.New("pi-messages: unexpected event")
}

// Forward only model-visible fields, excluding tool details and host credentials.
func messages(input ai.Context) ([]map[string]any, error) {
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
			return nil, errors.New("pi-messages: unsupported message")
		}
		m["role"] = msg.Role()
		if msg.Role() != "system" {
			blocks := make([]map[string]any, len(content))
			for i, block := range content {
				b := proxyContent(block)
				if b == nil {
					return nil, errors.New("pi-messages: unsupported content")
				}
				blocks[i] = b
			}
			m["content"] = blocks
		}
		messages = append(messages, m)
	}
	return messages, nil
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
