package ai

import (
	"slices"
	"strings"
	"time"
)

// TransformMessages prepares a transcript for a target model without changing
// history. Opaque signatures and reasoning are scoped to the originating
// model. An optional ID mapper is applied to foreign calls and their results.
func TransformMessages(messages []Message, target Model, normalizeID func(string) string) []Message {
	out := make([]Message, 0, len(messages))
	var pending []ToolCall
	var held []Message
	ids := map[string]string{}
	answered := map[string]bool{}
	closeCalls := func() {
		for _, call := range pending {
			if !answered[call.ID] {
				out = append(out, ToolResultMessage{
					ToolCallID: call.ID,
					ToolName:   call.Name,
					IsError:    true,
					Timestamp:  time.Now().UnixMilli(),
					Content:    []Content{TextContent{Text: "No result provided"}},
				})
			}
		}
		out = append(out, held...)
		pending = nil
		held = nil
		clear(ids)
		clear(answered)
	}
	images := func(content []Content, placeholder string) []Content {
		if slices.Contains(target.Input, "image") {
			return content
		}
		var blocks []Content
		lastImage := false
		for _, block := range content {
			_, image := block.(ImageContent)
			if image && !lastImage {
				blocks = append(blocks, TextContent{Text: placeholder})
			}
			if !image {
				blocks = append(blocks, block)
			}
			lastImage = image
		}
		return blocks
	}
	for _, msg := range messages {
		switch m := msg.(type) {
		case AssistantMessage:
			closeCalls()
			if m.StopReason == StopReasonError || m.StopReason == StopReasonAborted {
				continue
			}
			same := m.Model == target.ID && m.Provider == target.Provider && m.API == target.API
			var blocks []Content
			for _, block := range m.Content {
				switch v := block.(type) {
				case ThinkingContent:
					if !same || (!v.Redacted && v.ThinkingSignature == "" && strings.TrimSpace(v.Thinking) == "") {
						continue
					}
				case TextContent:
					if !same {
						v.TextSignature = ""
						block = v
					}
				case ToolCall:
					if !same {
						v.ThoughtSignature = ""
						v.ItemID = ""
						if normalizeID != nil {
							v.ID = normalizeID(v.ID)
							ids[block.(ToolCall).ID] = v.ID
						}
					}
					pending = append(pending, v)
					block = v
				}
				blocks = append(blocks, block)
			}
			m.Content = blocks
			msg = m
		case ToolResultMessage:
			if id, ok := ids[m.ToolCallID]; ok {
				m.ToolCallID = id
			}
			answered[m.ToolCallID] = true
			m.Content = images(m.Content, "(tool image omitted: model does not support images)")
			msg = m
		case SystemMessage:
			if len(pending) > 0 {
				held = append(held, m)
				continue
			}
		case UserMessage:
			closeCalls()
			m.Content = images(m.Content, "(image omitted: model does not support images)")
			msg = m
		}
		out = append(out, msg)
	}
	closeCalls()
	return out
}
