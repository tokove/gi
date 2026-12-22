package agent

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tokove/gi/agent-core/compaction"
	"github.com/tokove/gi/agent-core/internal/transcript"
	"github.com/tokove/gi/ai"
)

// SessionEntryType identifies which fields of a SessionEntry are populated.
type SessionEntryType string

const (
	SessionModelChange         SessionEntryType = "model_change"
	SessionThinkingLevelChange SessionEntryType = "thinking_level_change"
	SessionMessage             SessionEntryType = "message"
	SessionCompaction          SessionEntryType = "compaction"
	SessionContextEdit         SessionEntryType = "context_edit"
	SessionBranchSummary       SessionEntryType = "branch_summary"
	SessionUsage               SessionEntryType = "usage"
)

// SessionEntry is one immutable history record. IDs are
// stable within this history. A compaction preserves all earlier entries.
type SessionEntry struct {
	Type              SessionEntryType
	Provider, ModelID string
	ThinkingLevel     ai.ThinkingLevel
	TargetID          string
	Replacement       []ai.Content
	FromID            string
	ID, ParentID      string
	Timestamp         int64
	Message           ai.Message
	Summary           string
	FirstKeptEntryID  string
	TokensBefore      int
	// SystemMessage carries instructions from the compacted prefix only.
	SystemMessage ai.SystemMessage
	// Kind and Note identify standalone usage outside the transcript.
	Kind, Note string
	// Usage accounts for a summary or standalone usage entry.
	// Nested file lists, like message content, are read-only.
	Usage   ai.Usage
	Details compaction.Details
}

// SessionManager owns an append-only in-memory conversation. Its zero value
// is ready to use. Reads may run concurrently with session updates. Do not
// copy the manager after first use or attach it to two agents at once.
type SessionManager struct {
	mu       sync.RWMutex
	entries  []SessionEntry
	leafID   string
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
	if e.Type == "" {
		e.Type = SessionMessage
	}
	n := len(m.entries)
	e.ID = strconv.Itoa(n + 1)
	e.ParentID = m.leafID
	m.leafID = e.ID
	e.Timestamp = time.Now().UnixMilli()
	if e.SystemMessage.Text != "" || len(e.SystemMessage.Sections) > 0 {
		e.SystemMessage.Timestamp = e.Timestamp
	}
	m.entries = append(m.entries, e)
	return e.ID
}

// LeafID returns the current branch tip. The empty ID denotes the root.
func (m *SessionManager) LeafID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.leafID
}

// IDs are one-based append positions and never change when the leaf moves.
func (m *SessionManager) index(id string) int {
	n, err := strconv.Atoi(id)
	if err != nil || n < 1 || n > len(m.entries) || m.entries[n-1].ID != id {
		return -1
	}
	return n - 1
}

// Entry looks up a record on any branch. Nested message data is read-only.
func (m *SessionManager) Entry(id string) (SessionEntry, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	i := m.index(id)
	if i < 0 {
		return SessionEntry{}, false
	}
	return m.entries[i], true
}

// Children lists direct descendants in creation order. Pass "" for roots.
func (m *SessionManager) Children(id string) []SessionEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var children []SessionEntry
	for _, e := range m.entries {
		if e.ParentID == id {
			children = append(children, e)
		}
	}
	return children
}

// SessionTreeNode is a snapshot. Changing Children cannot change the manager.
type SessionTreeNode struct {
	Entry    SessionEntry
	Children []*SessionTreeNode
}

// Tree returns all roots and their descendants in insertion order.
func (m *SessionManager) Tree() []*SessionTreeNode {
	m.mu.RLock()
	defer m.mu.RUnlock()
	nodes := make([]SessionTreeNode, len(m.entries))
	var roots []*SessionTreeNode
	for i, e := range m.entries {
		node := &nodes[i]
		node.Entry = e
		if e.ParentID == "" {
			roots = append(roots, node)
			continue
		}
		parent := &nodes[m.index(e.ParentID)]
		parent.Children = append(parent.Children, node)
	}
	return roots
}

// path returns root-to-leaf positions. The caller holds m.mu.
func (m *SessionManager) path(leaf string) []int {
	var path []int
	for i := m.index(leaf); i >= 0; i = m.index(m.entries[i].ParentID) {
		path = append(path, i)
	}
	slices.Reverse(path)
	return path
}

// GetBranch returns the path to leafID, or the active path for an empty ID.
// An unknown ID returns an empty path.
func (m *SessionManager) GetBranch(leafID string) []SessionEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if leafID == "" {
		leafID = m.leafID
	}
	path := m.path(leafID)
	entries := make([]SessionEntry, len(path))
	for i, index := range path {
		entries[i] = m.entries[index]
	}
	return entries
}

// Branch selects the parent for subsequent appends on a detached manager.
// Moving the leaf never deletes the previous branch.
func (m *SessionManager) Branch(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached {
		return ErrBusy
	}
	if m.index(id) < 0 {
		return errors.New("agent: unknown session entry")
	}
	m.leafID = id
	return nil
}

// ResetLeaf starts a new root on a detached manager, keeping existing trees.
func (m *SessionManager) ResetLeaf() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached {
		return ErrBusy
	}
	m.leafID = ""
	return nil
}

// AppendMessage seeds a detached manager. While attached, the session is
// the sole writer and records completed messages automatically.
func (m *SessionManager) AppendMessage(message ai.Message) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached {
		return "", ErrBusy
	}
	if message == nil {
		return "", errors.New("agent: missing session message")
	}
	return m.append(SessionEntry{Message: message}), nil
}

