package agent

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tokove/gi/ai"
)

// SessionEntry is one immutable message or compaction record. IDs are
// stable within this history. A compaction preserves all earlier entries.
type SessionEntry struct {
	ID, ParentID     string
	Timestamp        int64
	Message          ai.Message
	Summary          string
	FirstKeptEntryID string
	TokensBefore     int
}

// SessionManager owns an append-only in-memory conversation. Its zero value
// is ready to use. Reads may run concurrently with session updates. Do not
// copy the manager after first use or attach it to two agents at once.
type SessionManager struct {
	mu       sync.RWMutex
	entries  []SessionEntry
	first    int
	summary  string
	attached bool
}

// Entries returns the entire original history, including old summaries.
// Nested message data is read-only.
func (m *SessionManager) Entries() []SessionEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.entries)
}

func (m *SessionManager) append(e SessionEntry) string {
	n := len(m.entries)
	e.ID = strconv.Itoa(n + 1)
	if n > 0 {
		e.ParentID = m.entries[n-1].ID
	}
	e.Timestamp = time.Now().UnixMilli()
	m.entries = append(m.entries, e)
	return e.ID
}

// AppendMessage seeds a detached manager. While attached, the session is
// the sole writer and records completed messages automatically.
func (m *SessionManager) AppendMessage(message ai.Message) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached {
		return "", ErrBusy
	}
	return m.append(SessionEntry{Message: message}), nil
}

// BuildSessionContext rebuilds the active transcript from the latest
// summary and retained messages. The agent keeps its own instructions and tools.
func (m *SessionManager) BuildSessionContext() []ai.Message {
	m.mu.RLock()
	defer m.mu.RUnlock()
	messages, _, _ := m.active()
	return messages
}

// active maps each projected message to its original entry index. A
// synthesized summary has no message entry and cannot be a retention point.
// usageStart marks the first message whose usage can describe this context.
func (m *SessionManager) active() (messages []ai.Message, indexes []int, usageStart int) {
	if m.summary != "" {
		messages = append(messages, ai.UserMessage{Content: []ai.Content{
			ai.TextContent{Text: "Summary of earlier conversation:\n" + m.summary},
		}})
		indexes = append(indexes, -1)
	}
	for i := m.first; i < len(m.entries); i++ {
		e := m.entries[i]
		if e.Summary != "" {
			usageStart = len(messages)
		}
		if e.Message != nil {
			messages = append(messages, e.Message)
			indexes = append(indexes, i)
		}
	}
	return messages, indexes, usageStart
}

// AppendCompaction records a summary on a detached manager. The first
// retained message must be active and must not be a tool result or system update.
func (m *SessionManager) AppendCompaction(summary, firstKeptEntryID string, tokensBefore int) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached {
		return "", ErrBusy
	}
	for i := m.first; i < len(m.entries); i++ {
		if m.entries[i].ID == firstKeptEntryID {
			return m.compact(summary, i, tokensBefore)
		}
	}
	return "", errors.New("agent: unknown retention point")
}

func (m *SessionManager) compact(summary string, first, tokens int) (string, error) {
	if first <= m.first || first >= len(m.entries) || m.entries[first].Message == nil || strings.TrimSpace(summary) == "" {
		return "", errors.New("agent: invalid compaction")
	}
	switch m.entries[first].Message.(type) {
	case ai.ToolResultMessage, ai.SystemMessage, ToolStateChanges:
		return "", errors.New("agent: cannot split a tool call")
	}
	m.first = first
	m.summary = summary
	return m.append(SessionEntry{Summary: summary, FirstKeptEntryID: m.entries[first].ID, TokensBefore: tokens}), nil
}
