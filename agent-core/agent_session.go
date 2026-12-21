package agent

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/tokove/gi/agent-core/compaction"
	"github.com/tokove/gi/ai"
)

// AgentSessionConfig binds an idle agent to an optional existing history.
// Nil Compaction uses Pi's defaults. Pass disabled settings to opt out of
// automatic summaries. Nil Summarize uses the active model, which can incur
// extra model charges, especially for split turns.
type AgentSessionConfig struct {
	Agent          *Agent
	SessionManager *SessionManager
	// Models opts into restoring the recorded model from a host catalog.
	// With nil Models the agent's configured model takes precedence.
	Models     *ai.Models
	Compaction *compaction.Settings
	Summarize  compaction.SummarizeFunc
	// Retry applies to session turns and built-in summaries. Nil uses Pi defaults.
	// Supply an empty policy to disable transient retries.
	Retry *ai.RetryPolicy
}

// AgentSession coordinates history and compaction around a single Agent.
// A session does not own a second execution loop. Use independent pairs
// for simultaneous conversations. Call Close to detach the agent.
type AgentSession struct {
	mu            sync.Mutex
	agent         *Agent
	manager       *SessionManager
	settings      compaction.Settings
	modelSettings map[string]compaction.Settings
	retry         ai.RetryPolicy
	summarize     compaction.SummarizeFunc
	listener      *subscription
	closed        bool
	pendingLevel  bool // guarded by agent.mu
}