// AppendUsage records a non-message charge on a detached manager. It does
// not affect model selection or the active transcript.
func (m *SessionManager) AppendUsage(kind, provider, modelID string, usage ai.Usage, note string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached {
		return "", ErrBusy
	}
	return m.append(SessionEntry{Type: SessionUsage, Kind: kind, Provider: provider, ModelID: modelID, Usage: usage, Note: note}), nil
}

// AppendModelChange records only the model identity on a detached manager.
func (m *SessionManager) AppendModelChange(provider, modelID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached {
		return "", ErrBusy
	}
	if provider == "" || modelID == "" {
		return "", errors.New("agent: missing provider or model ID")
	}
	return m.appendModel(provider, modelID), nil
}

func (m *SessionManager) appendModel(provider, modelID string) string {
	return m.append(SessionEntry{Type: SessionModelChange, Provider: provider, ModelID: modelID})
}

// AppendThinkingLevelChange records a reasoning preference on a detached manager.
func (m *SessionManager) AppendThinkingLevelChange(level ai.ThinkingLevel) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached {
		return "", ErrBusy
	}
	if level == "" {
		return "", errors.New("agent: missing thinking level")
	}
	return m.appendLevel(level), nil
}

func (m *SessionManager) appendLevel(level ai.ThinkingLevel) string {
	return m.append(SessionEntry{Type: SessionThinkingLevelChange, ThinkingLevel: level})
}

// BranchWithSummary selects a new parent and appends a host-supplied summary
// of the previous branch. An empty parent starts a new root.
func (m *SessionManager) BranchWithSummary(parentID, summary string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached {
		return "", ErrBusy
	}
	if parentID != "" && m.index(parentID) < 0 {
		return "", errors.New("agent: unknown session entry")
	}
	if strings.TrimSpace(summary) == "" {
		return "", errors.New("agent: empty branch summary")
	}
	return m.branchWithSummary(parentID, compaction.Result{Summary: summary}), nil
}

func (m *SessionManager) branchWithSummary(parentID string, result compaction.Result) string {
	from := m.leafID
	m.leafID = parentID
	return m.append(SessionEntry{Type: SessionBranchSummary, FromID: from, Summary: result.Summary, Usage: result.Usage, Details: result.Details})
}

// AppendContextEdit changes the model-facing content of a message on the
// selected path. Nil omits the message. An empty slice keeps an empty message.
// Nested content is read-only. The original entry is never modified.
func (m *SessionManager) AppendContextEdit(targetID string, replacement []ai.Content) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached {
		return "", ErrBusy
	}
	target := m.index(targetID)
	if target < 0 || !slices.Contains(m.path(m.leafID), target) {
		return "", errors.New("agent: edit target is not on the active branch")
	}
	switch msg := m.entries[target].Message.(type) {
	case ai.UserMessage:
	case ai.AssistantMessage:
		if !slices.Equal(toolCallKeys(msg.Content), toolCallKeys(replacement)) {
			return "", errors.New("agent: context edit cannot change tool calls")
		}
	case ai.ToolResultMessage:
		if replacement == nil {
			return "", errors.New("agent: context edit cannot omit a tool result")
		}
	default:
		return "", errors.New("agent: entry does not contain editable content")
	}
	return m.append(SessionEntry{Type: SessionContextEdit, TargetID: targetID, Replacement: slices.Clone(replacement)}), nil
}

func toolCallKeys(content []ai.Content) []string {
	var keys []string
	for _, block := range content {
		if call, ok := block.(ai.ToolCall); ok {
			keys = append(keys, call.ID, call.Name)
		}
	}
	return keys
}

// BuildSessionContext rebuilds the active transcript from the latest
// summary and retained messages. The agent keeps its own instructions and tools.
func (m *SessionManager) BuildSessionContext() []ai.Message {
	return m.BuildSessionProjection().Messages
}

// AppendCompaction records a summary on a detached manager. The first
// retained message must be active and must not be a tool result or system update.
func (m *SessionManager) AppendCompaction(summary, firstKeptEntryID string, tokensBefore int) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attached {
		return "", ErrBusy
	}
	return m.compact(compaction.Result{Summary: summary}, m.index(firstKeptEntryID), tokensBefore, false)
}

func (m *SessionManager) compact(result compaction.Result, first, tokens int, omittedBoundary bool) (string, error) {
	p := m.project(m.leafID)
	pos := slices.Index(p.indexes, first)
	if omittedBoundary {
		// The failed assistant entry is still in the branch but has no
		// projected message. Every visible message precedes this boundary.
		pos = len(p.Messages)
	}
	if first < 0 || pos <= p.checkpointLen() || strings.TrimSpace(result.Summary) == "" {
		return "", errors.New("agent: invalid compaction")
	}
	switch m.entries[first].Message.(type) {
	case ai.ToolResultMessage, ai.SystemMessage, ToolStateChanges:
		return "", errors.New("agent: cannot split a tool call")
	}
	// Instructions in the retained tail stay in place. Tool declarations
	// remain the responsibility of the live agent.
	instructions := transcript.CurrentSystem(p.Messages[:pos])
	return m.append(SessionEntry{
		Type: SessionCompaction, Summary: result.Summary, Usage: result.Usage, Details: result.Details,
		SystemMessage:    instructions,
		FirstKeptEntryID: m.entries[first].ID, TokensBefore: tokens,
	}), nil
}
