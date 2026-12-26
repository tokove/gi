// Package openairesponses translates the streaming Responses API.
package openairesponses

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

// Options configures native OpenAI Responses request settings.
type Options struct {
	ReasoningEffort string
	ToolChoice      ai.ToolChoice
}

type obj = map[string]any

// API binds a trusted root including the version path.
func API(baseURL string) ai.ProviderStreams {
	return api(baseURL, false)
}
func api(baseURL string, isCodex bool) ai.ProviderStreams {
	endpoint, endpointErr := url.JoinPath(baseURL, "responses")
	return wire.API(func(out *wire.Output, in ai.Context, o ai.StreamOptions) (string, http.Header, any, wire.Decode, error) {
		chatGPT := out.Model.Provider == "openai" && baseURL == "https://api.openai.com/v1" &&
			o.APIKey != "" && !strings.HasPrefix(o.APIKey, "sk-")
		o.SessionID = wire.OpenAIPromptCacheKey(o.SessionID, o.CacheRetention)
		if isCodex {
			// Codex uses the key for SSE affinity but has no retention field.
			o.CacheRetention = ""
		}
		body, err := encode(out, in, o, chatGPT)
		d := &decoder{}
		headers := wire.Bearer(o.APIKey)
		if err == nil {
			err = endpointErr
		}
		if isCodex && err == nil {
			err = codex(body, headers, o)
		}
		return endpoint, headers, body, d.accept, err
	}, func(m ai.Model, in ai.Context, o ai.SimpleStreamOptions) ai.StreamOptions {
		base := wire.BaseOptions(m, in, o)
		level := ai.ClampThinkingLevel(m, wire.ThinkingLevel(o))
		if level == ai.ThinkingOff {
			level = ""
		}
		base.ProtocolOptions = Options{ReasoningEffort: string(level), ToolChoice: o.ToolChoice}
		return base
	})
}

func effortUpdate(level string) obj {
	return obj{"type": "configuration_update", "reasoning": obj{"effort": level}}
}

