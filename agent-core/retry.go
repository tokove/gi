package agent

import (
	"context"
	"errors"
	"time"

	"github.com/tokove/gi/ai"
)

// run keeps recovery outside the stateless loop. Transient retries resume
// after turn preparation and before request-specific message changes.
func (s *Session) run(ctx context.Context, prompts []ai.Message, input Context, cfg LoopConfig) (err error) {
	a := s.agent
	attempt := 0
	overflowRetried := false
	finish := func(success bool, cause error) {
		if attempt > 0 {
			a.process(ctx, Event{Type: EventAutoRetryEnd, Attempt: attempt, Success: success, Err: cause})
			attempt = 0
		}
	}
	defer func() {
		finish(false, err)
		a.process(ctx, Event{Type: EventAgentSettled, Err: err, Aborted: errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)})
	}()

	// A continuation can already have consumed a steering batch.
	steering := cfg.GetSteeringMessages
	skipSteering := false
	cfg.GetSteeringMessages = func() []ai.Message {
		if skipSteering {
			skipSteering = false
			return nil
		}
		return steering()
	}

	// Preserve scoped instructions, tool restrictions and routing across a
	// retry even when PrepareNextTurn changed them only for this run.
	prepare := func(ctx context.Context, current *Context, cfg LoopConfig) (RequestUpdate, error) {
		var update RequestUpdate
		var err error
		if attempt == 0 {
			update, err = s.prepare(ctx, current, cfg)
		} else {
			// Re-projecting history here could undo PrepareNextTurn's replacement.
			update, err = cfg.prepareRequest(ctx, *current)
		}
		input = *current
		if update.Context != nil {
			input.SystemPrompt, input.Tools = update.Context.SystemPrompt, update.Context.Tools
		}
		return update, err
	}

	// An explicit host stop leaves pending input for a future continuation.
	stopped := false
	if finishTurn := cfg.FinishTurn; finishTurn != nil {
		cfg.FinishTurn = func(ctx context.Context, turn TurnContext) (TurnDecision, error) {
			decision, err := finishTurn(ctx, turn)
			stopped = decision == EndTurn || err != nil
			return decision, err
		}
	}

	// A transform or hook may return the same error as a transport. Only
	// failures after actually invoking the model may restart a turn.
	called := false
	stream := cfg.Stream
	cfg.Stream = func(ctx context.Context, model ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.EventStream {
		called = true
		// Keep routing and reasoning changes, never a request-local API key.
		cfg.Model = model
		cfg.StreamOptions.Reasoning, cfg.StreamOptions.Thinking = opts.Reasoning, opts.Thinking
		return stream(ctx, model, in, opts)
	}
	for {
		var msg ai.AssistantMessage
		called = false
		retry := false
		_, err = executeLoop(ctx, prompts, input, cfg, func(e Event) {
			switch e.Type {
			case EventTurnStart:
				// Progress to a new turn gives it its own recovery budget.
				if called {
					overflowRetried = false
				}
				called = false
				msg = ai.AssistantMessage{}
			case EventMessageEnd:
				if response, ok := e.Message.(ai.AssistantMessage); ok && called {
					msg = response
					if msg.StopReason != ai.StopReasonError && msg.StopReason != ai.StopReasonAborted {
						a.process(ctx, e)
						finish(true, nil)
						return
					}
				}
			case EventTurnEnd:
				if len(e.ToolResults) > 0 {
					msg = ai.AssistantMessage{}
				}
			case EventAgentEnd:
				retry = !stopped && ctx.Err() == nil && s.retry.Enabled && attempt < s.retry.MaxRetries && ai.IsRetryableAssistantError(msg, e.Err)
				e.WillRetry = retry
			}
			a.process(ctx, e)
		}, prepare)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if stopped {
			return err
		}
		if !retry {
			finish(false, err)
			repeat, postErr := s.afterRun(ctx, msg, input, cfg, err, overflowRetried)
			if postErr != nil {
				return postErr
			}
			if repeat {
				overflowRetried = true
				prompts = nil
			} else {
				// EventAgentEnd listeners and the summarizer can enqueue messages
				// after the low-level loop's last queue check.
				a.mu.Lock()
				prompts, skipSteering = a.queuedContinuation()
				a.mu.Unlock()
				if len(prompts) == 0 {
					return nil
				}
				overflowRetried = false
			}
			input.Messages = s.manager.ContextMessages()
			continue
		}
		attempt++
		delay := s.retry.Delay(attempt)
		a.process(ctx, Event{Type: EventAutoRetryStart, Attempt: attempt, MaxAttempts: s.retry.MaxRetries, Delay: delay, Err: err})
		s.omitAttempt()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		prompts = nil
	}
}

