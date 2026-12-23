package ai

import (
	"errors"
	"regexp"
	"strings"
)

// ErrContextOverflow indicates that a provider rejected the input size.
var ErrContextOverflow = errors.New("ai: context length exceeded")

var (
	throttled       = regexp.MustCompile(`(?i)rate limit|too many requests|^(throttling error|service unavailable):`)
	bodyless        = regexp.MustCompile(`(?i)^4(00|13)\s*(status code)?\s*\(no body\)`)
	overflowPattern = regexp.MustCompile("(?i)" + strings.Join([]string{
		`^([\w -]+ API error \(413\):|413(\s|:|$))`, `\brequest_too_large\b`, `decoded body exceeds \d+ bytes`,
		`prompt (is )?too long`, `prompt exceeds max length`, `input is too long for requested model`,
		`context[_ ]length[_ ]exceeded`, `model_context_window_exceeded`, `context window exceed(ed|s limit)`,
		`exceeds the (available context size|context window)`, `greater than the context length`,
		`exceeds (the )?(model'?s )?maximum context length( of [\d,]+ tokens?|\s*\([\d,]+\))`,
		`exceeds (the )?maximum allowed input length of [\d,]+ tokens?`, `input token count.*exceeds the maximum`,
		`maximum (prompt|context) length is [\d,]+`, `reduce the length of the messages`,
		`input \(\d+ tokens\) is longer than the model'?s context length`, `exceeds the limit of \d+`,
		`too large for model with \d+ maximum context length`, `prompt has [\d,]+ tokens?, but the configured context size is`,
		`range of input length should be`, `too many tokens`, `token limit exceeded`, `exceeded model token limit`,
	}, "|"))
)

func overflowText(provider, text string) bool {
	return !throttled.MatchString(text) && (overflowPattern.MatchString(text) || provider == "cerebras" && bodyless.MatchString(text))
}

// IsContextOverflow identifies provider size errors and two usage-based
// signals. Pass a zero window for explicit errors only. An output cap alone
// is not evidence that a shorter transcript is needed.
func IsContextOverflow(m AssistantMessage, contextWindow int) bool {
	if m.StopReason == StopReasonError {
		return overflowText(m.Provider, m.ErrorMessage)
	}
	if contextWindow <= 0 {
		return false
	}
	input := m.Usage.Input + m.Usage.CacheRead
	switch m.StopReason {
	case StopReasonStop:
		return input > contextWindow
	case StopReasonLength:
		// ceil(99% of the window), without floating-point rounding.
		return m.Usage.Output == 0 && input >= contextWindow-contextWindow/100
	}
	return false
}

// IsRecoverableLength reports truncation below the intended output limit,
// before any provider adjustment for remaining context space.
func IsRecoverableLength(m AssistantMessage, desiredMaxOutput int) bool {
	return m.StopReason == StopReasonLength && desiredMaxOutput > 0 && m.Usage.Output < desiredMaxOutput
}
