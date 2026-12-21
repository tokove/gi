package agent

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/tokove/gi/agent-core/compaction"
	"github.com/tokove/gi/ai"
)

// NavigateTree changes the active transcript of an idle session, keeping
// live model, reasoning, instructions and tools. A user target selects its
// parent and returns the original text for editing. Other targets select
// the entry itself. Pending input must be handled before switching branches.
func (s *AgentSession) NavigateTree(id string) (string, error) {
	return s.navigateTree(context.Background(), id, nil)
}

// NavigateTreeWithSummary requests a summary of the branch being left.
// The model sees only the old path after the common ancestor. Cancel ctx
// or call Agent.Abort to stop the request. Errors leave the leaf unchanged.
func (s *AgentSession) NavigateTreeWithSummary(ctx context.Context, id string, options compaction.BranchSummaryOptions) (string, error) {
	return s.navigateTree(ctx, id, &options)
}

func (s *AgentSession) navigateTree(ctx context.Context, id string, options *compaction.BranchSummaryOptions) (text string, err error) {
	if !s.mu.TryLock() {
		return "", ErrBusy
	}
	defer s.mu.Unlock()
	if s.closed {
		return "", ErrSessionClosed
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	a, m := s.agent, s.manager
	a.mu.Lock()
	if a.done != nil || len(a.steering.messages) > 0 || len(a.followUp.messages) > 0 {
		a.mu.Unlock()
		return "", ErrBusy
	}
	e, ok := m.Entry(id)
	if !ok {
		a.mu.Unlock()
		return "", errors.New("agent: unknown session entry")
	}
	if user, ok := e.Message.(ai.UserMessage); ok {
		id = e.ParentID
		var b strings.Builder
		for _, block := range user.Content {
			if t, ok := block.(ai.TextContent); ok {
				b.WriteString(t.Text)
			}
		}
		text = b.String()
	}
	if m.LeafID() == id {
		a.mu.Unlock()
		return text, nil
	}
	if options == nil {
		s.installBranch(id, compaction.Result{})
		a.mu.Unlock()
		return text, nil
	}

	// Reserve the agent while the request runs, without holding locks
	// needed by Abort, State, or history readers.
	cfg := a.cfg
	ctx = a.begin(ctx)
	a.mu.Unlock()
	defer func() { a.finish(err) }()
	messages, files, err := m.branchMessages(ctx, id, cfg.Model.ContextWindow, options.ReserveTokens)
	if err != nil {
		return "", err
	}
	if len(messages) > 0 && (cfg.TransformContext != nil || cfg.ConvertToLLM != nil) {
		messages, err = cfg.convertMessages(ctx, messages)
		if err != nil {
			return "", err
		}
		// Historical file paths may have been removed by the host.
		files = compaction.Details{}
	}
	result, err := compaction.GenerateBranchSummary(ctx, messages, files, cfg.Model, s.summaryStream(cfg.Stream, "branchSummary", ""), cfg.StreamOptions, *options)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(a.steering.messages) > 0 || len(a.followUp.messages) > 0 {
		return "", ErrBusy
	}
	s.installBranch(id, result)
	return text, nil
}

// installBranch requires the idle or reserved agent lock. History and agent
// are updated together only after the complete summary is available.
func (s *AgentSession) installBranch(id string, result compaction.Result) {
	a, m := s.agent, s.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	if result.Summary != "" {
		m.branchWithSummary(id, result)
	} else {
		m.leafID = id
	}
	p := m.project(m.leafID)
	s.pendingLevel = p.ThinkingLevel != a.state.ThinkingLevel
	a.state.Messages = p.Messages
	a.state.Err = nil
}

// branchMessages walks raw entries, including checkpoints before the newest
// compaction. A normal session projection would hide the earlier exploration.
func (m *SessionManager) branchMessages(ctx context.Context, target string, window, reserve int) ([]ai.Message, compaction.Details, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	old, next := m.path(m.leafID), m.path(target)
	for len(old) > 0 && len(next) > 0 && old[0] == next[0] {
		old, next = old[1:], next[1:]
	}
	var files compaction.Details
	if len(old) == 0 {
		return nil, files, nil
	}
	if window <= 0 {
		window = 128000
	}
	if reserve == 0 {
		reserve = compaction.DefaultSettings().ReserveTokens
	}
	if reserve < 0 || reserve >= window {
		return nil, files, errors.New("agent: invalid branch summary token budget")
	}
	budget := window - reserve
	edits := make(map[string][]ai.Content)
	for _, i := range old {
		e := m.entries[i]
		switch e.Type {
		case SessionContextEdit:
			edits[e.TargetID] = e.Replacement
		case SessionBranchSummary:
			files.ReadFiles = append(files.ReadFiles, e.Details.ReadFiles...)
			files.ModifiedFiles = append(files.ModifiedFiles, e.Details.ModifiedFiles...)
		}
	}
	var messages []ai.Message
	total := 0
	for _, i := range slices.Backward(old) {
		if err := ctx.Err(); err != nil {
			return nil, files, err
		}
		e := m.entries[i]
		msg := projectMessage(e, edits)
		if msg == nil || msg.Role() == "system" || msg.Role() == "toolResult" {
			continue
		}
		n := compaction.EstimateTokens(msg)
		if total+n > budget {
			// Keep a checkpoint if less than 90% of the budget has been used.
			if (e.Type == SessionCompaction || e.Type == SessionBranchSummary) && total*10 < budget*9 {
				messages = append(messages, msg)
			} else if len(messages) == 0 {
				return nil, files, errors.New("agent: latest branch message exceeds the summary budget")
			}
			break
		}
		messages = append(messages, msg)
		total += n
	}
	slices.Reverse(messages)
	return messages, files, nil
}
