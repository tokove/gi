package agent

import (
	"slices"

	"github.com/tokove/gi/agent-core/compaction"
	"github.com/tokove/gi/ai"
)

// ContextUsage describes the active branch. Known is false after compaction
// until a subsequent successful response reports usage.
type ContextUsage struct {
	ContextWindow int
	Known         bool
	Tokens        int
	Percent       float64
}

// SessionStats counts all recorded branches, including compacted history.
// Cost is the sum of reported USD costs. ContextUsage covers only the active branch.
type SessionStats struct {
	UserMessages, AssistantMessages, ToolCalls, ToolResults, TotalMessages int
	Tokens                                                                 struct{ Input, Output, CacheRead, CacheWrite, Total int }
	Cost                                                                   float64
	ContextUsage                                                           *ContextUsage
}

func (p SessionProjection) estimateTokens(active Context, includeTools bool) int {
	// Host instructions live outside the transcript. Pending tool changes
	// may not yet have been declared by the loop.
	budget, start := p.Messages, p.usageStart
	if active.SystemPrompt != "" {
		budget = append([]ai.Message{ai.SystemMessage{Text: active.SystemPrompt}}, budget...)
		start++
	}
	if includeTools {
		active.Messages = p.Messages
		budget = slices.Concat(budget, declareToolChanges(active, nil))
	}
	return compaction.EstimateProjectedContextTokens(budget, start)
}

// GetContextUsage returns a detached snapshot, or nil for an unknown window.
// It is safe to call from event listeners during a run.
func (s *AgentSession) GetContextUsage() *ContextUsage {
	return s.collectStats(false).ContextUsage
}

// GetSessionStats returns a detached snapshot, including tool and summary
// charges. It is safe to call from event listeners during a run.
func (s *AgentSession) GetSessionStats() SessionStats {
	return s.collectStats(true)
}

func (s *AgentSession) collectStats(totals bool) SessionStats {
	a, m := s.agent, s.manager
	a.mu.Lock()
	window, active := a.state.Model.ContextWindow, a.state.Context
	m.mu.RLock()
	a.mu.Unlock()
	var stats SessionStats
	if totals {
		for _, e := range m.entries {
			stats.count(e)
		}
	}
	if window <= 0 {
		m.mu.RUnlock()
		return stats
	}
	p := m.project(m.leafID)
	m.mu.RUnlock()
	u := &ContextUsage{ContextWindow: window}
	stats.ContextUsage = u
	if p.checkpointLen() > 0 && !p.hasUsageAfterCompaction() {
		return stats
	}
	u.Known = true
	u.Tokens = p.estimateTokens(active, true)
	u.Percent = float64(u.Tokens) / float64(window) * 100
	return stats
}

func (p SessionProjection) hasUsageAfterCompaction() bool {
	// Retained messages are rendered after the summary, even though they
	// precede it in history. Only trust a visible, later assistant response.
	for i := len(p.Messages) - 1; i >= 0 && p.indexes[i] > p.checkpointIndex; i-- {
		a, ok := p.Messages[i].(ai.AssistantMessage)
		if ok && a.StopReason != ai.StopReasonAborted && a.StopReason != ai.StopReasonError && compaction.CalculateContextTokens(a.Usage) > 0 {
			return true
		}
	}
	return false
}

func (s *SessionStats) count(e SessionEntry) {
	var u ai.Usage
	switch e.Type {
	case SessionUsage, SessionCompaction, SessionBranchSummary:
		u = e.Usage
	case SessionMessage:
		s.TotalMessages++
		switch m := e.Message.(type) {
		case ai.UserMessage:
			s.UserMessages++
		case ai.AssistantMessage:
			s.AssistantMessages++
			u = m.Usage
			for _, block := range m.Content {
				if _, ok := block.(ai.ToolCall); ok {
					s.ToolCalls++
				}
			}
		case ai.ToolResultMessage:
			s.ToolResults++
			if m.Usage != nil {
				u = *m.Usage
			}
		}
	}
	s.Tokens.Input += u.Input
	s.Tokens.Output += u.Output
	s.Tokens.CacheRead += u.CacheRead
	s.Tokens.CacheWrite += u.CacheWrite
	s.Tokens.Total += u.Input + u.Output + u.CacheRead + u.CacheWrite
	s.Cost += u.Cost.Total
}
