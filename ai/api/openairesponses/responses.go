// Package openairesponses translates the streaming Responses API.
package openairesponses

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

type Options struct {
	ReasoningEffort string
	ToolChoice      ai.ToolChoice
}

type obj = map[string]any

// API binds a trusted root including the version path.
func API(root string) ai.ProviderStreams {
	return wire.API(func(m ai.Model, in ai.Context, o ai.StreamOptions) (string, http.Header, any, wire.Decode, error) {
		body, err := encode(m, in, o)
		d := &decoder{}
		return strings.TrimRight(root, "/") + "/responses", wire.Bearer(o.APIKey), body, d.accept, err
	}, func(m ai.Model, o ai.SimpleStreamOptions) any {
		e, _ := wire.Reasoning(m, o)
		if e == "" {
			e = m.ThinkingLevelMap[ai.ThinkingOff]
		}
		return Options{ReasoningEffort: e, ToolChoice: o.ToolChoice}
	})
}

func encode(m ai.Model, in ai.Context, o ai.StreamOptions) (obj, error) {
	in = ai.ResolveTranscript(in, m.SupportsMidConvoSystemMessages)
	opts, ok := o.ProtocolOptions.(Options)
	if !ok && o.ProtocolOptions != nil {
		return nil, errors.New("responses: expected openairesponses.Options")
	}
	items := []obj{}
	for _, msg := range ai.TransformMessages(in.Messages, m, wire.ToolID) {
		switch x := msg.(type) {
		case ai.SystemMessage:
			items = append(items, obj{"role": "system", "content": x.Text})
		case ai.UserMessage:
			items = append(items, obj{"role": "user", "content": parts(x.Content)})
		case ai.AssistantMessage:
			for _, b := range x.Content {
				switch v := b.(type) {
				case ai.ThinkingContent:
					if v.ThinkingSignature != "" {
						items = append(items, obj{"type": "reasoning", "encrypted_content": v.ThinkingSignature, "summary": []obj{}})
					}
				case ai.TextContent:
					part := obj{
						"type":    "message",
						"role":    "assistant",
						"status":  "completed",
						"content": []obj{{"type": "output_text", "text": v.Text, "annotations": []obj{}}},
					}
					if v.TextSignature != "" {
						part["id"] = v.TextSignature
					}
					items = append(items, part)
				case ai.ToolCall:
					items = append(items, obj{"type": "function_call", "call_id": v.ID, "name": v.Name, "arguments": string(v.Arguments)})
				}
			}
		case ai.ToolResultMessage:
			items = append(items, obj{"type": "function_call_output", "call_id": x.ToolCallID, "output": parts(x.Content)})
		default:
			return nil, errors.New("responses: unsupported message")
		}
	}
	body := obj{"model": m.ID, "input": items, "stream": true, "store": false}
	if in.SystemPrompt != "" {
		body["instructions"] = in.SystemPrompt
	}
	if o.Temperature != nil {
		body["temperature"] = *o.Temperature
	}
	if o.MaxTokens > 0 {
		body["max_output_tokens"] = o.MaxTokens
	}
	if opts.ReasoningEffort != "" {
		body["reasoning"] = obj{"effort": opts.ReasoningEffort}
	}
	if m.Reasoning {
		body["include"] = []string{"reasoning.encrypted_content"}
	}
	if o.SessionID != "" && o.CacheRetention != ai.CacheNone {
		body["prompt_cache_key"] = wire.ToolID(o.SessionID)
		if o.CacheRetention == ai.CacheLong && !m.DisableLongCacheRetention {
			body["prompt_cache_retention"] = "24h"
		}
	}
	var tools []obj
	for _, t := range in.Tools {
		tools = append(tools, obj{
			"type":        "function",
			"name":        t.Name,
			"description": t.Description,
			"parameters":  t.Parameters,
			"strict":      false,
		})
	}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	if opts.ToolChoice != "" {
		body["tool_choice"] = opts.ToolChoice
	}
	for k, v := range ai.ResolveSamplingParams(m, ai.ThinkingLevel(opts.ReasoningEffort), o.SamplingParams) {
		body[k] = v
	}
	return body, nil
}

