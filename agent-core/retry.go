package agent

import (
	"context"
	"errors"
	"time"

	"github.com/tokove/gi/ai"
)

// run keeps recovery outside the stateless loop. A retry resumes from the
// projected history after the failed response, never from the original prompt.
func (s *AgentSession) run(ctx context.Context, prompts []ai.Message, input Context, cfg LoopConfig) (err error) {
	a := s.agent
	attempt := 0
	overflowRetried := false
	finish := func(success bool, cause error) {
		if attempt > 0 {
			a.process(Event{Type: AutoRetryEnd, Attempt: attempt, Success: success, Err: cause})
			attempt = 0
		}
	}
	defer func() { finish(false, err) }()

	// Preserve scoped instructions, tool restrictions and routing across a
	// retry even when PrepareNextTurn changed them only for this run.
	prepare := cfg.PrepareRequest
	cfg.PrepareRequest = func(ctx context.Context, req PrepareRequestContext) (RequestUpdate, error) {
		update, err := prepare(ctx, req)
		input = req.Context
		if update.Context != nil {
			input = snapshot(*update.Context)
		}
		return update, err
	}

	// A transform or hook may return the same error as a transport. Only
	// failures after actually invoking the model may restart a turn.
	called := false
	stream := cfg.Stream
	cfg.Stream = func(ctx context.Context, model ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		called = true
		cfg.Model, cfg.StreamOptions = model, opts
		return stream(ctx, model, in, opts)
	}
	for {
		var msg ai.AssistantMessage
		called = false
		retry := false
		_, err = runLoop(ctx, prompts, input, cfg, func(e Event) {
			switch e.Type {
			case TurnStart:
				// Progress to a new turn gives it its own recovery budget.
				if called {
					overflowRetried = false
				}
				called = false
				msg = ai.AssistantMessage{}
			case MessageEnd:
				if response, ok := e.Message.(ai.AssistantMessage); ok && called {
					msg = response
					if msg.StopReason != ai.Error && msg.StopReason != ai.Aborted {
						a.process(e)
						finish(true, nil)
						return
					}
				}
			case TurnEnd:
				if len(e.ToolResults) > 0 {
					msg = ai.AssistantMessage{}
				}
			case AgentEnd:
				retry = ctx.Err() == nil && s.retry.Enabled && attempt < s.retry.MaxRetries && ai.IsRetryableAssistantError(msg, e.Err)
				e.WillRetry = retry
			}
			a.process(e)
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !retry {
			if !s.settings.Enabled || !needsRecovery(msg, cfg, err) {
				return err
			}
			finish(false, err)
			repeat := msg.StopReason != ai.Stop
			if repeat && overflowRetried {
				if err == nil {
					err = errors.New("agent: response still truncated after compaction")
				}
				a.process(Event{Type: CompactionEnd, Reason: CompactionOverflow, Err: err})
				return err
			}
			req := PrepareRequestContext{Model: cfg.Model, ThinkingLevel: thinkingLevel(cfg.StreamOptions)}
			changed, compactErr := s.compact(ctx, &req, CompactionOverflow, repeat)
			if compactErr != nil {
				return errors.Join(err, compactErr)
			}
			if !repeat || !changed {
				return err
			}
			overflowRetried = true
			input.Messages = s.manager.BuildSessionContext()
			prompts = nil
			continue
		}
		attempt++
		delay := s.retry.Delay(attempt)
		a.process(Event{Type: AutoRetryStart, Attempt: attempt, MaxAttempts: s.retry.MaxRetries, Delay: delay, Err: err})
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

// Only the current model's terminal response can trigger recovery. An
// explicit output cap and a failed host hook are not context pressure.
func needsRecovery(msg ai.AssistantMessage, cfg LoopConfig, err error) bool {
	if err != nil && msg.StopReason != ai.Error {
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
func (s *AgentSession) omitAttempt() {
	a, m := s.agent, s.manager
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.append(SessionEntry{Type: SessionContextEdit, TargetID: m.leafID})
	a.state.Messages = m.project(m.leafID).Messages
	a.state.Err = nil
}

// summaryStream retries one model request, never a host summarizer or a
// previously completed part of a split summary.
func (s *AgentSession) summaryStream(stream ai.StreamFunc, source string, reason CompactionReason) ai.StreamFunc {
	if stream == nil || !s.retry.Enabled || s.retry.MaxRetries == 0 {
		return stream
	}
	return func(ctx context.Context, model ai.Model, input ai.Context, opts ai.SimpleStreamOptions) ai.AssistantMessageEventStream {
		return ai.NewEventStream(func(yield func(ai.AssistantMessageEvent) bool) {
			callbacks := ai.RetryCallbacks{
				Scheduled: func(i, max int, delay time.Duration, err error) {
					s.agent.process(Event{Type: SummarizationRetryScheduled, Source: source, Reason: reason, Attempt: i, MaxAttempts: max, Delay: delay, Err: err})
				},
				AttemptStart: func() { s.agent.process(Event{Type: SummarizationRetryAttemptStart, Source: source, Reason: reason}) },
				Finished: func(ok bool, i int, err error) {
					s.agent.process(Event{Type: SummarizationRetryFinished, Source: source, Reason: reason, Success: ok, Attempt: i, Err: err})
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
			yield(ai.AssistantMessageEvent{Type: ai.EventDone, Message: msg})
		})
	}
}
