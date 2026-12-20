package agent

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"

	"github.com/tokove/gi/ai"
)

// ToolStateChanges is a system message in the agent transcript. Declarations
// contain no executable functions. Only Context.Tools authorizes execution.
// A changed definition is removed and then added under its original name.
type ToolStateChanges struct {
	ai.SystemMessage
	ToolsAdded   []ai.Tool
	ToolsRemoved []string
}

func declaredTools(history []ai.Message) []ai.Tool {
	var tools []ai.Tool
	for _, m := range history {
		change, ok := m.(ToolStateChanges)
		if !ok {
			continue
		}
		tools = slices.DeleteFunc(tools, func(t ai.Tool) bool { return slices.Contains(change.ToolsRemoved, t.Name) })
		tools = append(tools, change.ToolsAdded...)
	}
	return tools
}

func sameDeclaration(a, b ai.Tool) bool {
	if a.Name != b.Name || a.Description != b.Description {
		return false
	}
	if bytes.Equal(a.Parameters, b.Parameters) {
		return true
	}
	// Ignore formatting differences in otherwise identical schemas.
	var left, right bytes.Buffer
	return json.Compact(&left, a.Parameters) == nil && json.Compact(&right, b.Parameters) == nil && bytes.Equal(left.Bytes(), right.Bytes())
}

func declareToolChanges(current Context, pending []ai.Message) []ai.Message {
	previous := declaredTools(current.Messages)
	if len(previous) == 0 && len(current.Tools) == 0 {
		return pending
	}
	old := make(map[string]ai.Tool, len(previous))
	for _, t := range previous {
		old[t.Name] = t
	}
	var changes ToolStateChanges
	for _, t := range current.Tools {
		if prior, ok := old[t.Name]; ok && sameDeclaration(prior, t.Tool) {
			delete(old, t.Name)
		} else {
			changes.ToolsAdded = append(changes.ToolsAdded, t.Tool)
		}
	}
	for _, t := range previous {
		if _, ok := old[t.Name]; ok {
			changes.ToolsRemoved = append(changes.ToolsRemoved, t.Name)
		}
	}
	if len(changes.ToolsAdded) == 0 && len(changes.ToolsRemoved) == 0 {
		return pending
	}
	for i := len(pending) - 1; i >= 0; i-- {
		if system, ok := pending[i].(ai.SystemMessage); ok {
			changes.SystemMessage = system
			out := slices.Clone(pending)
			out[i] = changes
			return out
		}
	}
	changes.Timestamp = time.Now().UnixMilli()
	return append([]ai.Message{changes}, pending...)
}

// The ai SDK carries current declarations separately in ai.Context.Tools.
// Preserve any instruction accompanying a change without sending empty messages.
func modelMessages(messages []ai.Message) []ai.Message {
	var out []ai.Message
	for i, m := range messages {
		if update, ok := m.(ToolStateChanges); ok {
			if out == nil {
				out = make([]ai.Message, i, len(messages))
				copy(out, messages[:i])
			}
			if update.Text != "" {
				out = append(out, update.SystemMessage)
			}
		} else if out != nil {
			out = append(out, m)
		}
	}
	if out == nil {
		return messages
	}
	return out
}
