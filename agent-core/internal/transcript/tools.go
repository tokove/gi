// Package transcript shares tool declarations between the agent and compaction.
package transcript

import (
	"slices"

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

// CurrentSystem includes instructions attached to tool changes.
func CurrentSystem(messages []ai.Message) ai.SystemMessage {
	var systems []ai.Message
	for _, msg := range messages {
		switch m := msg.(type) {
		case ai.SystemMessage:
			systems = append(systems, m)
		case ToolStateChanges:
			systems = append(systems, m.SystemMessage)
		}
	}
	return ai.GetCurrentSystemMessage(systems)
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
