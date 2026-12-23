package ai_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/tokove/gi/ai"
)

func TestRetryableErrors(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"HTTP 429", true}, {"503 overloaded", true}, {"stream ended without a terminal event", true},
		{"429 insufficient_quota", false}, {"HTTP 429 billing disabled", false}, {"HTTP 429 {\"code\":1308}", false},
		{"context length exceeded", false}, {"request id X503abc", false}, {"HTTP 401", false}, {"subscription_sharing_usage_limit_exceeded", false},
	} {
		if ai.IsRetryableAssistantError(ai.AssistantMessage{StopReason: ai.StopReasonError, ErrorMessage: tc.text}, nil) != tc.want {
			t.Error(tc.text)
		}
	}
	for _, err := range []error{context.Canceled, context.DeadlineExceeded, ai.ErrContextOverflow} {
		if ai.IsRetryableAssistantError(ai.AssistantMessage{StopReason: ai.StopReasonError, ErrorMessage: "503"}, err) {
			t.Error(err)
		}
	}
	if ai.IsRetryableAssistantError(ai.AssistantMessage{StopReason: ai.StopReasonStop}, io.ErrUnexpectedEOF) {
		t.Fatal("retried success")
	}
	m := ai.AssistantMessage{StopReason: ai.StopReasonLength, Usage: ai.Usage{Output: 10}}
	if ai.IsRecoverableLength(m, 0) || ai.IsRecoverableLength(m, 10) || !ai.IsRecoverableLength(m, 11) {
		t.Fatal(m)
	}
}

func TestRetryAssistantCall(t *testing.T) {
	p := ai.RetryPolicy{Enabled: true, MaxRetries: 2, BaseDelay: 2 * time.Second}
	if p.Delay(1) != 2*time.Second || p.Delay(3) != 8*time.Second || p.Delay(1000) != time.Minute {
		t.Fatal("backoff")
	}
	p.MaxDelay = 3 * time.Second
	if p.Delay(3) != 3*time.Second {
		t.Fatal("cap")
	}
	p.BaseDelay = 0
	for _, success := range []bool{true, false} {
		var events []string
		calls := 0
		_, err := ai.RetryAssistantCall(context.Background(), p, func(context.Context) (ai.AssistantMessage, error) {
			calls++
			if success && calls == 3 {
				return ai.AssistantMessage{StopReason: ai.StopReasonStop}, nil
			}
			return ai.AssistantMessage{StopReason: ai.StopReasonError}, io.ErrUnexpectedEOF
		}, ai.RetryCallbacks{
			Scheduled: func(i, maxAttempts int, d time.Duration, err error) {
				if i != calls || maxAttempts != 2 || d != 0 || err != io.ErrUnexpectedEOF {
					t.Fatal(i, maxAttempts, d, err)
				}
				events = append(events, "wait")
			},
			AttemptStart: func() { events = append(events, "start") },
			Finished: func(ok bool, i int, err error) {
				if ok != success || i != 2 || (err == nil) != success {
					t.Fatal(ok, i, err)
				}
				events = append(events, "end")
			},
		})
		if (err == nil) != success || calls != 3 || !slices.Equal(events, []string{"wait", "start", "wait", "start", "end"}) {
			t.Fatal(err, calls, events)
		}
	}
}

func TestCancelBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls, finished := 0, 0
	msg, err := ai.RetryAssistantCall(ctx, ai.RetryPolicy{Enabled: true, MaxRetries: 3, BaseDelay: time.Minute}, func(context.Context) (ai.AssistantMessage, error) {
		calls++
		return ai.AssistantMessage{StopReason: ai.StopReasonError}, io.EOF
	}, ai.RetryCallbacks{
		Scheduled:    func(int, int, time.Duration, error) { cancel() },
		AttemptStart: func() { t.Fatal("started after cancellation") },
		Finished: func(ok bool, i int, err error) {
			finished++
			if ok || i != 1 || !errors.Is(err, context.Canceled) {
				t.Fatal(ok, i, err)
			}
		},
	})
	if msg.StopReason != ai.StopReasonAborted || err != context.Canceled || calls != 1 || finished != 1 {
		t.Fatal(msg, err, calls, finished)
	}
}
