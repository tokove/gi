package wire

import (
	"errors"
	"strings"

	"github.com/tokove/gi/ai"
)

// Blocks maps a protocol's open step IDs to immutable event snapshots.
type Blocks map[int]*block
type block struct {
	pos     int
	text    strings.Builder
	args    ai.ToolCallArgumentsStream
	hasArgs bool
}

func (b Blocks) Start(o *Output, id int, c ai.Content) error {
	if id < 0 || b[id] != nil {
		return errors.New("ai: invalid stream block index")
	}
	var kind ai.EventType
	switch v := c.(type) {
	case ai.TextContent:
		kind = ai.EventTextStart
	case ai.ThinkingContent:
		kind = ai.EventThinkingStart
	case ai.ToolCall:
		if v.ID == "" || v.Name == "" {
			return errors.New("ai: incomplete tool call")
		}
		if len(v.Arguments) == 0 {
			v.Arguments = []byte("{}")
			c = v
		}
		kind = ai.EventToolCallStart
	default:
		return errors.New("ai: unknown stream block")
	}
	i := len(o.Msg.Content)
	b[id] = &block{pos: i}
	o.Msg.Content = append(o.Msg.Content, c)
	return o.EmitAt(kind, i, "")
}
func (b Blocks) Delta(o *Output, id int, kind ai.EventType, s, signature string) error {
	p := b[id]
	if p == nil {
		return errors.New("ai: missing stream block")
	}
	mismatch := errors.New("ai: unexpected stream delta")
	switch v := o.Msg.Content[p.pos].(type) {
	case ai.TextContent:
		if kind != ai.EventTextDelta {
			return mismatch
		}
		p.text.WriteString(s)
		v.Text = p.text.String()
		v.TextSignature += signature
		o.Msg.Content[p.pos] = v
	case ai.ThinkingContent:
		if kind != ai.EventThinkingDelta {
			return mismatch
		}
		p.text.WriteString(s)
		v.Thinking = p.text.String()
		v.ThinkingSignature += signature
		o.Msg.Content[p.pos] = v
	case ai.ToolCall:
		if kind != ai.EventToolCallDelta {
			return mismatch
		}
		p.hasArgs = true
		v.Arguments = p.args.Append(s)
		o.Msg.Content[p.pos] = v
	}
	if s == "" {
		return nil
	}
	return o.EmitAt(kind, p.pos, s)
}
func (b Blocks) End(o *Output, id int, final ai.Content) error {
	p := b[id]
	if p == nil {
		return errors.New("ai: unexpected stream block end")
	}
	delete(b, id)
	var kind ai.EventType
	valid := false
	switch v := o.Msg.Content[p.pos].(type) {
	case ai.TextContent:
		kind = ai.EventTextEnd
		_, valid = final.(ai.TextContent)
	case ai.ThinkingContent:
		kind = ai.EventThinkingEnd
		_, valid = final.(ai.ThinkingContent)
	case ai.ToolCall:
		kind = ai.EventToolCallEnd
		if c, ok := final.(ai.ToolCall); ok {
			valid = c.ID == v.ID && c.Name == v.Name && len(c.Arguments) > 0
		}
		if final == nil && p.hasArgs {
			o.Msg.Content[p.pos] = p.args.Finish(v)
		}
	}
	if final != nil {
		if !valid {
			return errors.New("ai: inconsistent final stream block")
		}
		o.Msg.Content[p.pos] = final
	}
	return o.EmitAt(kind, p.pos, "")
}
