// Package googleinteractions implements Gemini's per-user Interactions stream.
package googleinteractions

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

type object = map[string]any

// Options supplies generation settings to StreamOptions.ProtocolOptions.
type Options struct {
	ThinkingLevel string
	ToolChoice    ai.ToolChoice
}

// API creates an OAuth bearer binding to the versioned Google endpoint.
func API(baseURL string) ai.ProviderStreams {
	return wire.API(func(o *wire.Output, in ai.Context, opts ai.StreamOptions) (string, http.Header, any, wire.Decode, error) {
		in = ai.ResolveTranscript(in, false)
		body := object{"model": o.Model.ID, "store": false, "stream": true, "input": steps(ai.TransformMessages(in.Messages, o.Model, nil))}
		if in.SystemPrompt != "" {
			body["system_instruction"] = in.SystemPrompt
		}
		cfg, _ := opts.ProtocolOptions.(Options)
		gen := object{}
		if cfg.ThinkingLevel != "" {
			gen["thinking_level"] = cfg.ThinkingLevel
			gen["thinking_summaries"] = "auto"
		}
		if opts.MaxTokens > 0 {
			gen["max_output_tokens"] = opts.MaxTokens
		}
		if len(in.Tools) > 0 {
			tools := make([]object, len(in.Tools))
			for i, t := range in.Tools {
				tools[i] = object{"type": "function", "name": t.Name, "description": t.Description, "parameters": t.Parameters}
			}
			body["tools"] = tools
			if cfg.ToolChoice != "" {
				gen["tool_choice"] = cfg.ToolChoice
			}
		}
		if len(gen) > 0 {
			body["generation_config"] = gen
		}
		d := decoder{blocks: wire.Blocks{}}
		return strings.TrimRight(baseURL, "/") + "/interactions:createPerUserQuota", wire.Bearer(opts.APIKey), body, d.decode, nil
	}, func(m ai.Model, in ai.Context, x ai.SimpleStreamOptions) ai.StreamOptions {
		opts := wire.BaseOptions(m, in, x)
		level, _ := wire.Reasoning(m, x)
		opts.ProtocolOptions = Options{ThinkingLevel: level, ToolChoice: x.ToolChoice}
		return opts
	})
}

func content(blocks []ai.Content) []object {
	var out []object
	for _, c := range blocks {
		switch b := c.(type) {
		case ai.TextContent:
			out = append(out, object{"type": "text", "text": b.Text})
		case ai.ImageContent:
			out = append(out, object{"type": "image", "mime_type": b.MIMEType, "data": b.Data})
		}
	}
	return out
}
func steps(msgs []ai.Message) []object {
	out := []object{}
	for _, msg := range msgs {
		switch m := msg.(type) {
		case ai.UserMessage:
			if parts := content(m.Content); len(parts) > 0 {
				out = append(out, object{"type": "user_input", "content": parts})
			}
		case ai.AssistantMessage:
			signed := false
			for _, c := range m.Content {
				switch b := c.(type) {
				case ai.ThinkingContent:
					step := object{"type": "thought"}
					if b.ThinkingSignature != "" {
						step["signature"] = b.ThinkingSignature
						signed = true
					}
					if b.Thinking != "" {
						step["summary"] = content([]ai.Content{ai.TextContent{Text: b.Thinking}})
					}
					out = append(out, step)
				case ai.TextContent:
					if b.Text != "" {
						out = append(out, object{"type": "model_output", "content": content([]ai.Content{b})})
					}
				case ai.ToolCall:
					if !signed {
						out = append(out, object{"type": "thought", "signature": "skip_thought_signature_validator"})
						signed = true
					}
					out = append(out, object{"type": "function_call", "id": b.ID, "name": b.Name, "arguments": b.Arguments})
				}
			}
		case ai.ToolResultMessage:
			var texts []string
			for _, c := range m.Content {
				if t, ok := c.(ai.TextContent); ok {
					texts = append(texts, t.Text)
				}
			}
			step := object{"type": "function_result", "name": m.ToolName, "call_id": m.ToolCallID, "result": strings.Join(texts, "\n")}
			if len(texts) != len(m.Content) {
				step["result"] = content(m.Content)
			}
			if m.IsError {
				step["is_error"] = true
			}
			out = append(out, step)
		}
	}
	return out
}

type decoder struct{ blocks wire.Blocks }

func (d decoder) decode(o *wire.Output, data []byte) error {
	var e struct {
		Event string `json:"event_type"`
		Index *int
		Step  struct {
			Type, ID, Name string
			Arguments      json.RawMessage
		}
		Delta struct {
			Type, Text, Signature, Arguments string
			Content                          struct{ Text string }
		}
		Interaction struct {
			ID, Status string
			Usage      struct {
				Input   int `json:"total_input_tokens"`
				Output  int `json:"total_output_tokens"`
				Cache   int `json:"total_cached_tokens"`
				Thought int `json:"total_thought_tokens"`
				Total   int `json:"total_tokens"`
			}
		}
	}
	if err := json.Unmarshal(data, &e); err != nil {
		return err
	}
	switch e.Event {
	case "interaction.completed":
		if len(d.blocks) > 0 {
			return errors.New("google-interactions: incomplete steps")
		}
		u := e.Interaction.Usage
		o.Msg.ResponseID = e.Interaction.ID
		o.Msg.Usage = ai.Usage{Input: u.Input - u.Cache, Output: u.Output + u.Thought, CacheRead: u.Cache, Reasoning: u.Thought, TotalTokens: u.Total}
		switch e.Interaction.Status {
		case "completed":
			return o.Finish(ai.StopReasonStop)
		case "requires_action":
			return o.Finish(ai.StopReasonToolUse)
		case "incomplete":
			return o.Finish(ai.StopReasonLength)
		default:
			return o.Failure(data)
		}
	case "error", "interaction.failed":
		return o.Failure(data)
	case "step.start", "step.delta", "step.stop":
		if e.Index == nil {
			return errors.New("google-interactions: missing step index")
		}
	default:
		return nil
	}
	i := *e.Index
	switch e.Event {
	case "step.start":
		switch e.Step.Type {
		case "thought":
			return d.blocks.Start(o, i, ai.ThinkingContent{})
		case "model_output":
			return d.blocks.Start(o, i, ai.TextContent{})
		case "function_call":
			return d.blocks.Start(o, i, ai.ToolCall{ID: e.Step.ID, Name: e.Step.Name, Arguments: e.Step.Arguments})
		}
	case "step.delta":
		v := e.Delta
		switch v.Type {
		case "text":
			return d.blocks.Delta(o, i, ai.EventTextDelta, v.Text, "")
		case "thought_summary":
			return d.blocks.Delta(o, i, ai.EventThinkingDelta, v.Content.Text, "")
		case "thought_signature":
			return d.blocks.Delta(o, i, ai.EventThinkingDelta, "", v.Signature)
		case "arguments_delta":
			return d.blocks.Delta(o, i, ai.EventToolCallDelta, v.Arguments, "")
		}
	case "step.stop":
		if d.blocks[i] != nil {
			return d.blocks.End(o, i, nil)
		}
	}
	return nil
}