// NewAgentSession restores an existing transcript or seeds an empty manager
// with the agent's current messages. Active instructions and tools are kept.
func NewAgentSession(cfg AgentSessionConfig) (*AgentSession, error) {
	if cfg.Agent == nil {
		return nil, errors.New("agent: missing session agent")
	}
	a, m := cfg.Agent, cfg.SessionManager
	if m == nil {
		m = &SessionManager{}
	}
	s := &AgentSession{agent: a, manager: m, settings: compaction.DefaultSettings(), summarize: cfg.Summarize}
	s.retry = ai.RetryPolicy{Enabled: true, MaxRetries: 3, BaseDelay: 2 * time.Second, MaxAgentDelay: time.Minute}
	if cfg.Retry != nil {
		s.retry = *cfg.Retry
	}
	if s.retry.MaxRetries < 0 || s.retry.BaseDelay < 0 || s.retry.MaxAgentDelay < 0 {
		return nil, errors.New("agent: negative retry setting")
	}
	if cfg.Compaction != nil {
		s.settings = *cfg.Compaction
		s.settings.ModelOverrides = nil
	}
	if s.settings.ReserveTokens < 0 || s.settings.KeepRecentTokens < 0 {
		return nil, errors.New("agent: negative compaction budget")
	}
	if cfg.Compaction != nil && len(cfg.Compaction.ModelOverrides) > 0 {
		s.modelSettings = make(map[string]compaction.Settings, len(cfg.Compaction.ModelOverrides))
		for key, override := range cfg.Compaction.ModelOverrides {
			settings := s.settings
			if override.ReserveTokens != nil {
				settings.ReserveTokens = *override.ReserveTokens
			}
			if override.KeepRecentTokens != nil {
				settings.KeepRecentTokens = *override.KeepRecentTokens
			}
			if settings.ReserveTokens < 0 || settings.KeepRecentTokens < 0 {
				return nil, errors.New("agent: negative model compaction budget")
			}
			s.modelSettings[key] = settings
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if a.done != nil || a.onSelection != nil || m.attached {
		return nil, ErrBusy
	}
	if m.leafID == "" {
		if len(m.entries) == 0 {
			for _, msg := range a.state.Messages {
				m.append(SessionEntry{Message: msg})
			}
		} else {
			// ResetLeaf selected an empty root in an existing tree.
			a.state.Messages = nil
			a.state.Err = nil
		}
		model := a.state.Model
		if model.Provider != "" && model.ID != "" {
			m.appendModel(model.Provider, model.ID)
		}
		m.appendLevel(a.state.ThinkingLevel)
	} else {
		p := m.project(m.leafID)
		if cfg.Models != nil && p.ModelID != "" {
			model, err := cfg.Models.GetModel(p.Provider, p.ModelID)
			if err != nil {
				return nil, err
			}
			if err := a.cfg.setModel(model); err != nil {
				return nil, err
			}
			a.state.Model = model
		}
		if p.hasLevel {
			a.setThinkingLevel(p.ThinkingLevel)
		} else {
			// Histories created from messages alone have no recorded preference.
			m.appendLevel(a.state.ThinkingLevel)
		}
		a.state.Messages = p.Messages
		a.state.Err = nil
	}
	a.onSelection = s.recordSelection
	m.attached = true
	s.listener = &subscription{fn: func(e Event) {
		switch e.Type {
		case AgentStart:
			s.recordBranchLevel()
		case MessageEnd:
			m.mu.Lock()
			m.append(SessionEntry{Message: e.Message})
			m.mu.Unlock()
		}
	}}
	a.listeners = append([]*subscription{s.listener}, a.listeners...)
	a.prepare = s.prepare
	return s, nil
}

// recordSelection runs with the idle agent locked. Always lock agent before manager.
func (s *AgentSession) recordSelection(model ai.Model, level ai.ThinkingLevel) {
	a, m := s.agent, s.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	current := a.state.Model
	if model.Provider != "" && model.ID != "" && (model.Provider != current.Provider || model.ID != current.ID) {
		m.appendModel(model.Provider, model.ID)
	}
	if level != a.state.ThinkingLevel {
		m.appendLevel(level)
		s.pendingLevel = false
	}
}

// Navigation keeps the live selection. Record a different level only when
// the host actually starts a run on the selected branch.
func (s *AgentSession) recordBranchLevel() {
	a, m := s.agent, s.manager
	a.mu.Lock()
	defer a.mu.Unlock()
	if s.pendingLevel {
		m.mu.Lock()
		m.appendLevel(a.state.ThinkingLevel)
		m.mu.Unlock()
		s.pendingLevel = false
	}
}

// SessionManager returns the history, including entries no longer in context.
func (s *AgentSession) SessionManager() *SessionManager { return s.manager }

var ErrSessionClosed = errors.New("agent: session closed")

// Close detaches an idle session without discarding the agent's context.
func (s *AgentSession) Close() error {
	if !s.mu.TryLock() {
		return ErrBusy
	}
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	a, m := s.agent, s.manager
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done != nil {
		return ErrBusy
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a.prepare = nil
	a.listeners = slices.DeleteFunc(a.listeners, func(sub *subscription) bool { return sub == s.listener })
	a.onSelection = nil
	m.attached = false
	s.closed = true
	return nil
}

// Prompt submits a user message through the attached agent.
func (s *AgentSession) Prompt(ctx context.Context, text string, images ...ai.ImageContent) error {
	if !s.mu.TryLock() {
		return ErrBusy
	}
	defer s.mu.Unlock()
	if s.closed {
		return ErrSessionClosed
	}
	return s.agent.run(ctx, []ai.Message{promptMessage(text, images)}, s.run)
}

// Continue resumes the active transcript without replaying previous events.
func (s *AgentSession) Continue(ctx context.Context) error {
	if !s.mu.TryLock() {
		return ErrBusy
	}
	defer s.mu.Unlock()
	if s.closed {
		return ErrSessionClosed
	}
	return s.agent.run(ctx, nil, s.run)
}

func (s *AgentSession) prepare(ctx context.Context, current *Context, cfg LoopConfig) (RequestUpdate, error) {
	var changed bool
	if s.settings.Enabled {
		req := PrepareRequestContext{Context: *current, Model: cfg.Model, ThinkingLevel: thinkingLevel(cfg.StreamOptions)}
		var err error
		changed, err = s.compact(ctx, &req, CompactionThreshold, false)
		if err != nil {
			return RequestUpdate{}, err
		}
		if changed {
			current.Messages = s.manager.BuildSessionContext()
		}
	}
	update, err := cfg.prepareRequest(ctx, *current)
	if changed && update.Context == nil {
		// Re-declare tools whose earlier declarations were compacted.
		update.Context = current
	}
	return update, err
}

// Compact explicitly summarizes an older prefix. It returns false without
// a model call when the retention budget leaves nothing to summarize.
// Abort or cancellation interrupts a context-aware summarizer.
func (s *AgentSession) Compact(ctx context.Context) (changed bool, err error) {
	if !s.mu.TryLock() {
		return false, ErrBusy
	}
	defer s.mu.Unlock()
	if s.closed {
		return false, ErrSessionClosed
	}
	a := s.agent
	a.mu.Lock()
	if a.done != nil {
		a.mu.Unlock()
		return false, ErrBusy
	}
	ctx = a.begin(ctx)
	a.mu.Unlock()
	defer func() { a.finish(err) }()
	return s.compact(ctx, nil, CompactionManual, false)
}

func (s *AgentSession) compact(ctx context.Context, req *PrepareRequestContext, reason CompactionReason, retry bool) (changed bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	a, m := s.agent, s.manager
	a.mu.Lock()
	cfg, active := a.cfg, a.state.Context
	a.mu.Unlock()
	if req != nil {
		active = req.Context
		if err := cfg.setModel(req.Model); err != nil {
			return false, err
		}
		if req.ThinkingLevel != thinkingLevel(cfg.StreamOptions) {
			cfg.StreamOptions.Reasoning = req.ThinkingLevel
			cfg.StreamOptions.Thinking = nil
		}
	}
	m.mu.RLock()
	if i := m.index(m.leafID); i >= 0 && m.entries[i].Type == SessionCompaction {
		m.mu.RUnlock()
		return false, nil
	}
	projection := m.project(m.leafID)
	m.mu.RUnlock()
	messages := projection.Messages
	if retry {
		// Stage the omission. A failed summary must not hide a partial answer.
		if len(messages) == 0 || messages[len(messages)-1].Role() != "assistant" {
			return false, nil
		}
		messages = messages[:len(messages)-1]
	}
	// gi keeps the host prompt outside history. Include it in a fresh
	// estimate without adding it to the cut candidates or the summary.
	budget, usageStart := messages, projection.usageStart
	if active.SystemPrompt != "" {
		budget = append([]ai.Message{ai.SystemMessage{Text: active.SystemPrompt}}, budget...)
		usageStart++
	}
	if req == nil {
		// Manual compaction may precede the first turn with the current tools.
		budget = slices.Concat(budget, declareToolChanges(active, nil))
	}
	tokens := compaction.EstimateProjectedContextTokens(budget, usageStart)
	settings, ok := s.modelSettings[cfg.Model.Provider+"/"+cfg.Model.ID]
	if !ok {
		settings = s.settings
	}
	if reason == CompactionThreshold && !compaction.ShouldCompact(tokens, cfg.Model.ContextWindow, settings) {
		return false, nil
	}
	start := projection.checkpointLen()
	cut := compaction.FindCutPoint(messages[start:], settings.KeepRecentTokens)
	if retry && oversizedInput(messages[start:], settings.KeepRecentTokens, cfg.Model.ContextWindow) {
		// The failed assistant entry will be omitted on commit. It can serve
		// as a retention boundary even when no visible suffix fits.
		cut = len(messages) - start
	}
	if cut == 0 {
		return false, nil
	}
	cut += start
	var result compaction.Result
	var entry *SessionEntry
	a.process(Event{Type: CompactionStart, Reason: reason})
	defer func() {
		a.process(Event{Type: CompactionEnd, Reason: reason, Compaction: entry, Success: changed, Err: err,
			Aborted: errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded), WillRetry: changed && retry && ctx.Err() == nil})
	}()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if s.summarize != nil {
		if len(modelMessages(messages[start:cut:cut])) == 0 {
			return false, nil
		}
		var prefix []ai.Message
		prefix, err = cfg.convertMessages(ctx, messages[:cut])
		if err != nil || len(prefix) == 0 {
			return false, err
		}
		result.Summary, err = s.summarize(ctx, prefix)
	} else {
		p := compaction.PrepareCompaction(messages[start:], cut-start)
		if cfg.TransformContext != nil || cfg.ConvertToLLM != nil {
			// Include the projected checkpoint in the filtered history. Passing
			// its raw text or file lists separately would bypass the hooks.
			history := messages[:cut-len(p.TurnPrefix)]
			if len(history) > 0 {
				p.Messages, err = cfg.convertMessages(ctx, history)
				if err != nil {
					return false, err
				}
			}
			if len(p.TurnPrefix) > 0 {
				p.TurnPrefix, err = cfg.convertMessages(ctx, p.TurnPrefix)
				if err != nil {
					return false, err
				}
			}
		} else if start > 0 {
			previous := projection.Entries[0].SourceEntry
			p.PreviousSummary, p.PreviousDetails = previous.Summary, previous.Details
		}
		result, err = compaction.Compact(ctx, p, cfg.Model, s.summaryStream(cfg.Stream, "compaction", reason), cfg.StreamOptions)
		if err == nil && result.Summary == "" {
			return false, nil
		}
	}
	if err != nil {
		return false, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, err := m.compact(result, projection.indexes[cut], tokens, retry); err != nil {
		return false, err
	}
	committed := m.entries[len(m.entries)-1]
	entry = &committed
	a.state.Messages = m.project(m.leafID).Messages
	return true, nil
}

// A lone text request can use up the entire retention budget. Keep tool
// batches intact and never replace images with a text-only checkpoint.
func oversizedInput(messages []ai.Message, keep, window int) bool {
	if len(messages) == 0 {
		return false
	}
	last := len(messages) - 1
	user, ok := messages[last].(ai.UserMessage)
	if !ok {
		return false
	}
	for _, block := range user.Content {
		if _, ok := block.(ai.TextContent); !ok {
			return false
		}
	}
	for _, msg := range messages[:last] {
		if msg.Role() != "system" {
			return false
		}
	}
	tokens := compaction.EstimateTokens(user)
	return tokens > 0 && (tokens >= keep || window > 0 && tokens >= window)
}
