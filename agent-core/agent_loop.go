package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/tokove/gi/ai"
)

// RunLoop runs a prompt without retaining state. It returns only new
// messages, including completed messages on error. It does not mutate input.
// The caller owns cancellation and may omit emit.
func RunLoop(ctx context.Context, prompts []ai.Message, input Context, cfg LoopConfig, emit EventSink) ([]ai.Message, error) {
	if len(prompts) == 0 {
		return nil, ErrNoMessages
	}
	return executeLoop(ctx, prompts, input, cfg, emit, nil)
}

// ContinueLoop resumes after a user or tool message without replaying
// its events. History and options follow the same rules as RunLoop.
func ContinueLoop(ctx context.Context, input Context, cfg LoopConfig, emit EventSink) ([]ai.Message, error) {
	if err := validateContinue(input.Messages); err != nil {
		return nil, err
	}
	return executeLoop(ctx, nil, input, cfg, emit, nil)
}

func validateContinue(history []ai.Message) error {
	if len(history) > 0 && history[len(history)-1].Role() == "assistant" {
		return ErrAssistantLast
	}
	for _, m := range history {
		if m.Role() != "system" {
			return nil
		}
	}
	return ErrNoMessages
}

func snapshot(c Context) Context {
	c.Messages = slices.Clone(c.Messages)
	c.Tools = slices.Clone(c.Tools)
	return c
}

func poll(fn func() []ai.Message) []ai.Message {
	if fn == nil {
		return nil
	}
	return fn()
}

func thinkingLevel(opts ai.SimpleStreamOptions) ai.ThinkingLevel {
	if opts.Reasoning != "" {
		return opts.Reasoning
	}
	if opts.Thinking != nil && *opts.Thinking {
		return ai.ThinkingHigh
	}
	return ai.ThinkingOff
}

// Explicit request options take precedence over the target provider's defaults.
// Even custom headers can carry credentials.
func (cfg *LoopConfig) setModel(model ai.Model) error {
	if model.Provider != cfg.Model.Provider && (cfg.StreamOptions.APIKey != "" || len(cfg.StreamOptions.Headers) != 0) {
		return errors.New("agent: cannot switch providers with an explicit request API key or headers")
	}
	cfg.Model = model
	return nil
}

func applyUpdate(current *Context, cfg *LoopConfig, update RequestUpdate) error {
	if update.Model != nil {
		if err := cfg.setModel(*update.Model); err != nil {
			return err
		}
	}
	if update.Context != nil {
		*current = snapshot(*update.Context)
	}
	if update.ThinkingLevel != "" {
		cfg.StreamOptions.Reasoning = update.ThinkingLevel
		cfg.StreamOptions.Thinking = nil
	}
	return nil
}

// An attached session can compact the turn before the host prepares a
// request. The host receives a snapshot and cannot mutate the turn base.
type sessionPrepare func(context.Context, *Context, LoopConfig) (RequestUpdate, error)

func (cfg LoopConfig) prepareRequest(ctx context.Context, current Context) (RequestUpdate, error) {
	if cfg.PrepareRequest == nil {
		return RequestUpdate{}, nil
	}
	return cfg.PrepareRequest(ctx, PrepareRequestContext{
		Context: snapshot(current), Model: cfg.Model, ThinkingLevel: thinkingLevel(cfg.StreamOptions),
	})
}

