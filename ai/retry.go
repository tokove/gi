package ai

import (
	"context"
	"errors"
	"io"
	"regexp"
	"time"
)

// RetryPolicy applies to assistant calls, separately from pre-stream HTTP
// retries. The zero value disables retries. MaxRetries excludes the first call.
type RetryPolicy struct {
	Enabled    bool
	MaxRetries int
	BaseDelay  time.Duration
	MaxDelay   time.Duration
}

// Delay returns the capped exponential delay for a one-based attempt.
// A zero cap defaults to one minute.
func (p RetryPolicy) Delay(attempt int) time.Duration {
	if p.BaseDelay <= 0 {
		return 0
	}
	limit := p.MaxDelay
	if limit <= 0 {
		limit = time.Minute
	}
	delay := min(p.BaseDelay, limit)
	for ; attempt > 1 && delay < limit; attempt-- {
		if delay > limit/2 {
			return limit
		}
		delay *= 2
	}
	return delay
}

// RetryCallbacks run synchronously in the caller. Finished fires once if
// a retry was scheduled. Errors may contain sensitive provider diagnostics.
type RetryCallbacks struct {
	Scheduled    func(attempt, maxAttempts int, delay time.Duration, err error)
	AttemptStart func()
	Finished     func(success bool, attempt int, err error)
}

var permanentLimit = regexp.MustCompile(`(?i)GoUsageLimitError|FreeUsageLimitError|monthly usage limit reached|available balance|` +
	`insufficient_quota|out of budget|quota exceeded|billing|subscription_sharing_(workplace_individual_)?usage_limit_exceeded|` +
	`"code"\s*:\s*"?1308\b|reached (your monthly|today's) .*?(allowance|limit)|` +
	`monthly Google AI Ultra allowance reached|not available on the Google AI Ultra plan`)

var transientError = regexp.MustCompile(`(?i)` +
	`overloaded|server_busy|servers are currently busy|currently experiencing high demand|` +
	`model is at capacity|admission ceiling|rate.?limit|too many requests|throttling error:|` +
	`rate increased too quickly|` +
	`(^|[^a-z0-9])(429|500|502|503|504|520|524|525|529)([^a-z0-9]|$)|service.?(is.?)?(temporarily.?)?unavailable|` +
	`provider.?(is.?)?temporarily.?unavailable|server.?error|internal.?error|provider.?returned.?(an.?)?error|` +
	`"type"\s*:\s*"api_error"|` +
	`exceeded request buffer limit while retrying upstream|unable to forward upstream|` +
	`upstream.?request.?failed|upstream_stream_read_error|stream was interrupted|` +
	`http/?2 stream failed|upstream.?sse.?stream.?failed|` +
	`network.?error|connection.?(error|refused|lost|closed)|other side closed|fetch failed|` +
	`getaddrinfo|\b(ECONNRESET|ECONNABORTED|ECONNREFUSED|ETIMEDOUT|EPIPE|ENOTFOUND|EAI_AGAIN)\b|` +
	`connection reset by peer|upstream.?connect|reset before headers|socket hang up|` +
	`socket connection was closed|timed? out|timeout|terminated|` +
	`websocket.?(closed|error|connection.?limit.?reached)|ended without|stream ended before (message_stop|a terminal response event)|` +
	`http2 request did not get a response|provider finish_reason: error|provider stopped with: (error|malformed_response)|` +
	`returned an empty response|stopped before completing the response|stream disconnected before completion|` +
	`cut short after the reply had begun|ended the response before it was complete|` +
	`connection to the provider was reset|reported a failure while generating the response|` +
	`pending stream has been canceled|` +
	`retry delay|retry your request|try your request again|repeat the request later|` +
	`ResourceExhausted|subscription_sharing_(usage|user)_unavailable|unexpected EOF|` +
	`incomplete model stream`)

// IsRetryableAssistantError checks provider and transport failures. It never
// copies the raw cause into history. Handle context overflow separately.
func IsRetryableAssistantError(m AssistantMessage, cause error) bool {
	if m.StopReason != StopReasonError || errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) || errors.Is(cause, ErrContextOverflow) || IsContextOverflow(m, 0) {
		return false
	}
	text := m.ErrorMessage
	if cause != nil {
		text += "\n" + cause.Error()
	}
	if permanentLimit.MatchString(text) {
		return false
	}
	return errors.Is(cause, io.ErrUnexpectedEOF) || errors.Is(cause, io.EOF) || transientError.MatchString(text)
}

// RetryAssistantCall calls produce and retries transient assistant errors.
// The caller must honor ctx in produce and must not replay side effects.
// Cancellation interrupts backoff. A non-model error must use a zero message.
func RetryAssistantCall(ctx context.Context, policy RetryPolicy, produce func(context.Context) (AssistantMessage, error), callbacks RetryCallbacks) (msg AssistantMessage, err error) {
	attempt := 0
	defer func() {
		if attempt > 0 && callbacks.Finished != nil {
			callbacks.Finished(err == nil && msg.StopReason != StopReasonError && msg.StopReason != StopReasonAborted, attempt, err)
		}
	}()
	for {
		if ctx.Err() != nil {
			return ErrorEvent(msg, ctx.Err()).Message, ctx.Err()
		}
		msg, err = produce(ctx)
		if ctx.Err() != nil {
			return ErrorEvent(msg, ctx.Err()).Message, ctx.Err()
		}
		if !policy.Enabled || attempt >= policy.MaxRetries || !IsRetryableAssistantError(msg, err) {
			return msg, err
		}
		attempt++
		delay := policy.Delay(attempt)
		if callbacks.Scheduled != nil {
			callbacks.Scheduled(attempt, policy.MaxRetries, delay, err)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ErrorEvent(msg, ctx.Err()).Message, ctx.Err()
		case <-timer.C:
		}
		if ctx.Err() == nil && callbacks.AttemptStart != nil {
			callbacks.AttemptStart()
		}
	}
}
