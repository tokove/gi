package mistralconversations

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

type call struct {
	position int
	args     ai.ToolCallArgumentsStream
}

type decoder struct {
	calls map[string]*call
	order []*call
}

type toolDelta struct {
	Index    *int
	ID       string
	Function struct {
		Name      string
		Arguments json.RawMessage
	}
}

type usage struct {
	Prompt        int `json:"prompt_tokens"`
	Output        int `json:"completion_tokens"`
	Total         int `json:"total_tokens"`
	Cached        int `json:"num_cached_tokens"`
	PromptDetails struct {
		Cached *int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	TokenDetails struct {
		Cached *int `json:"cached_tokens"`
	} `json:"prompt_token_details"`
}

func (u usage) normalize() ai.Usage {
	cached := u.Cached
	if u.PromptDetails.Cached != nil {
		cached = *u.PromptDetails.Cached
	} else if u.TokenDetails.Cached != nil {
		cached = *u.TokenDetails.Cached
	}
	cached = max(0, min(u.Prompt, cached))
	if u.Total == 0 {
		u.Total = u.Prompt + u.Output
	}
	return ai.Usage{Input: u.Prompt - cached, CacheRead: cached, Output: u.Output, TotalTokens: u.Total}
}

func (d *decoder) accept(o *wire.Output, data []byte) error {
	var event struct {
		ID, Model string
		Error     *json.RawMessage
		Usage     *usage
		Choices   []struct {
			Index int
			Delta struct {
				Content json.RawMessage
				Calls   []toolDelta `json:"tool_calls"`
			}
			Finish string `json:"finish_reason"`
		}
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return err
	}
	if event.Error != nil {
		return o.Failure(data)
	}
	if event.ID != "" {
		o.Msg.ResponseID = event.ID
	}
	if event.Model != "" {
		o.Msg.ResponseModel = event.Model
	}
	if event.Usage != nil {
		o.Msg.Usage = event.Usage.normalize()
	}
	for _, choice := range event.Choices {
		if choice.Index != 0 {
			continue
		}
		if err := contentDelta(o, choice.Delta.Content); err != nil {
			return err
		}
		for _, delta := range choice.Delta.Calls {
			if err := d.toolDelta(o, delta); err != nil {
				return err
			}
		}
		if choice.Finish == "" {
			continue
		}
		reason := ai.StopReasonStop
		switch choice.Finish {
		case "stop":
		case "length", "model_length":
			reason = ai.StopReasonLength
		case "tool_calls":
			if len(d.order) == 0 {
				return errors.New("mistral: missing tool call")
			}
			reason = ai.StopReasonToolUse
		case "error":
			o.Msg.ErrorMessage = "Provider stopped with: error"
			return errors.New(o.Msg.ErrorMessage)
		default:
			return o.Failure(data)
		}
		if err := o.End(); err != nil {
			return err
		}
		for _, c := range d.order {
			b := o.Msg.Content[c.position].(ai.ToolCall)
			if b.Name == "" {
				return errors.New("mistral: missing function name")
			}
			o.Msg.Content[c.position] = c.args.Finish(b)
			if err := o.EmitAt(ai.EventToolCallEnd, c.position, ""); err != nil {
				return err
			}
		}
		return o.Finish(reason)
	}
	return nil
}

func contentDelta(o *wire.Output, data json.RawMessage) error {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	if data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		if text == "" {
			return nil
		}
		return o.Text(text, false, "")
	}
	var chunks []struct {
		Type, Text string
		Thinking   []struct{ Text string }
	}
	if err := json.Unmarshal(data, &chunks); err != nil {
		return err
	}
	for _, c := range chunks {
		switch c.Type {
		case "text":
			if c.Text == "" {
				continue
			}
			if err := o.Text(c.Text, false, ""); err != nil {
				return err
			}
		case "thinking":
			var b strings.Builder
			for _, p := range c.Thinking {
				b.WriteString(p.Text)
			}
			if b.Len() == 0 {
				continue
			}
			if err := o.Text(b.String(), true, ""); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *decoder) toolDelta(o *wire.Output, t toolDelta) error {
	if err := o.End(); err != nil {
		return err
	}
	key := "id:" + t.ID
	if t.Index != nil {
		key = "index:" + strconv.Itoa(*t.Index)
	}
	c := d.calls[key]
	if c == nil {
		id := t.ID
		if id == "" || id == "null" {
			id = fmt.Sprintf("gi%07d", len(d.order))
		}
		c = &call{position: len(o.Msg.Content)}
		d.calls[key] = c
		d.order = append(d.order, c)
		o.Msg.Content = append(o.Msg.Content, ai.ToolCall{ID: id, Name: t.Function.Name, Arguments: json.RawMessage("{}")})
		if err := o.EmitAt(ai.EventToolCallStart, c.position, ""); err != nil {
			return err
		}
	}
	raw := t.Function.Arguments
	var delta string
	if len(raw) > 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &delta); err != nil {
			return err
		}
	} else if string(raw) != "null" {
		delta = string(raw)
	}
	b := o.Msg.Content[c.position].(ai.ToolCall)
	if b.Name == "" {
		b.Name = t.Function.Name
	}
	b.Arguments = c.args.Append(delta)
	o.Msg.Content[c.position] = b
	return o.EmitAt(ai.EventToolCallDelta, c.position, delta)
}
