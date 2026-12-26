package wire

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tokove/gi/ai"
)

// Output owns the current block while decoding a sequential protocol.
type Output struct {
	Model   ai.Model
	Msg     ai.AssistantMessage
	yield   func(ai.StreamEvent) bool
	text    strings.Builder
	args    ai.ToolCallArgumentsStream
	active  ai.EventType
	Stopped bool
}

type Decode func(*Output, []byte) error

// Encode may record request-specific metadata on the reply before EventStart.
type Encode func(*Output, ai.Context, ai.StreamOptions) (string, http.Header, any, Decode, error)

func API(encode Encode, simple func(ai.Model, ai.Context, ai.SimpleStreamOptions) ai.StreamOptions) ai.ProviderStreams {
	return APIWithReader(encode, simple, ReadSSE)
}

// Reader delivers complete JSON events and treats io.EOF from fn as termination.
type Reader func(context.Context, io.Reader, ai.Model, ai.StreamOptions, func([]byte) error) error

// APIWithReader supports protocols with non-SSE framing.
func APIWithReader(encode Encode, simple func(ai.Model, ai.Context, ai.SimpleStreamOptions) ai.StreamOptions, read Reader) ai.ProviderStreams {
	raw := func(ctx context.Context, m ai.Model, in ai.Context, opts ai.StreamOptions) ai.EventStream {
		return ai.NewEventStream(func(y func(ai.StreamEvent) bool) {
			o := &Output{
				Model: m,
				Msg: ai.AssistantMessage{
					Model:     m.ID,
					API:       m.API,
					Provider:  m.Provider,
					Timestamp: time.Now().UnixMilli(),
				},
				yield: y,
			}
			err := o.run(ctx, in, opts, encode, read)
			if errors.Is(err, ErrStopped) {
				return
			}
			if err != nil {
				if ctx.Err() != nil {
					err = ctx.Err()
				}
				o.Msg.Content = slices.DeleteFunc(o.Msg.Content, func(b ai.Content) bool {
					_, ok := b.(ai.ToolCall)
					return ok
				})
				y(ai.ErrorEvent(o.Msg, err))
				return
			}
			y(ai.StreamEvent{Type: ai.EventDone, Message: o.Msg})
		})
	}
	streamSimple := func(ctx context.Context, m ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.EventStream {
		switch opts.ToolChoice {
		case "", ai.ToolChoiceAuto, ai.ToolChoiceNone:
		default:
			return ai.NewEventStream(func(yield func(ai.StreamEvent) bool) {
				msg := ai.AssistantMessage{Model: m.ID, API: m.API, Provider: m.Provider}
				yield(ai.ErrorEvent(msg, errors.New("ai: invalid portable tool choice")))
			})
		}
		return raw(ctx, m, in, simple(m, in, opts))
	}
	return ai.ProviderStreams{Stream: raw, StreamSimple: streamSimple}
}

func (o *Output) run(ctx context.Context, in ai.Context, opts ai.StreamOptions, encode Encode, read Reader) error {
	endpoint, h, params, decode, err := encode(o, in, opts)
	if err != nil {
		return err
	}
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	r, err := Post(ctx, o.Model, endpoint, body, h, opts)
	if err != nil {
		return err
	}
	defer r.Close()
	if !o.yield(ai.StreamEvent{Type: ai.EventStart, Message: o.Msg, Partial: o.Msg}) {
		return ErrStopped
	}
	if err := read(ctx, r, o.Model, opts, func(data []byte) error {
		if string(data) == "[DONE]" {
			return io.EOF
		}
		if !json.Valid(data) {
			return errors.New("ai: invalid stream JSON")
		}
		if err := decode(o, data); err != nil {
			return err
		}
		if o.Stopped {
			return io.EOF
		}
		return nil
	}); err != nil {
		return err
	}
	if o.Msg.StopReason == "" {
		return io.ErrUnexpectedEOF
	}
	if err := o.End(); err != nil {
		return err
	}
	if o.Msg.Usage.Cost == (ai.UsageCost{}) {
		o.Msg.Usage.Cost = ai.CalculateCost(o.Model, o.Msg.Usage)
	}
	return ctx.Err()
}

// splitSSELines recognizes CR, LF and CRLF. A CR ends the line immediately,
// even if the server keeps the connection open before sending the next byte.
func splitSSELines() bufio.SplitFunc {
	skipLF := false
	scanned := 0
	return func(data []byte, atEOF bool) (int, []byte, error) {
		start := 0
		if skipLF && len(data) > 0 && data[0] == '\n' {
			start = 1
		}
		// Scanner may present a growing partial line across many reads.
		for i := max(start, scanned); i < len(data); i++ {
			if data[i] == '\r' || data[i] == '\n' {
				skipLF = data[i] == '\r'
				scanned = 0
				return i + 1, data[start:i], nil
			}
		}
		scanned = len(data)
		if atEOF && len(data) > start {
			return len(data), data[start:], nil
		}
		return 0, nil, nil
	}
}

// ReadSSE passes data events to fn, including the final event at clean EOF.
// io.EOF from fn is an explicit protocol terminator. Callers still check
// that a terminal status was received.
func ReadSSE(ctx context.Context, r io.Reader, model ai.Model, opts ai.StreamOptions, fn func([]byte) error) error {
	const limit = 8 << 20
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 4096), limit)
	scan.Split(splitSSELines())
	var data []byte
	for {
		more := scan.Scan()
		if !more {
			// A transport error must not turn buffered data into a successful reply.
			if err := scan.Err(); err != nil || len(data) == 0 {
				return err
			}
		} else if line := scan.Text(); line != "" {
			if v, ok := strings.CutPrefix(line, "data:"); ok {
				if len(data) > 0 {
					data = append(data, '\n')
				}
				data = append(data, strings.TrimPrefix(v, " ")...)
				if len(data) > limit {
					return errors.New("ai: event too large")
				}
			}
			continue
		}
		if len(data) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if hook := opts.OnProviderStreamEvent; hook != nil && string(bytes.TrimSpace(data)) != "[DONE]" {
			var event map[string]any
			dec := json.NewDecoder(bytes.NewReader(data))
			dec.UseNumber()
			if !json.Valid(data) || dec.Decode(&event) != nil || event == nil {
				return errors.New("ai: invalid stream JSON event")
			}
			if err := hook(ctx, event, model); err != nil {
				return fmt.Errorf("ai: provider stream event: %w", err)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		err := fn(data)
		data = data[:0]
		if err == io.EOF {
			return nil
		}
		if err != nil || !more {
			return err
		}
	}
}

func (o *Output) emit(kind ai.EventType, delta string) error {
	return o.EmitAt(kind, len(o.Msg.Content)-1, delta)
}

// EmitAt publishes an immutable update for an interleaved content block.
func (o *Output) EmitAt(kind ai.EventType, i int, delta string) error {
	p := o.Msg
	p.Content = slices.Clone(o.Msg.Content)
	if !o.yield(ai.StreamEvent{Type: kind, ContentIndex: i, Delta: delta, Block: p.Content[i], Partial: p}) {
		return ErrStopped
	}
	return nil
}

func (o *Output) Text(text string, thinking bool, signature string) error {
	kind, start := ai.EventTextDelta, ai.EventTextStart
	var initial ai.Content = ai.TextContent{}
	if thinking {
		kind, start = ai.EventThinkingDelta, ai.EventThinkingStart
		initial = ai.ThinkingContent{}
	}
	if o.active != kind {
		if err := o.End(); err != nil {
			return err
		}
		o.Msg.Content = append(o.Msg.Content, initial)
		o.active = kind
		if err := o.emit(start, ""); err != nil {
			return err
		}
	}
	i := len(o.Msg.Content) - 1
	o.text.WriteString(text)
	if thinking {
		b := o.Msg.Content[i].(ai.ThinkingContent)
		b.Thinking = o.text.String()
		b.ThinkingSignature += signature
		o.Msg.Content[i] = b
	} else {
		b := o.Msg.Content[i].(ai.TextContent)
		b.Text = o.text.String()
		b.TextSignature += signature
		o.Msg.Content[i] = b
	}
	if text == "" {
		return nil
	}
	return o.emit(kind, text)
}

func (o *Output) StartCall(call ai.ToolCall) error {
	if err := o.End(); err != nil {
		return err
	}
	if call.ID == "" || call.Name == "" {
		return errors.New("incomplete tool call")
	}
	o.active = ai.EventToolCallDelta
	call.Arguments = json.RawMessage("{}")
	o.Msg.Content = append(o.Msg.Content, call)
	return o.emit(ai.EventToolCallStart, "")
}

func (o *Output) Arguments(delta string) error {
	if o.active != ai.EventToolCallDelta {
		return errors.New("unexpected tool arguments")
	}
	i := len(o.Msg.Content) - 1
	b := o.Msg.Content[i].(ai.ToolCall)
	b.Arguments = o.args.Append(delta)
	o.Msg.Content[i] = b
	return o.emit(ai.EventToolCallDelta, delta)
}

func (o *Output) End() error {
	if o.active == "" {
		return nil
	}
	end := ai.EventTextEnd
	switch o.active {
	case ai.EventThinkingDelta:
		end = ai.EventThinkingEnd
	case ai.EventToolCallDelta:
		end = ai.EventToolCallEnd
		i := len(o.Msg.Content) - 1
		o.Msg.Content[i] = o.args.Finish(o.Msg.Content[i].(ai.ToolCall))
		o.args = ai.ToolCallArgumentsStream{}
	}
	o.active = ""
	o.text.Reset()
	return o.emit(end, "")
}

func (o *Output) Finish(reason ai.StopReason) error {
	if err := o.End(); err != nil {
		return err
	}
	if reason == ai.StopReasonStop {
		for _, v := range o.Msg.Content {
			if _, ok := v.(ai.ToolCall); ok {
				reason = ai.StopReasonToolUse
				break
			}
		}
	}
	o.Msg.StopReason = reason
	o.Stopped = true
	return nil
}

func (o *Output) Failure(data []byte) error {
	if OverflowResponse(o.Model.Provider, data) {
		return ai.ErrContextOverflow
	}
	return fmt.Errorf("ai: %s stream failed", o.Model.API)
}

// ThinkingLevel returns the requested portable level before provider mapping.
func ThinkingLevel(opts ai.SimpleStreamOptions) ai.ThinkingLevel {
	level := opts.Reasoning
	if level == "" && opts.Thinking != nil && *opts.Thinking {
		level = ai.ThinkingHigh
	}
	return level
}

// Reasoning translates portable effort and lets a model override the level.
func Reasoning(m ai.Model, opts ai.SimpleStreamOptions) (string, int) {
	level := ai.ClampThinkingLevel(m, ThinkingLevel(opts))
	if level == ai.ThinkingOff {
		return "", 0
	}
	effort := string(level)
	if name, ok := m.ThinkingLevelMap[level]; ok && name != "" {
		effort = name
	}
	if level == ai.ThinkingXHigh || level == ai.ThinkingMax {
		level = ai.ThinkingHigh
	}
	budget := opts.ThinkingBudgets[level]
	if budget <= 0 {
		switch level {
		case ai.ThinkingMinimal:
			budget = 1024
		case ai.ThinkingLow:
			budget = 2048
		case ai.ThinkingMedium:
			budget = 8192
		default:
			budget = 16384
		}
	}
	return effort, budget
}

// OpenAIPromptCacheKey returns the first 64 Unicode code points of a
// session ID, or no key when prompt caching is disabled.
func OpenAIPromptCacheKey(id string, retention ai.CacheRetention) string {
	if retention == ai.CacheNone {
		return ""
	}
	const limit = 64
	if len(id) <= limit {
		return id
	}
	n := 0
	for i := range id {
		if n == limit {
			return id[:i]
		}
		n++
	}
	return id
}

// ToolID keeps portable IDs unchanged. Other IDs get a deterministic,
// bounded alias that can be applied to the corresponding result as well.
func ToolID(id string) string {
	if id != "" && len(id) <= 64 && strings.IndexFunc(id, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-')
	}) < 0 {
		return id
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
}