// afterRun decides whether to repeat an interrupted request. Failure to
// summarize a completed response is reported through EventCompactionEnd only.
func (s *Session) afterRun(ctx context.Context, msg ai.AssistantMessage, input Context, cfg LoopConfig, runErr error, overflowRetried bool) (bool, error) {
	if !s.settings.Enabled || msg.StopReason == "" {
		return false, runErr
	}
	reason := CompactionThreshold
	repeat := false
	if needsRecovery(msg, cfg, runErr) {
		reason = CompactionOverflow
		repeat = msg.StopReason != ai.StopReasonStop
		if repeat && overflowRetried {
			if runErr == nil {
				runErr = errors.New("agent: response still truncated after compaction")
			}
			s.agent.process(ctx, Event{Type: EventCompactionEnd, Reason: reason, Err: runErr})
			return false, runErr
		}
	} else if runErr != nil || cfg.Model.ContextWindow <= 0 {
		return false, runErr
	}
	req := PrepareRequestContext{Context: input, Model: cfg.Model, ThinkingLevel: thinkingLevel(cfg.StreamOptions)}
	changed, err := s.compact(ctx, &req, reason, repeat)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if !repeat {
		return false, runErr
	}
	if err != nil {
		return false, errors.Join(runErr, err)
	}
	if !changed {
		return false, runErr
	}
	return true, nil
}

// Only the current model's terminal response can trigger recovery. An
// explicit output cap and a failed host hook are not context pressure.
func needsRecovery(msg ai.AssistantMessage, cfg LoopConfig, err error) bool {
	if err != nil && msg.StopReason != ai.StopReasonError {
		return false
	}
	if msg.Provider != "" && cfg.Model.Provider != "" && msg.Provider != cfg.Model.Provider ||
		msg.Model != "" && cfg.Model.ID != "" && msg.Model != cfg.Model.ID {
		return false
	}
	limit := cfg.StreamOptions.MaxTokens
	if limit <= 0 {
		limit = cfg.Model.MaxTokens
	}
	return ai.IsContextOverflow(msg, cfg.Model.ContextWindow) || ai.IsRecoverableLength(msg, limit)
}

// The session owns the only writer while the agent is reserved. A failed
// response has no executed tool calls, even if the stream contained fragments.
func (s *Session) omitAttempt() int {
	a, m := s.agent, s.manager
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	omitted := m.index(m.leafID)
	m.append(SessionEntry{Type: EntryContextEdit, TargetID: m.leafID})
	a.state.Messages = m.project(m.leafID).Messages
	a.state.Err = nil
	return omitted
}

// summaryStream retries one model request, never a host summarizer or a
// previously completed part of a split summary.
func (s *Session) summaryStream(stream ai.StreamFunc, source string, reason CompactionReason) ai.StreamFunc {
	if stream == nil || !s.retry.Enabled || s.retry.MaxRetries == 0 {
		return stream
	}
	return func(ctx context.Context, model ai.Model, input ai.Context, opts ai.SimpleStreamOptions) ai.EventStream {
		return ai.NewEventStream(func(yield func(ai.StreamEvent) bool) {
			callbacks := ai.RetryCallbacks{
				Scheduled: func(i, maxAttempts int, delay time.Duration, err error) {
					s.agent.process(ctx, Event{Type: EventSummarizationRetryScheduled, Source: source, Reason: reason, Attempt: i, MaxAttempts: maxAttempts, Delay: delay, Err: err})
				},
				AttemptStart: func() {
					s.agent.process(ctx, Event{Type: EventSummarizationRetryAttemptStart, Source: source, Reason: reason})
				},
				Finished: func(ok bool, i int, err error) {
					s.agent.process(ctx, Event{Type: EventSummarizationRetryFinished, Source: source, Reason: reason, Success: ok, Attempt: i, Err: err})
				},
			}
			msg, err := ai.RetryAssistantCall(ctx, s.retry, func(ctx context.Context) (ai.AssistantMessage, error) {
				response := stream(ctx, model, input, opts)
				if response == nil {
					return ai.AssistantMessage{}, errors.New("agent: nil summary stream")
				}
				return response.Result()
			}, callbacks)
			if err != nil {
				yield(ai.ErrorEvent(msg, err))
				return
			}
			yield(ai.StreamEvent{Type: ai.EventDone, Message: msg})
		})
	}
}
