package openaicompletions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

type toolDelta struct {
	Index    int
	ID       string
	Function struct{ Name, Arguments string }
}

type chunk struct {
	ID, Model string
	Error     *json.RawMessage
	Choices   []struct {
		Index int
		Usage *chunkUsage
		Delta struct {
			Content            string
			Reasoning          string      `json:"reasoning_content"`
			AlternateReasoning string      `json:"reasoning"`
			ToolCalls          []toolDelta `json:"tool_calls"`
		}
		Finish string `json:"finish_reason"`
	}
	Usage *chunkUsage
}

type chunkUsage struct {
	Prompt        int  `json:"prompt_tokens"`
	Output        int  `json:"completion_tokens"`
	Total         int  `json:"total_tokens"`
	CacheHit      *int `json:"prompt_cache_hit_tokens"`
	Cached        int  `json:"cached_tokens"`
	Reasoning     int  `json:"reasoning_tokens"`
	PromptDetails struct {
		Cached  *int `json:"cached_tokens"`
		Written int  `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
	OutputDetails struct {
		Reasoning *int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

func (raw chunkUsage) normalize(model ai.Model) ai.Usage {
	read := raw.Cached
	if raw.PromptDetails.Cached != nil {
		read = *raw.PromptDetails.Cached
	} else if raw.CacheHit != nil {
		read = *raw.CacheHit
	}
	reasoning := raw.Reasoning
	if raw.OutputDetails.Reasoning != nil {
		reasoning = *raw.OutputDetails.Reasoning
	}
	u := ai.Usage{
		Input:  max(0, raw.Prompt-read-raw.PromptDetails.Written),
		Output: raw.Output, CacheRead: read, CacheWrite: raw.PromptDetails.Written,
		Reasoning: reasoning, TotalTokens: raw.Total,
	}
	if u.TotalTokens == 0 {
		u.TotalTokens = u.Input + u.Output + u.CacheRead + u.CacheWrite
	}
	u.Cost = ai.CalculateCost(model, u)
	return u
}

type pendingCall struct {
	index    int
	id, name string
	args     ai.ToolCallArgumentsStream
}

// Tool argument fragments can be interleaved across calls. Reserve each
// content index on first sight, then finalize calls in that same order.
type responseStream struct {
	model  ai.Model
	yield  func(ai.StreamEvent) bool
	msg    ai.AssistantMessage
	active ai.EventType
	text   strings.Builder
	calls  map[int]*pendingCall
	order  []*pendingCall
}

// read consumes data-only SSE. A missing terminal marker is a transport
// failure, even if the connection closed cleanly.
func (s *responseStream) read(ctx context.Context, r io.Reader, opts ai.StreamOptions) error {
	done := false
	err := wire.ReadSSE(ctx, r, s.model, opts, func(payload []byte) error {
		if strings.TrimSpace(string(payload)) == "[DONE]" {
			done = true
			return io.EOF
		}
		var c chunk
		if err := json.Unmarshal(payload, &c); err != nil {
			return errors.New("chat completions: invalid stream JSON")
		}
		if c.Error != nil {
			return wire.StreamFailure(&s.msg, *c.Error)
		}
		return s.accept(c)
	})
	if err != nil {
		return err
	}
	if !done {
		return io.ErrUnexpectedEOF
	}
	return s.finish()
}

func (s *responseStream) accept(c chunk) error {
	if c.ID != "" {
		s.msg.ResponseID = c.ID
	}
	if c.Model != "" {
		s.msg.ResponseModel = c.Model
	}
	if c.Usage != nil {
		s.msg.Usage = c.Usage.normalize(s.model)
	}
	for _, choice := range c.Choices {
		if choice.Index != 0 {
			continue
		}
		if c.Usage == nil && choice.Usage != nil {
			s.msg.Usage = choice.Usage.normalize(s.model)
		}
		d := choice.Delta
		if s.msg.StopReason != "" {
			return errors.New("chat completions: unexpected choice after finish")
		}
		if d.Reasoning == "" {
			d.Reasoning = d.AlternateReasoning
		}
		if d.Reasoning != "" {
			if err := s.appendText(ai.EventThinkingDelta, d.Reasoning); err != nil {
				return err
			}
		}
		if d.Content != "" {
			if err := s.appendText(ai.EventTextDelta, d.Content); err != nil {
				return err
			}
		}
		for _, call := range d.ToolCalls {
			if err := s.appendCall(call); err != nil {
				return err
			}
		}
		switch choice.Finish {
		case "":
		case "stop", "end":
			s.msg.StopReason = ai.StopReasonStop
		case "length":
			s.msg.StopReason = ai.StopReasonLength
		case "model_context_window_exceeded", "context_length_exceeded":
			return ai.ErrContextOverflow
		case "tool_calls", "function_call":
			s.msg.StopReason = ai.StopReasonToolUse
		case "error", "network_error", "content_filter":
			s.msg.ErrorMessage = "Provider finish_reason: " + choice.Finish
			return errors.New(s.msg.ErrorMessage)
		default:
			return errors.New("chat completions: unsupported finish reason")
		}
	}
	return nil
}

func (s *responseStream) emit(kind ai.EventType, index int, delta string, block ai.Content) error {
	// The slice must outlive subsequent mutations to pending tool calls.
	// Builder.String shares an immutable prefix, so text snapshots do not copy
	// the full accumulated text for every token.
	partial := s.msg
	partial.Content = slices.Clone(s.msg.Content)
	switch s.active {
	case ai.EventTextDelta:
		partial.Content = append(partial.Content, ai.TextContent{Text: s.text.String()})
	case ai.EventThinkingDelta:
		partial.Content = append(partial.Content, ai.ThinkingContent{Thinking: s.text.String()})
	}
	if !s.yield(ai.StreamEvent{Type: kind, ContentIndex: index, Delta: delta, Block: block, Partial: partial}) {
		return wire.ErrStopped
	}
	return nil
}

func (s *responseStream) appendText(kind ai.EventType, delta string) error {
	if s.active != kind {
		if err := s.endText(); err != nil {
			return err
		}
		start := ai.EventTextStart
		if kind == ai.EventThinkingDelta {
			start = ai.EventThinkingStart
		}
		s.active = kind
		if err := s.emit(start, len(s.msg.Content), "", nil); err != nil {
			return err
		}
	}
	s.text.WriteString(delta)
	return s.emit(kind, len(s.msg.Content), delta, nil)
}

func (s *responseStream) flushText() (ai.EventType, ai.Content) {
	var block ai.Content = ai.TextContent{Text: s.text.String()}
	end := ai.EventTextEnd
	if s.active == ai.EventThinkingDelta {
		block = ai.ThinkingContent{Thinking: s.text.String()}
		end = ai.EventThinkingEnd
	}
	s.msg.Content = append(s.msg.Content, block)
	s.text.Reset()
	s.active = ""
	return end, block
}

func (s *responseStream) endText() error {
	if s.active == "" {
		return nil
	}
	end, block := s.flushText()
	return s.emit(end, len(s.msg.Content)-1, "", block)
}

func (s *responseStream) appendCall(d toolDelta) error {
	if err := s.endText(); err != nil {
		return err
	}
	if s.calls == nil {
		s.calls = make(map[int]*pendingCall)
	}
	c := s.calls[d.Index]
	if c == nil {
		c = &pendingCall{index: len(s.msg.Content)}
		s.calls[d.Index] = c
		s.order = append(s.order, c)
		s.msg.Content = append(s.msg.Content, ai.ToolCall{ID: d.ID, Name: d.Function.Name, Arguments: json.RawMessage("{}")})
		if err := s.emit(ai.EventToolCallStart, c.index, "", ai.ToolCall{ID: d.ID, Name: d.Function.Name}); err != nil {
			return err
		}
	}
	if d.ID != "" {
		c.id = d.ID
	}
	c.name += d.Function.Name
	args := c.args.Append(d.Function.Arguments)
	s.msg.Content[c.index] = ai.ToolCall{ID: c.id, Name: c.name, Arguments: args}
	if d.Function.Arguments == "" {
		return nil
	}
	return s.emit(ai.EventToolCallDelta, c.index, d.Function.Arguments, nil)
}

func (s *responseStream) finish() error {
	if s.msg.StopReason == "" {
		return io.ErrUnexpectedEOF
	}
	if err := s.endText(); err != nil {
		return err
	}
	if s.msg.StopReason == ai.StopReasonToolUse && len(s.order) == 0 {
		return errors.New("chat completions: missing tool call")
	}
	for _, c := range s.order {
		if c.id == "" || c.name == "" {
			return fmt.Errorf("chat completions: incomplete tool call at index %d", c.index)
		}
		block := c.args.Finish(ai.ToolCall{ID: c.id, Name: c.name})
		s.msg.Content[c.index] = block
		if err := s.emit(ai.EventToolCallEnd, c.index, "", block); err != nil {
			return err
		}
	}
	s.yield(ai.StreamEvent{Type: ai.EventDone, Message: s.msg})
	return nil
}
