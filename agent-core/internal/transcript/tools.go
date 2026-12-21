// Package transcript shares tool declarations between the agent and compaction.
package transcript

import (
	"slices"
	"strings"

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

// SystemText combines the instructions attached to system and tool changes.
func SystemText(messages []ai.Message) string {
	var parts []string
	for _, msg := range messages {
		var text string
		switch m := msg.(type) {
		case ai.SystemMessage:
			text = m.Text
		case ToolStateChanges:
			text = m.Text
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// CurrentTools replays declarations in order without granting execution access.
func CurrentTools(history []ai.Message) []ai.Tool {
	var tools []ai.Tool
	for _, m := range history {
		change, ok := m.(ToolStateChanges)
		if !ok {
			continue
		}
		tools = slices.DeleteFunc(tools, func(t ai.Tool) bool { return slices.Contains(change.ToolsRemoved, t.Name) })
		for _, tool := range change.ToolsAdded {
			i := slices.IndexFunc(tools, func(t ai.Tool) bool { return t.Name == tool.Name })
			if i < 0 {
				tools = append(tools, tool)
			} else {
				tools[i] = tool
			}
		}
	}
	return tools
}
