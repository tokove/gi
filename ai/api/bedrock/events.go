package bedrock

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/internal/wire"
)

func (d *decoder) read(ctx context.Context, r io.Reader, m ai.Model, opts ai.StreamOptions, fn func([]byte) error) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		kind, payload, err := readFrame(r)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !json.Valid(payload) {
			return errFrame
		}
		if hook := opts.OnProviderStreamEvent; hook != nil {
			var event object
			dec := json.NewDecoder(bytes.NewReader(payload))
			dec.UseNumber()
			if err := dec.Decode(&event); err != nil {
				return err
			}
			if err := hook(ctx, object{kind: event}, m); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		d.kind = kind
		if err := fn(payload); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

type decoder struct {
	kind     string
	blocks   wire.Blocks
	redacted map[int][]byte
}

func (d *decoder) decode(o *wire.Output, payload []byte) error {
	var e struct {
		ContentBlockIndex int
		Start             struct {
			ToolUse *struct{ ToolUseID, Name string }
		}
		Delta struct {
			Text             *string
			ToolUse          *struct{ Input string }
			ReasoningContent *struct {
				Text, Signature string
				RedactedContent []byte
			}
		}
		StopReason string
		Usage      struct{ InputTokens, OutputTokens, CacheReadInputTokens, CacheWriteInputTokens, TotalTokens int }
	}

	if err := json.Unmarshal(payload, &e); err != nil {
		return err
	}
	i := e.ContentBlockIndex
	switch d.kind {
	case "contentBlockStart":
		if t := e.Start.ToolUse; t != nil {
			return d.blocks.Start(o, i, ai.ToolCall{ID: t.ToolUseID, Name: t.Name})
		}
	case "contentBlockDelta":
		switch v := e.Delta; {
		case v.Text != nil:
			if d.blocks[i] == nil {
				if err := d.blocks.Start(o, i, ai.TextContent{}); err != nil {
					return err
				}
			}
			return d.blocks.Delta(o, i, ai.EventTextDelta, *v.Text, "")
		case v.ToolUse != nil:
			return d.blocks.Delta(o, i, ai.EventToolCallDelta, v.ToolUse.Input, "")
		case v.ReasoningContent != nil:
			t := v.ReasoningContent
			if d.blocks[i] == nil {
				if err := d.blocks.Start(o, i, ai.ThinkingContent{Redacted: t.RedactedContent != nil}); err != nil {
					return err
				}
			}
			if t.RedactedContent != nil {
				d.redacted[i] = append(d.redacted[i], t.RedactedContent...)
			}
			return d.blocks.Delta(o, i, ai.EventThinkingDelta, t.Text, t.Signature)
		}
	case "contentBlockStop":
		var final ai.Content
		if b, ok := d.redacted[i]; ok {
			final = ai.ThinkingContent{Redacted: true, ThinkingSignature: base64.StdEncoding.EncodeToString(b)}
			delete(d.redacted, i)
		}
		if d.blocks[i] != nil {
			return d.blocks.End(o, i, final)
		}
	case "messageStop":
		if len(d.blocks) > 0 {
			return io.ErrUnexpectedEOF
		}
		var reason ai.StopReason
		switch e.StopReason {
		case "end_turn", "stop_sequence":
			reason = ai.StopReasonStop
		case "max_tokens", "model_context_window_exceeded":
			reason = ai.StopReasonLength
		case "tool_use":
			reason = ai.StopReasonToolUse
		default:
			return o.Failure(payload)
		}
		if err := o.Finish(reason); err != nil {
			return err
		}
		// Bedrock sends billing metadata after messageStop.
		o.Stopped = false
	case "metadata":
		u := e.Usage
		if u.TotalTokens == 0 {
			u.TotalTokens = u.InputTokens + u.OutputTokens
		}
		o.Msg.Usage = ai.Usage{Input: u.InputTokens, Output: u.OutputTokens, CacheRead: u.CacheReadInputTokens, CacheWrite: u.CacheWriteInputTokens, TotalTokens: u.TotalTokens}
		o.Stopped = true
	}
	return nil
}