func encode(out *wire.Output, in ai.Context, o ai.StreamOptions, chatGPT bool) (obj, error) {
	m := out.Model
	in = ai.ResolveTranscript(in, m.SupportsMidConversationSystemMessages)
	opts, ok := o.ProtocolOptions.(Options)
	if !ok && o.ProtocolOptions != nil {
		return nil, errors.New("responses: expected openairesponses.Options")
	}
	effort := opts.ReasoningEffort
	if effort == "" {
		effort = m.ThinkingLevelMap[ai.ThinkingOff]
	} else {
		if mapped := m.ThinkingLevelMap[ai.ThinkingLevel(effort)]; mapped != "" {
			effort = mapped
		}
		if m.SupportsMidConversationEffort && !chatGPT {
			out.Msg.ProviderThinkingLevel = effort
			// Keep the cached request prefix stable across effort changes.
			effort = "medium"
		}
	}
	items := []obj{}
	for _, msg := range ai.TransformMessages(in.Messages, m, wire.ToolID) {
		switch x := msg.(type) {
		case ai.SystemMessage:
			items = append(items, obj{"role": "system", "content": x.Text})
		case ai.UserMessage:
			items = append(items, obj{"role": "user", "content": parts(x.Content)})
		case ai.AssistantMessage:
			var output []obj
			for _, b := range x.Content {
				switch v := b.(type) {
				case ai.ThinkingContent:
					if v.ThinkingSignature != "" {
						output = append(output, obj{"type": "reasoning", "encrypted_content": v.ThinkingSignature, "summary": []obj{}})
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
					output = append(output, part)
				case ai.ToolCall:
					call := obj{"type": "function_call", "status": "completed", "call_id": v.ID, "name": v.Name, "arguments": string(v.Arguments)}
					if strings.HasPrefix(v.ItemID, "fc_") {
						call["id"] = v.ItemID
					}
					if v.Namespace != "" && x.Model == m.ID && x.Provider == m.Provider && x.API == m.API {
						call["namespace"] = v.Namespace
					}
					output = append(output, call)
				}
			}
			if len(output) > 0 && out.Msg.ProviderThinkingLevel != "" && x.ProviderThinkingLevel != "" &&
				x.Model == m.ID && x.Provider == m.Provider && x.API == m.API {
				items = append(items, effortUpdate(x.ProviderThinkingLevel))
			}
			items = append(items, output...)
		case ai.ToolResultMessage:
			items = append(items, obj{"type": "function_call_output", "call_id": x.ToolCallID, "output": toolOutput(x.Content)})
		default:
			return nil, errors.New("responses: unsupported message")
		}
	}
	if level := out.Msg.ProviderThinkingLevel; level != "" {
		items = append(items, effortUpdate(level))
	}
	body := obj{"model": m.ID, "input": items, "stream": true, "store": false}
	if in.SystemPrompt != "" {
		body["instructions"] = in.SystemPrompt
	}
	if o.Temperature != nil && !chatGPT {
		body["temperature"] = *o.Temperature
	}
	if o.MaxTokens > 0 && !chatGPT {
		body["max_output_tokens"] = max(16, o.MaxTokens)
	}
	if effort != "" {
		body["reasoning"] = obj{"effort": effort}
	}
	if m.Reasoning {
		body["include"] = []string{"reasoning.encrypted_content"}
	}
	if o.SessionID != "" {
		body["prompt_cache_key"] = o.SessionID
		if o.CacheRetention == ai.CacheLong && !m.DisableLongCacheRetention && !chatGPT {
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

func inputImage(v ai.ImageContent) obj {
	return obj{"type": "input_image", "detail": "auto", "image_url": "data:" + v.MIMEType + ";base64," + v.Data}
}

// Responses expects a string for text-only results. When images are
// present they follow the combined text within the same tool result.
func toolOutput(blocks []ai.Content) any {
	var texts []string
	var images []ai.ImageContent
	for _, block := range blocks {
		switch v := block.(type) {
		case ai.TextContent:
			texts = append(texts, v.Text)
		case ai.ImageContent:
			images = append(images, v)
		}
	}
	text := strings.Join(texts, "\n")
	hasText := strings.TrimSpace(text) != ""
	if len(images) == 0 {
		if !hasText {
			return "(no tool output)"
		}
		return text
	}
	out := make([]obj, 0, 1+len(images))
	if hasText {
		out = append(out, obj{"type": "input_text", "text": text})
	}
	for _, img := range images {
		out = append(out, inputImage(img))
	}
	return out
}

func parts(blocks []ai.Content) []obj {
	var out []obj
	for _, b := range blocks {
		switch v := b.(type) {
		case ai.TextContent:
			out = append(out, obj{"type": "input_text", "text": v.Text})
		case ai.ImageContent:
			out = append(out, inputImage(v))
		}
	}
	return out
}

type item struct {
	ID, Name, Type, Arguments, Namespace string
	CallID                               string `json:"call_id"`
	Encrypted                            string `json:"encrypted_content"`
	Content                              []struct{ Text, Refusal string }
	Summary                              []struct{ Text string }
}

// Output indexes can be sparse, and several items can stream concurrently.
// Content indexes follow arrival order, independent of completion order.
type outputSlot struct {
	index int
	id    string
	kind  string
	args  ai.ToolCallArgumentsStream
	text  strings.Builder
}

type decoder struct {
	open map[int]*outputSlot
}

var errSequence = errors.New("responses: inconsistent output item")

func (d *decoder) start(o *wire.Output, key int, it item) (*outputSlot, error) {
	if d.open == nil {
		d.open = make(map[int]*outputSlot)
	}
	if d.open[key] != nil {
		return nil, errSequence
	}
	slot := &outputSlot{index: len(o.Msg.Content), kind: it.Type, id: it.ID}
	var block ai.Content
	var start ai.EventType
	switch it.Type {
	case "function_call":
		if it.CallID == "" || it.Name == "" {
			return nil, errSequence
		}
		block = ai.ToolCall{ID: it.CallID, ItemID: it.ID, Name: it.Name, Namespace: it.Namespace, Arguments: slot.args.Append(it.Arguments)}
		start = ai.EventToolCallStart
	case "message":
		block = ai.TextContent{TextSignature: it.ID}
		start = ai.EventTextStart
	case "reasoning":
		block = ai.ThinkingContent{}
		start = ai.EventThinkingStart
	default:
		return nil, nil
	}
	d.open[key] = slot
	o.Msg.Content = append(o.Msg.Content, block)
	return slot, o.EmitAt(start, slot.index, "")
}

func (s *outputSlot) delta(o *wire.Output, kind, fragment string, replace bool) error {
	if s == nil || s.kind != kind {
		return errSequence
	}
	var event ai.EventType
	switch b := o.Msg.Content[s.index].(type) {
	case ai.ToolCall:
		if replace {
			b.Arguments, fragment = s.args.Replace(fragment)
		} else {
			b.Arguments = s.args.Append(fragment)
		}
		o.Msg.Content[s.index] = b
		event = ai.EventToolCallDelta
	case ai.TextContent:
		s.text.WriteString(fragment)
		b.Text = s.text.String()
		o.Msg.Content[s.index] = b
		event = ai.EventTextDelta
	case ai.ThinkingContent:
		s.text.WriteString(fragment)
		b.Thinking = s.text.String()
		o.Msg.Content[s.index] = b
		event = ai.EventThinkingDelta
	}
	if fragment == "" {
		return nil
	}
	return o.EmitAt(event, s.index, fragment)
}

// Some compatible endpoints start a text block with its first delta.
// Tool arguments always require an identified call.
func (d *decoder) textDelta(o *wire.Output, key int, kind, id, fragment string) error {
	s := d.open[key]
	if s == nil {
		var err error
		s, err = d.start(o, key, item{Type: kind, ID: id})
		if err != nil {
			return err
		}
	}
	return s.delta(o, kind, fragment, false)
}

func (d *decoder) end(o *wire.Output, key int, it item) error {
	s := d.open[key]
	if s == nil {
		// Some servers send a complete item without an added event.
		var err error
		s, err = d.start(o, key, it)
		if err != nil || s == nil {
			return err
		}
	}
	if s.kind != it.Type || (it.ID != "" && s.id != "" && it.ID != s.id) {
		return errSequence
	}
	delete(d.open, key)
	var end ai.EventType
	switch b := o.Msg.Content[s.index].(type) {
	case ai.ToolCall:
		if (it.CallID != "" && it.CallID != b.ID) || (it.Name != "" && it.Name != b.Name) {
			return errSequence
		}
		if it.Arguments != "" {
			s.args.Replace(it.Arguments)
		}
		if it.ID != "" {
			b.ItemID = it.ID
		}
		if it.Namespace != "" {
			b.Namespace = it.Namespace
		}
		o.Msg.Content[s.index] = s.args.Finish(b)
		end = ai.EventToolCallEnd
	case ai.TextContent:
		if len(it.Content) > 0 {
			var text strings.Builder
			for _, part := range it.Content {
				text.WriteString(part.Text)
				text.WriteString(part.Refusal)
			}
			b.Text = text.String()
		}
		if it.ID != "" {
			b.TextSignature = it.ID
		}
		o.Msg.Content[s.index] = b
		end = ai.EventTextEnd
	case ai.ThinkingContent:
		if len(it.Summary) > 0 {
			var text strings.Builder
			for _, part := range it.Summary {
				text.WriteString(part.Text)
			}
			b.Thinking = text.String()
		}
		b.ThinkingSignature = it.Encrypted
		o.Msg.Content[s.index] = b
		end = ai.EventThinkingEnd
	}
	return o.EmitAt(end, s.index, "")
}

func (d *decoder) accept(o *wire.Output, data []byte) error {
	var e struct {
		Type        string
		OutputIndex *int   `json:"output_index"`
		ItemID      string `json:"item_id"`
		Arguments   string
		Delta       string
		Item        item
		Response    struct {
			ID, Model, Status string
			Details           struct{ Reason string } `json:"incomplete_details"`
			Usage             struct {
				Input  int `json:"input_tokens"`
				Output int `json:"output_tokens"`
				Total  int `json:"total_tokens"`
				In     struct {
					Cached  int `json:"cached_tokens"`
					Written int `json:"cache_write_tokens"`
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
	// Legacy sequential endpoints omit the index. Never alias those events
	// with an explicitly numbered item.
	key := -1
	if e.OutputIndex != nil {
		key = *e.OutputIndex
		if key < 0 {
			return errSequence
		}
	}
	slot := d.open[key]
	if slot != nil && slot.id != "" && e.ItemID != "" && slot.id != e.ItemID {
		return errSequence
	}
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
		_, err := d.start(o, key, e.Item)
		return err
	case "response.output_text.delta", "response.refusal.delta":
		return d.textDelta(o, key, "message", e.ItemID, e.Delta)
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		return d.textDelta(o, key, "reasoning", e.ItemID, e.Delta)
	case "response.function_call_arguments.delta":
		return slot.delta(o, "function_call", e.Delta, false)
	case "response.function_call_arguments.done":
		return slot.delta(o, "function_call", e.Arguments, true)
	case "response.output_item.done":
		return d.end(o, key, e.Item)
	case "response.completed", "response.done", "response.incomplete":
		u := r.Usage
		if u.Total == 0 {
			u.Total = u.Input + u.Output
		}
		o.Msg.Usage = ai.Usage{
			Input:       max(0, u.Input-u.In.Cached-u.In.Written),
			CacheRead:   u.In.Cached,
			CacheWrite:  u.In.Written,
			Output:      u.Output,
			Reasoning:   u.Out.Reasoning,
			TotalTokens: u.Total,
		}
		if e.Type == "response.incomplete" || r.Status == "incomplete" {
			if r.Details.Reason != "max_output_tokens" {
				return o.Failure(data)
			}
			return o.Finish(ai.StopReasonLength)
		}
		if r.Status != "" && r.Status != "completed" {
			return o.Failure(data)
		}
		for _, pending := range d.open {
			if pending.kind == "function_call" {
				return errors.New("responses: stream completed with an unfinished tool call")
			}
		}
		return o.Finish(ai.StopReasonStop)
	}
	return nil
}
