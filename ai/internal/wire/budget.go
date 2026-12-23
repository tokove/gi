package wire

import (
	"bytes"
	"encoding/json"
	"math"

	"github.com/tokove/gi/ai"
)

// BaseOptions fits a portable request to the remaining window. This uses
// Pi AI's request estimate, independent of session compaction thresholds.
func BaseOptions(m ai.Model, in ai.Context, opts ai.SimpleStreamOptions) ai.StreamOptions {
	base := opts.StreamOptions
	base.SamplingParams = ai.ResolveSamplingParams(m, ThinkingLevel(opts), opts.SamplingParams)
	if base.MaxTokens <= 0 {
		base.MaxTokens = m.MaxTokens
	}
	if m.ContextWindow > 0 {
		input := estimateContextTokens(in)
		margin := max(4096, int(math.Ceil(float64(input)*0.15)))
		room := m.ContextWindow - input - margin
		if room < 32768 {
			room = min(32768, m.ContextWindow-input-4096)
		}
		// In Go a zero model limit means unknown. Only apply a known cap.
		if base.MaxTokens > 0 {
			base.MaxTokens = min(base.MaxTokens, max(1, room))
		}
	}
	return base
}

func estimateContextTokens(in ai.Context) int {
	// A newly inserted prefix (such as a summary) invalidates earlier usage.
	var latest int64
	start, total := 0, 0
	for i, msg := range in.Messages {
		var timestamp int64
		switch m := msg.(type) {
		case ai.SystemMessage:
			timestamp = m.Timestamp
		case ai.UserMessage:
			timestamp = m.Timestamp
		case ai.ToolResultMessage:
			timestamp = m.Timestamp
		case ai.AssistantMessage:
			timestamp = m.Timestamp
			if timestamp >= latest && m.StopReason != ai.StopReasonError && m.StopReason != ai.StopReasonAborted {
				u := m.Usage
				n := u.TotalTokens
				if n == 0 {
					n = u.Input + u.Output + u.CacheRead + u.CacheWrite
				}
				if n > 0 {
					total, start = n, i+1
				}
			}
		}
		latest = max(latest, timestamp)
	}
	if start == 0 {
		total = textTokens(utf16Len(in.SystemPrompt))
		if len(in.Tools) > 0 {
			var buf bytes.Buffer
			encoder := json.NewEncoder(&buf)
			encoder.SetEscapeHTML(false)
			if encoder.Encode(in.Tools) == nil {
				total += textTokens(utf16Len(buf.String()) - 1)
			}
		}
	}
	for _, message := range in.Messages[start:] {
		var blocks []ai.Content
		switch m := message.(type) {
		case ai.SystemMessage:
			total += textTokens(utf16Len(ai.SystemMessageText(m)))
		case ai.UserMessage:
			blocks = m.Content
		case ai.AssistantMessage:
			blocks = m.Content
		case ai.ToolResultMessage:
			blocks = m.Content
		}
		n := 0
		for _, block := range blocks {
			switch b := block.(type) {
			case ai.TextContent:
				n += utf16Len(b.Text)
			case ai.ImageContent:
				n += 4800
			case ai.ThinkingContent:
				n += utf16Len(b.Thinking)
			case ai.ToolCall:
				var buf bytes.Buffer
				if json.Compact(&buf, b.Arguments) != nil {
					buf.WriteString("[unserializable]")
				}
				n += utf16Len(b.Name) + utf16Len(buf.String())
			}
		}
		total += textTokens(n)
	}
	return total
}

// utf16Len counts UTF-16 code units, including surrogate pairs, matching Pi.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}

func textTokens(n int) int { return int(math.Ceil(float64(n) / 3.5)) }