func parts(blocks []ai.Content) []obj {
	var out []obj
	for _, b := range blocks {
		switch v := b.(type) {
		case ai.TextContent:
			out = append(out, obj{"type": "input_text", "text": v.Text})
		case ai.ImageContent:
			out = append(out, obj{"type": "input_image", "image_url": "data:" + v.MIMEType + ";base64," + v.Data})
		}
	}
	return out
}

type item struct {
	ID, Name, Type, Arguments string
	CallID                    string `json:"call_id"`
	Encrypted                 string `json:"encrypted_content"`
	Content                   []struct{ Text string }
	Summary                   []struct{ Text string }
}

type decoder struct {
	active string
	deltas bool
}

func (d *decoder) accept(o *wire.Output, data []byte) error {
	var e struct {
		Type     string
		Delta    string
		Item     item
		Response struct {
			ID, Model, Status string
			Details           struct{ Reason string } `json:"incomplete_details"`
			Usage             struct {
				Input  int `json:"input_tokens"`
				Output int `json:"output_tokens"`
				In     struct {
					Cached int `json:"cached_tokens"`
				} `json:"input_tokens_details"`
				Out struct {
					Reasoning int `json:"reasoning_tokens"`
				} `json:"output_tokens_details"`
			}
		}
	}
	if err := json.Unmarshal(data, &e); err != nil {
		return err
	}
	r := e.Response
	if r.ID != "" {
		o.Msg.ResponseID = r.ID
	}
	if r.Model != "" {
		o.Msg.ResponseModel = r.Model
	}
	switch e.Type {
	case "response.failed", "error":
		return o.Failure(data)
	case "response.output_item.added":
		d.active = e.Item.Type
		d.deltas = false
		switch d.active {
		case "message":
			return o.Text("", false, e.Item.ID)
		case "reasoning":
			return o.Text("", true, "")
		case "function_call":
			if err := o.StartCall(ai.ToolCall{ID: e.Item.CallID, Name: e.Item.Name}); err != nil {
				return err
			}
			if e.Item.Arguments != "" {
				d.deltas = true
				return o.Arguments(e.Item.Arguments)
			}
		}
	case "response.output_text.delta", "response.refusal.delta":
		d.deltas = true
		return o.Text(e.Delta, false, "")
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		d.deltas = true
		return o.Text(e.Delta, true, "")
	case "response.function_call_arguments.delta":
		d.deltas = true
		return o.Arguments(e.Delta)
	case "response.output_item.done":
		it := e.Item
		switch it.Type {
		case "message":
			if !d.deltas {
				for _, p := range it.Content {
					if err := o.Text(p.Text, false, ""); err != nil {
						return err
					}
				}
			}
		case "reasoning":
			if !d.deltas {
				for _, p := range it.Summary {
					if err := o.Text(p.Text, true, ""); err != nil {
						return err
					}
				}
			}
			if it.Encrypted != "" {
				if err := o.Text("", true, it.Encrypted); err != nil {
					return err
				}
			}
		case "function_call":
			if d.active == "" {
				if err := o.StartCall(ai.ToolCall{ID: it.CallID, Name: it.Name}); err != nil {
					return err
				}
			}
			if !d.deltas && it.Arguments != "" {
				if err := o.Arguments(it.Arguments); err != nil {
					return err
				}
			}
		}
		d.active = ""
		d.deltas = false
		return o.End()
	case "response.completed", "response.incomplete":
		u := r.Usage
		o.Msg.Usage = ai.Usage{
			Input:       max(0, u.Input-u.In.Cached),
			CacheRead:   u.In.Cached,
			Output:      u.Output,
			Reasoning:   u.Out.Reasoning,
			TotalTokens: u.Input + u.Output,
		}
		if e.Type == "response.incomplete" || r.Status == "incomplete" {
			if r.Details.Reason != "max_output_tokens" {
				return o.Failure(data)
			}
			return o.Finish(ai.Length)
		}
		if r.Status != "" && r.Status != "completed" {
			return o.Failure(data)
		}
		return o.Finish(ai.Stop)
	}
	return nil
}
