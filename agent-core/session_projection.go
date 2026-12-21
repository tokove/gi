package agent

import "github.com/tokove/gi/ai"

// ProjectedSessionEntry links a history record to its current model input.
// Omitted messages and metadata have no projected messages.
type ProjectedSessionEntry struct {
	SourceEntry SessionEntry
	Messages    []ai.Message
}

// SessionProjection starts with the latest checkpoint's instructions and
// summary. Messages flattens Entries. Treat nested data as immutable.
type SessionProjection struct {
	// Settings come from the entire path, including compacted entries.
	Provider, ModelID string
	ThinkingLevel     ai.ThinkingLevel
	Entries           []ProjectedSessionEntry
	Messages          []ai.Message
	// A synthetic compaction summary has no valid retention index.
	indexes         []int
	usageStart      int
	checkpointIndex int
	hasLevel        bool
}

// BuildSessionProjection applies compaction and the latest edit for each
// message on the current branch. It never changes stored history.
func (m *SessionManager) BuildSessionProjection() SessionProjection {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.project(m.leafID)
}

// project is called with m.mu held. Insertion indexes also give the order
// of events on any single branch, even when timestamps coincide.
func (m *SessionManager) project(leaf string) SessionProjection {
	p := SessionProjection{ThinkingLevel: ai.ThinkingOff}
	path := m.path(leaf)
	latest, invalidated := -1, -1
	edits := make(map[string][]ai.Content)
	for _, i := range path {
		e := m.entries[i]
		switch e.Type {
		case SessionModelChange:
			p.Provider, p.ModelID = e.Provider, e.ModelID
		case SessionMessage:
			if msg, ok := e.Message.(ai.AssistantMessage); ok && msg.Provider != "" && msg.Model != "" {
				p.Provider, p.ModelID = msg.Provider, msg.Model
			}
		case SessionThinkingLevelChange:
			p.ThinkingLevel = e.ThinkingLevel
			p.hasLevel = true
		case SessionCompaction:
			latest = i
			invalidated = i
		case SessionContextEdit:
			edits[e.TargetID] = e.Replacement
			invalidated = i
		}
	}
	if latest >= 0 {
		p.checkpointIndex = latest
		summary := m.entries[latest]
		p.add(summary, projectMessage(summary, nil), -1)
		first := m.index(summary.FirstKeptEntryID)
		for len(path) > 0 && path[0] < first {
			path = path[1:]
		}
	}
	for _, i := range path {
		if i == latest {
			continue
		}
		e := m.entries[i]
		if e.Type == SessionCompaction {
			p.add(e, nil, i)
			continue
		}
		p.add(e, projectMessage(e, edits), i)
	}
	// The summary is displayed first, but was created after retained messages.
	// Ignore totals reported before the last edit or compaction.
	for _, i := range p.indexes {
		if i > invalidated {
			break
		}
		p.usageStart++
	}
	return p
}

func (p SessionProjection) checkpointLen() int {
	if len(p.Entries) > 0 && p.Entries[0].SourceEntry.Type == SessionCompaction {
		return len(p.Entries[0].Messages)
	}
	return 0
}

func (p *SessionProjection) add(e SessionEntry, message ai.Message, index int) {
	entry := ProjectedSessionEntry{SourceEntry: e}
	if message != nil {
		if e.SystemMessage.Text != "" || len(e.SystemMessage.Sections) > 0 {
			entry.Messages = append(entry.Messages, e.SystemMessage)
			p.Messages = append(p.Messages, e.SystemMessage)
			p.indexes = append(p.indexes, index)
		}
		entry.Messages = append(entry.Messages, message)
		p.Messages = append(p.Messages, message)
		p.indexes = append(p.indexes, index)
	}
	p.Entries = append(p.Entries, entry)
}

// projectMessage also serves branch summaries, where all compaction
// checkpoints on the discarded path are relevant in chronological order.
func projectMessage(e SessionEntry, edits map[string][]ai.Content) ai.Message {
	switch e.Type {
	case SessionBranchSummary:
		return summaryMessage(e, "Summary of previous branch:\n")
	case SessionCompaction:
		return summaryMessage(e, "Summary of earlier conversation:\n")
	}
	if replacement, ok := edits[e.ID]; ok {
		return replaceContent(e.Message, replacement)
	}
	return e.Message
}

func summaryMessage(e SessionEntry, prefix string) ai.UserMessage {
	return ai.UserMessage{Timestamp: e.Timestamp, Content: []ai.Content{ai.TextContent{Text: prefix + e.Summary}}}
}

func replaceContent(message ai.Message, content []ai.Content) ai.Message {
	if content == nil {
		return nil
	}
	switch m := message.(type) {
	case ai.UserMessage:
		m.Content = content
		return m
	case ai.AssistantMessage:
		m.Content = content
		return m
	case ai.ToolResultMessage:
		m.Content = content
		return m
	}
	return message
}
