// Package compaction selects a recent transcript suffix and summarizes its
// prefix. The session owns the decision to compact and the original history.
package compaction

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/tokove/gi/agent-core/internal/transcript"
	"github.com/tokove/gi/ai"
)

// ModelOverride changes either token budget for one provider/model pair.
// A nil field inherits its session value. An explicit zero is honored.
type ModelOverride struct {
	ReserveTokens    *int
	KeepRecentTokens *int
}

// Settings uses estimated tokens. A zero context window disables automatic
// compaction. KeepRecentTokens is a target, not a hard truncation limit.
type Settings struct {
	Enabled          bool
	ReserveTokens    int
	KeepRecentTokens int
	// ModelOverrides uses exact "provider/model" keys. AgentSession copies
	// the budgets at construction, before concurrent use.
	ModelOverrides map[string]ModelOverride
}

// DefaultSettings returns Pi's default compaction thresholds.
func DefaultSettings() Settings {
	return Settings{Enabled: true, ReserveTokens: 16384, KeepRecentTokens: 20000}
}

// ShouldCompact reports whether estimated context usage exceeds the active budget.
func ShouldCompact(tokens, contextWindow int, settings Settings) bool {
	return settings.Enabled && contextWindow > 0 && tokens > contextWindow-settings.ReserveTokens
}

// utf16Len counts UTF-16 code units, matching JavaScript string length in Pi.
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

func systemTokens(system ai.SystemMessage, tools []ai.Tool) int {
	units := utf16Len(system.Text)
	for _, section := range system.Sections {
		if !section.Remove {
			units += utf16Len(section.Text)
		}
	}
	if len(tools) > 0 {
		var b bytes.Buffer
		encoder := json.NewEncoder(&b)
		encoder.SetEscapeHTML(false)
		if encoder.Encode(tools) == nil {
			units += utf16Len(strings.TrimSuffix(b.String(), "\n"))
		}
	}
	return (units + 3) / 4
}

// EstimateTokens approximates text at four characters per token and images
// at 1,200 tokens. It does not include host-only tool details.
func EstimateTokens(m ai.Message) int {
	var blocks []ai.Content
	units := 0
	switch v := m.(type) {
	case ai.SystemMessage:
		return systemTokens(v, nil)
	case transcript.ToolStateChanges:
		return systemTokens(v.SystemMessage, v.ToolsAdded)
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
			units += utf16Len(v.Text)
		case ai.ImageContent:
			units += 4800
		case ai.ThinkingContent:
			units += utf16Len(v.Thinking)
		case ai.ToolCall:
			var args bytes.Buffer
			if json.Compact(&args, v.Arguments) != nil {
				args.Write(v.Arguments)
			}
			units += utf16Len(v.Name) + utf16Len(args.String())
		}
	}
	return (units + 3) / 4
}

// CalculateContextTokens prefers the provider's total over the sum of its parts.
func CalculateContextTokens(u ai.Usage) int {
	if u.TotalTokens != 0 {
		return u.TotalTokens
	}
	return u.Input + u.Output + u.CacheRead + u.CacheWrite
}

// EstimateContextTokens uses the most recent reported total, then estimates
// messages added since that response.
func EstimateContextTokens(messages []ai.Message) int {
	return estimateContextTokens(messages, 0, false)
}

// EstimateProjectedContextTokens uses reported usage only from messages at
// or after usageStart. Earlier totals refer to a different context. Until a
// fresh total arrives, estimate the whole active transcript including its summary.
func EstimateProjectedContextTokens(messages []ai.Message, usageStart int) int {
	return estimateContextTokens(messages, usageStart, true)
}

func estimateContextTokens(messages []ai.Message, usageStart int, projected bool) int {
	total := 0
	for i := len(messages) - 1; i >= max(0, usageStart); i-- {
		a, ok := messages[i].(ai.AssistantMessage)
		if !ok || a.StopReason == ai.StopReasonError || a.StopReason == ai.StopReasonAborted {
			continue
		}
		total = CalculateContextTokens(a.Usage)
		if total > 0 {
			messages = messages[i+1:]
			break
		}
	}
	// Without current usage, replay the system updates once. With usage,
	// count only the individual changes after the reported total.
	rebuild := projected && total == 0
	if rebuild {
		total = systemTokens(transcript.CurrentSystem(messages), transcript.CurrentTools(messages))
	}
	for _, m := range messages {
		if !rebuild || m.Role() != "system" {
			total += EstimateTokens(m)
		}
	}
	return total
}

// FindCutPoint returns the index of the first message to keep. It never
// starts at a tool result or splits an assistant call from its results.
// Zero means there is no older prefix worth summarizing.
func FindCutPoint(messages []ai.Message, keepRecentTokens int) int {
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
		if total > 0 && total >= keepRecentTokens && next >= 0 {
			return next
		}
	}
	return 0
}

// SummarizeFunc receives only the old prefix, including a previous summary
// when present. It must honor ctx and must not mutate the messages.
type SummarizeFunc func(ctx context.Context, messages []ai.Message) (string, error)
