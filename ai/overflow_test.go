package ai_test

import (
	"testing"

	"github.com/tokove/gi/ai"
)

func TestIsContextOverflow(t *testing.T) {
	for _, tc := range []struct {
		reason                       ai.StopReason
		input, cache, output, window int
		want                         bool
	}{
		{ai.StopReasonStop, 90, 11, 1, 100, true},
		{ai.StopReasonStop, 90, 10, 1, 100, false},
		{ai.StopReasonStop, 90, 11, 1, 0, false},
		{ai.StopReasonLength, 80, 19, 0, 100, true},
		{ai.StopReasonLength, 98, 0, 0, 100, false},
		{ai.StopReasonLength, 99, 0, 0, 101, false},
		{ai.StopReasonLength, 99, 0, 1, 100, false},
		{ai.StopReasonAborted, 101, 0, 0, 100, false},
	} {
		m := ai.AssistantMessage{StopReason: tc.reason, Usage: ai.Usage{Input: tc.input, CacheRead: tc.cache, Output: tc.output}}
		if ai.IsContextOverflow(m, tc.window) != tc.want {
			t.Errorf("unexpected classification: %+v", tc)
		}
	}
	for _, tc := range []struct {
		provider, text string
		want           bool
	}{
		{"", "prompt is too long", true},
		{"", "Your input exceeds the context window of this model", true},
		{"", "Input length (121) exceeds model's maximum context length (100).", true},
		{"", "RATE LIMIT: too many tokens", false},
		{"", "unexpected status (413) mentioned in prompt", false},
		{"", "not_request_too_large_suffix", false},
		{"cerebras", "400 status code (no body)", true},
		{"other", "400 status code (no body)", false},
	} {
		m := ai.AssistantMessage{Provider: tc.provider, StopReason: ai.StopReasonError, ErrorMessage: tc.text}
		if ai.IsContextOverflow(m, 0) != tc.want {
			t.Error(tc)
		}
	}
}
