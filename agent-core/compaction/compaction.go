// Package compaction selects a recent transcript suffix and summarizes its
// prefix. The session owns the decision to compact and the original history.
package compaction

import (
	"context"
	"unicode/utf8"

	"github.com/tokove/gi/ai"
)

// Settings uses estimated tokens. A zero context window disables automatic
// compaction. KeepRecentTokens is a target, not a hard truncation limit.
type Settings struct {
	Enabled          bool
	ReserveTokens    int
	KeepRecentTokens int
}

func DefaultSettings() Settings {
	return Settings{Enabled: true, ReserveTokens: 16384, KeepRecentTokens: 20000}
}

func ShouldCompact(tokens, window int, s Settings) bool {
	return s.Enabled && window > 0 && tokens > window-s.ReserveTokens
}

// EstimateTokens approximates text at four characters per token and images
// at 1,200 tokens. It does not include host-only tool details.
func EstimateTokens(m ai.Message) int {
	var blocks []ai.Content
	chars := 0
	switch v := m.(type) {
	case ai.SystemMessage:
		chars = utf8.RuneCountInString(v.Text)
	case ai.UserMessage:
		blocks = v.Content
	case ai.AssistantMessage:
		blocks = v.Content
	case ai.ToolResultMessage:
		blocks = v.Content
	}
	for _, block := range blocks {
		switch v := block.(type) {
		case ai.TextContent:
			chars += utf8.RuneCountInString(v.Text)
		case ai.ImageContent:
			chars += 4800
		case ai.ThinkingContent:
			chars += utf8.RuneCountInString(v.Thinking)
		case ai.ToolCall:
			chars += utf8.RuneCountInString(v.Name) + len(v.Arguments)
		}
	}
	return (chars + 3) / 4
}

// EstimateContextTokens uses the most recent reported total, then estimates
// messages added since that response.
func EstimateContextTokens(messages []ai.Message) int {
	return EstimateProjectedContextTokens(messages, 0)
}

// EstimateProjectedContextTokens uses reported usage only from messages at
// or after usageStart. Earlier totals refer to a different context. Until a
// fresh total arrives, estimate the whole active transcript including its summary.
func EstimateProjectedContextTokens(messages []ai.Message, usageStart int) int {
	total := 0
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if a, ok := m.(ai.AssistantMessage); ok && i >= usageStart && a.StopReason != ai.Error && a.StopReason != ai.Aborted {
			u := a.Usage
			reported := u.TotalTokens
			if reported == 0 {
				reported = u.Input + u.Output + u.CacheRead + u.CacheWrite
			}
			if reported > 0 {
				return total + reported
			}
		}
		total += EstimateTokens(m)
	}
	return total
}

// FindCutPoint returns the index of the first message to keep. It never
// starts at a tool result or splits an assistant call from its results.
// Zero means there is no older prefix worth summarizing.
func FindCutPoint(messages []ai.Message, keep int) int {
	if len(messages) < 2 {
		return 0
	}
	total, next := 0, -1
	for i := len(messages) - 1; i >= 0; i-- {
		switch messages[i].Role() {
		case "user", "assistant":
			next = i
		}
		total += EstimateTokens(messages[i])
		// Prefer the next complete boundary. At a trailing tool result,
		// keep walking back until we reach its assistant call.
		if total > 0 && total >= keep && next >= 0 {
			return next
		}
	}
	return 0
}

// SummarizeFunc receives only the old prefix, including a previous summary
// when present. It must honor ctx and must not mutate the messages.
type SummarizeFunc func(context.Context, []ai.Message) (string, error)
