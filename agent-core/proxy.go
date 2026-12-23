package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tokove/gi/ai"
)

// ProxyStreamOptions targets a trusted server that resolves the model and
// supplies provider credentials. Headers are explicit upstream request
// overrides. APIKey, model headers and native protocol options stay local.
// SamplingOverrides merges onto StreamOptions.SamplingParams by key.
type ProxyStreamOptions struct {
	ai.SimpleStreamOptions
	ProxyURL  string
	AuthToken string
	// SamplingOverrides overrides matching keys in StreamOptions.SamplingParams
	// for the proxy request without mutating either map.
	SamplingOverrides   ai.SamplingParams
	Metadata            map[string]any
	Transport           string
	DisableContinuation bool
}

// StreamProxy streams a Pi proxy response from POST /api/stream. The request
// starts on iteration. Cancel ctx or stop iterating to close the connection.
// Treat the input and options as immutable until consumption finishes.
func StreamProxy(ctx context.Context, model ai.Model, input ai.Context, opts ProxyStreamOptions) ai.EventStream {
	return ai.NewEventStream(func(yield func(ai.StreamEvent) bool) {
		state := proxyStream{message: ai.AssistantMessage{Model: model.ID, Provider: model.Provider, API: model.API, Timestamp: time.Now().UnixMilli()}}
		if err := state.read(ctx, model, input, opts, yield); err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			yield(ai.ErrorEvent(state.message, err))
		}
	})
}

type proxyStream struct {
	message ai.AssistantMessage
	started bool
	open    map[int]*proxyBlock
}

type proxyBlock struct {
	text strings.Builder
	args ai.ToolCallArgumentsStream
}

func (s *proxyStream) read(ctx context.Context, model ai.Model, input ai.Context, opts ProxyStreamOptions, yield func(ai.StreamEvent) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	body, err := proxyRequest(model, input, opts)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(opts.ProxyURL, "/")+"/api/stream", bytes.NewReader(body))
	if err != nil {
		return errors.New("agent: invalid proxy URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+opts.AuthToken)
	client := opts.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("agent: proxy request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("agent: proxy HTTP %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		payload, ok := bytes.CutPrefix(scanner.Bytes(), []byte("data:"))
		if !ok || len(bytes.TrimSpace(payload)) == 0 {
			continue
		}
		var p proxyEvent
		if json.Unmarshal(payload, &p) != nil {
			return errors.New("agent: invalid proxy event")
		}
		e, err := s.apply(p)
		if err != nil {
			return err
		}
		if !yield(e) || e.Type == ai.EventDone || e.Type == ai.EventError {
			return nil
		}
	}
	if scanner.Err() != nil {
		return errors.New("agent: failed reading proxy stream")
	}
	return errors.New("agent: proxy closed before terminal event")
}

type proxyEvent struct {
	Type                                  ai.EventType
	ContentIndex                          *int
	Delta, ContentSignature, ID, ToolName string
	ToolCall                              ai.ToolCall
	Reason                                ai.StopReason
	Usage                                 ai.Usage
	ProviderThinkingLevel                 string
	ErrorMessage                          string
}

var errProxySequence = errors.New("agent: invalid proxy event sequence")

func (s *proxyStream) apply(p proxyEvent) (ai.StreamEvent, error) {
	e := ai.StreamEvent{Type: p.Type}
	m := &s.message
	if !s.started && p.Type != ai.EventStart && p.Type != ai.EventError {
		return e, errProxySequence
	}
	switch p.Type {
	case ai.EventStart:
		if s.started {
			return e, errProxySequence
		}
		s.started = true
		s.open = make(map[int]*proxyBlock)
		e.Message = *m
	case ai.EventError, ai.EventDone:
		m.ProviderThinkingLevel = p.ProviderThinkingLevel
		m.Usage = p.Usage
		if p.Type == ai.EventError {
			if p.Reason == ai.StopReasonAborted {
				return ai.ErrorEvent(*m, context.Canceled), nil
			}
			if p.ErrorMessage == "" {
				p.ErrorMessage = "agent: proxy stream failed"
			}
			return ai.ErrorEvent(*m, errors.New(p.ErrorMessage)), nil
		}
		if (p.Reason != ai.StopReasonStop && p.Reason != ai.StopReasonToolUse && p.Reason != ai.StopReasonLength) || len(s.open) != 0 {
			return e, errProxySequence
		}
		m.StopReason = p.Reason
		e.Message = *m
		return e, nil
	default:
		if p.ContentIndex == nil {
			return e, errProxySequence
		}
		e.ContentIndex = *p.ContentIndex
		if err := s.updateBlock(p, &e); err != nil {
			return e, err
		}
	}
	e.Partial = *m
	e.Partial.Content = slices.Clone(m.Content)
	return e, nil
}

func (s *proxyStream) updateBlock(p proxyEvent, e *ai.StreamEvent) error {
	i := e.ContentIndex
	m := &s.message
	if p.Type == ai.EventTextStart || p.Type == ai.EventThinkingStart || p.Type == ai.EventToolCallStart {
		if i != len(m.Content) {
			return errProxySequence
		}
		var block ai.Content
		switch p.Type {
		case ai.EventTextStart:
			block = ai.TextContent{}
		case ai.EventThinkingStart:
			block = ai.ThinkingContent{}
		case ai.EventToolCallStart:
			block = ai.ToolCall{ID: p.ID, Name: p.ToolName, Arguments: json.RawMessage("{}")}
		}
		m.Content = append(m.Content, block)
		s.open[i] = &proxyBlock{}
		return nil
	}
	b := s.open[i]
	if b == nil {
		return errProxySequence
	}
	switch c := m.Content[i].(type) {
	case ai.TextContent:
		switch p.Type {
		case ai.EventTextDelta:
			b.text.WriteString(p.Delta)
			c.Text = b.text.String()
		case ai.EventTextEnd:
			c.TextSignature = p.ContentSignature
			e.Block = c
		default:
			return errProxySequence
		}
		m.Content[i] = c
	case ai.ThinkingContent:
		switch p.Type {
		case ai.EventThinkingDelta:
			b.text.WriteString(p.Delta)
			c.Thinking = b.text.String()
		case ai.EventThinkingEnd:
			c.ThinkingSignature = p.ContentSignature
			e.Block = c
		default:
			return errProxySequence
		}
		m.Content[i] = c
	case ai.ToolCall:
		switch p.Type {
		case ai.EventToolCallDelta:
			c.Arguments = b.args.Append(p.Delta)
		case ai.EventToolCallEnd:
			c = p.ToolCall
			if c.ID == "" || c.Name == "" || len(c.Arguments) == 0 {
				return errProxySequence
			}
			e.Block = c
		default:
			return errProxySequence
		}
		m.Content[i] = c
	default:
		return errProxySequence
	}
	if e.Block != nil {
		delete(s.open, i)
	} else {
		e.Delta = p.Delta
	}
	return nil
}