func executeLoop(ctx context.Context, prompts []ai.Message, input Context, cfg LoopConfig, emit EventSink, prepare sessionPrepare) (added []ai.Message, err error) {
	if cfg.Stream == nil {
		return nil, ErrMissingStream
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if emit == nil {
		emit = func(Event) {}
	}
	current := snapshot(input)
	record := func(m ai.Message) {
		current.Messages = append(current.Messages, m)
		added = append(added, m)
	}
	deliver := func(m ai.Message) {
		emit(Event{Type: EventMessageStart, Message: m})
		record(m)
		emit(Event{Type: EventMessageEnd, Message: m})
	}
	emit(Event{Type: EventAgentStart})
	defer func() { emit(Event{Type: EventAgentEnd, Messages: slices.Clone(added), Err: err}) }()
	emit(Event{Type: EventTurnStart})
	for _, m := range declareToolChanges(current, prompts) {
		deliver(m)
	}
	pending := poll(cfg.GetSteeringMessages)
	for {
		for _, m := range declareToolChanges(current, pending) {
			deliver(m)
		}
		var base []ai.Message
		var restore bool
		before := len(added)
		if prepare != nil || cfg.PrepareRequest != nil {
			var update RequestUpdate
			var hookErr error
			if prepare != nil {
				update, hookErr = prepare(ctx, &current, cfg)
				base = current.Messages
				restore = update.Context != nil
			} else {
				update, hookErr = cfg.prepareRequest(ctx, current)
			}
			if hookErr == nil {
				hookErr = applyUpdate(&current, &cfg, update)
			}
			if hookErr != nil {
				emit(Event{Type: EventTurnEnd, Err: hookErr})
				return added, hookErr
			}
			if update.Context != nil {
				for _, m := range declareToolChanges(current, nil) {
					deliver(m)
				}
			}
		}
		msg, modelErr := streamAssistantResponse(ctx, current, cfg, emit)
		msg.ThinkingLevel = thinkingLevel(cfg.StreamOptions)
		record(msg)
		emit(Event{Type: EventMessageEnd, Message: msg, Err: modelErr})
		var results []ai.ToolResultMessage
		var more bool
		if modelErr == nil {
			results, more = executeToolCalls(ctx, current, msg, cfg, emit)
			for _, result := range results {
				record(result)
			}
		}
		if restore {
			// Only recorded messages survive the request. This includes tool
			// declarations, the assistant response and paired tool results.
			current.Messages = append(base, added[before:]...)
		}
		var decision TurnDecision
		err = modelErr
		var turn TurnContext
		if cfg.FinishTurn != nil || cfg.PrepareNextTurn != nil {
			turn = TurnContext{
				Context:     snapshot(current),
				Message:     msg,
				ToolResults: slices.Clone(results),
				NewMessages: slices.Clone(added),
			}
		}
		if cfg.FinishTurn != nil {
			var hookErr error
			decision, hookErr = cfg.FinishTurn(ctx, turn)
			if err == nil {
				err = hookErr
			}
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		emit(Event{Type: EventTurnEnd, Message: msg, ToolResults: results, Err: err})
		if err != nil || decision == EndTurn {
			return added, err
		}
		if ctx.Err() != nil {
			return added, ctx.Err()
		}
		pending = poll(cfg.GetSteeringMessages)
		if !more && len(pending) == 0 {
			pending = poll(cfg.GetFollowUpMessages)
		}
		if !more && len(pending) == 0 && decision != ContinueTurn {
			return added, nil
		}
		if cfg.PrepareNextTurn != nil {
			update, hookErr := cfg.PrepareNextTurn(ctx, turn)
			if hookErr != nil {
				return added, hookErr
			}
			if ctx.Err() != nil {
				return added, ctx.Err()
			}
			if err := applyUpdate(&current, &cfg, RequestUpdate{
				Context: update.Context, Model: update.Model, ThinkingLevel: update.ThinkingLevel,
			}); err != nil {
				return added, err
			}
			// Preparation may block while the user queues steering. Preserve a
			// previously drained batch, including one-at-a-time queue semantics.
			if len(pending) == 0 {
				pending = poll(cfg.GetSteeringMessages)
			}
			pending = slices.Concat(update.Messages, pending)
		}
		emit(Event{Type: EventTurnStart})
	}
}

// Convert the selected transcript before either streaming it directly or
// serializing it into a summary prompt. Hooks may rearrange the slice.
func (cfg LoopConfig) convertMessages(ctx context.Context, source []ai.Message) ([]ai.Message, error) {
	messages := slices.Clone(source)
	for _, transform := range []func(context.Context, []ai.Message) ([]ai.Message, error){cfg.TransformContext, cfg.ConvertToLLM} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if transform != nil {
			var err error
			messages, err = transform(ctx, messages)
			if err != nil {
				return nil, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return modelMessages(messages), nil
}

func streamAssistantResponse(ctx context.Context, current Context, cfg LoopConfig, emit EventSink) (ai.AssistantMessage, error) {
	msg := ai.AssistantMessage{
		Model:     cfg.Model.ID,
		Provider:  cfg.Model.Provider,
		API:       cfg.Model.API,
		Timestamp: time.Now().UnixMilli(),
	}
	started := false
	start := func(m ai.AssistantMessage) {
		if !started {
			started = true
			emit(Event{Type: EventMessageStart, Message: m})
		}
	}
	fail := func(err error) (ai.AssistantMessage, error) {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		start(msg)
		return ai.ErrorEvent(msg, err).Message, err
	}
	messages, err := cfg.convertMessages(ctx, current.Messages)
	if err != nil {
		return fail(err)
	}
	input := ai.Context{SystemPrompt: current.SystemPrompt, Messages: messages}
	for _, t := range current.Tools {
		input.Tools = append(input.Tools, t.Tool)
	}
	opts := cfg.StreamOptions
	if cfg.GetAPIKey != nil {
		key, err := cfg.GetAPIKey(ctx, cfg.Model.Provider)
		if err != nil {
			return fail(fmt.Errorf("agent: resolving API key for %q: %w", cfg.Model.Provider, err))
		}
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if key != "" {
			opts.APIKey = key
		}
	}
	stream := cfg.Stream(ctx, cfg.Model, input, opts)
	if stream == nil {
		return fail(errors.New("agent: nil model stream"))
	}
	for e := range stream {
		switch e.Type {
		case ai.EventStart:
			msg = e.Partial
			if msg.Model == "" {
				msg = e.Message
			}
			start(msg)
		case ai.EventDone, ai.EventError:
			msg = e.Message
			start(msg)
			if e.Err != nil {
				return fail(e.Err)
			}
			if e.Type == ai.EventError || msg.StopReason == ai.StopReasonError {
				return fail(errors.New("agent: model request failed"))
			}
			if msg.StopReason == ai.StopReasonAborted {
				return fail(context.Canceled)
			}
			if msg.StopReason == "" {
				return fail(errors.New("agent: missing model stop reason"))
			}
			return msg, nil
		default:
			msg = e.Partial
			start(msg)
			emit(Event{Type: EventMessageUpdate, Message: msg, StreamEvent: e})
		}
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
	}
	return fail(errors.New("agent: incomplete model stream"))
}
