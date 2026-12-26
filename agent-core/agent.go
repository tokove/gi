// Package agent provides host-side facilities for running agents with gi.
package agent

import (
	"context"
	"slices"
	"sync"

	"github.com/tokove/gi/agent-core/internal/transcript"
	"github.com/tokove/gi/ai"
)

// QueueMode selects how many queued messages enter a turn.
type QueueMode string

const (
	QueueOneAtATime QueueMode = "one-at-a-time"
	QueueAll        QueueMode = "all"
)

// Config configures one independent agent. Queue modes default to
// QueueOneAtATime. InitialContext and Loop are copied on construction.
// Treat nested message, model, schema and option data as immutable.
type Config struct {
	InitialContext Context
	Loop           LoopConfig
	SteeringMode   QueueMode
	FollowUpMode   QueueMode
}

// State is a snapshot of an agent. Slices are copied. Treat their elements
// and all nested data as read-only. Err may include sensitive host errors.
type State struct {
	Context
	Model            ai.Model
	ThinkingLevel    ai.ThinkingLevel
	IsStreaming      bool
	StreamingMessage ai.Message
	PendingToolCalls []string
	Err              error
}

type subscription struct{ fn func(context.Context, Event) }

type queue struct {
	mode     QueueMode
	messages []ai.Message
	pending  []ai.Message // selected for the next turn, awaiting delivery
}

func (q *queue) drain() []ai.Message {
	if len(q.messages) == 0 {
		return nil
	}
	if q.mode == QueueAll || len(q.messages) == 1 {
		q.pending = q.messages
		q.messages = nil
	} else {
		q.pending = []ai.Message{q.messages[0]}
		q.messages[0] = nil
		q.messages = q.messages[1:]
	}
	return q.pending
}

func (q *queue) restorePending() {
	if len(q.pending) > 0 {
		q.messages = slices.Concat(q.pending, q.messages)
		q.pending = nil
	}
}

func (q *queue) clear() {
	q.messages = nil
	q.pending = nil
}

// Agent owns one conversation. Its methods are safe for concurrent use.
// Only one prompt or continuation can run at once. Do not copy an Agent.
type Agent struct {
	mu                 sync.Mutex
	state              State
	cfg                LoopConfig
	steering, followUp queue
	listeners          []*subscription
	cancel             context.CancelFunc
	done               chan struct{}
	// While attached, record idle selection changes under mu before applying them.
	onSelection func(ai.Model, ai.ThinkingLevel)
	prepare     sessionPrepare
}

// New constructs an idle agent. Supply a Stream in cfg.Loop before
// first use, typically the StreamSimple method of an ai.Models instance.
func New(cfg Config) *Agent {
	if cfg.SteeringMode == "" {
		cfg.SteeringMode = QueueOneAtATime
	}
	if cfg.FollowUpMode == "" {
		cfg.FollowUpMode = QueueOneAtATime
	}
	level := thinkingLevel(cfg.Loop.StreamOptions)
	initial := snapshot(cfg.InitialContext)
	if len(initial.Messages) == 0 {
		initial.Messages = declareToolChanges(initial, nil)
	}
	return &Agent{
		state:    State{Context: initial, Model: cfg.Loop.Model, ThinkingLevel: level},
		cfg:      cfg.Loop,
		steering: queue{mode: cfg.SteeringMode},
		followUp: queue{mode: cfg.FollowUpMode},
	}
}

// State returns a snapshot, including completed messages and any partial reply.
func (a *Agent) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.state
	s.Context = snapshot(s.Context)
	s.PendingToolCalls = slices.Clone(s.PendingToolCalls)
	return s
}

// Subscribe installs a synchronous listener. The returned unsubscribe
// function is idempotent. Changes take effect on the next event.
// The callback receives the active run context, canceled on Abort, parent
// cancellation or completion. Return promptly when canceled.
// Listeners can inspect state, enqueue input or abort the current run.
func (a *Agent) Subscribe(fn func(context.Context, Event)) func() {
	sub := &subscription{fn}
	a.mu.Lock()
	a.listeners = append(a.listeners, sub)
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if i := slices.Index(a.listeners, sub); i >= 0 {
			a.listeners = slices.Delete(a.listeners, i, i+1)
		}
	}
}

func (a *Agent) process(ctx context.Context, e Event) {
	a.mu.Lock()
	switch e.Type {
	case EventMessageStart:
		// Once delivery starts, the loop records the whole input batch
		// before running another hook or checking cancellation.
		a.steering.pending = nil
		a.followUp.pending = nil
		a.state.StreamingMessage = e.Message
	case EventMessageUpdate:
		a.state.StreamingMessage = e.Message
	case EventMessageEnd:
		a.state.StreamingMessage = nil
		a.state.Messages = append(a.state.Messages, e.Message)
	case EventToolExecutionStart:
		a.state.PendingToolCalls = append(a.state.PendingToolCalls, e.ToolCall.ID)
	case EventToolExecutionEnd:
		if i := slices.Index(a.state.PendingToolCalls, e.ToolCall.ID); i >= 0 {
			a.state.PendingToolCalls = slices.Delete(a.state.PendingToolCalls, i, i+1)
		}
	case EventAgentEnd:
		// Preparation can fail after polling but before the next turn starts.
		a.steering.restorePending()
		a.followUp.restorePending()
		a.state.Err = e.Err
	case EventTurnEnd:
		a.state.Err = e.Err
	}
	listeners := slices.Clone(a.listeners)
	a.mu.Unlock()
	for _, sub := range listeners {
		sub.fn(ctx, e)
	}
}

// SteeringMode returns the current steering queue mode.
func (a *Agent) SteeringMode() QueueMode {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.steering.mode
}

// SetSteeringMode takes effect at the next drain, even during a run.
func (a *Agent) SetSteeringMode(mode QueueMode) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steering.mode = mode
}

// FollowUpMode returns the current follow-up queue mode.
func (a *Agent) FollowUpMode() QueueMode {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.followUp.mode
}

// SetFollowUpMode takes effect at the next drain, even during a run.
func (a *Agent) SetFollowUpMode(mode QueueMode) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.followUp.mode = mode
}

// Steer inserts a message before the next model call, after any tool batch.
func (a *Agent) Steer(m ai.Message) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steering.messages = append(a.steering.messages, m)
}

// FollowUp queues input for when the current chain of tool calls finishes.
func (a *Agent) FollowUp(m ai.Message) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.followUp.messages = append(a.followUp.messages, m)
}

// PeekQueuedMessages returns steering messages followed by follow-ups.
func (a *Agent) PeekQueuedMessages() []ai.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append(slices.Clone(a.steering.messages), a.followUp.messages...)
}

// HasQueuedMessages reports whether steering or follow-up input is waiting.
func (a *Agent) HasQueuedMessages() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.steering.messages) > 0 || len(a.followUp.messages) > 0
}

// ClearSteeringQueue discards pending steering messages.
func (a *Agent) ClearSteeringQueue() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steering.clear()
}

// ClearFollowUpQueue discards pending follow-up messages.
func (a *Agent) ClearFollowUpQueue() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.followUp.clear()
}

// ClearAllQueues discards all pending steering and follow-up messages.
func (a *Agent) ClearAllQueues() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steering.clear()
	a.followUp.clear()
}

func (a *Agent) drain(q *queue, external func() []ai.Message) []ai.Message {
	a.mu.Lock()
	queued := q.drain()
	a.mu.Unlock()
	if len(queued) > 0 {
		return queued
	}
	return poll(external)
}

// Abort cancels the current run, including active model and tool calls.
// It does not wait or clear the queues.
func (a *Agent) Abort() {
	a.mu.Lock()
	cancel := a.cancel
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// WaitForIdle waits for the run active at entry. Canceling ctx stops only
// the wait. Never wait from a listener or tool in this agent's own run.
func (a *Agent) WaitForIdle(ctx context.Context) error {
	a.mu.Lock()
	done := a.done
	a.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Reset clears an idle, detached agent's conversation and queues, retaining
// the current instructions and executable tool declarations.
func (a *Agent) Reset() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done != nil || a.onSelection != nil {
		return ErrBusy
	}
	var baseline []ai.Message
	if system := transcript.CurrentSystem(a.state.Messages); system.Text != "" || len(system.Sections) > 0 {
		baseline = []ai.Message{system}
	}
	a.state.Messages = declareToolChanges(Context{Tools: a.state.Tools}, baseline)
	a.state.Err = nil
	a.steering.clear()
	a.followUp.clear()
	return nil
}

// ReplaceMessages installs an existing transcript while idle.
func (a *Agent) ReplaceMessages(messages []ai.Message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done != nil || a.onSelection != nil {
		return ErrBusy
	}
	a.state.Messages = slices.Clone(messages)
	a.state.Err = nil
	return nil
}

// SetTools replaces the host's tool allowlist while idle.
func (a *Agent) SetTools(tools []Tool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done != nil {
		return ErrBusy
	}
	a.state.Tools = slices.Clone(tools)
	return nil
}

// SetModel selects a model for subsequent prompts while idle.
// Switching providers requires StreamOptions without an API key or headers.
func (a *Agent) SetModel(model ai.Model) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done != nil {
		return ErrBusy
	}
	if err := a.cfg.setModel(model); err != nil {
		return err
	}
	if a.onSelection != nil {
		a.onSelection(model, a.state.ThinkingLevel)
	}
	a.state.Model = model
	return nil
}

// SetThinkingLevel changes the requested reasoning effort while idle.
func (a *Agent) SetThinkingLevel(level ai.ThinkingLevel) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done != nil {
		return ErrBusy
	}
	if level == "" {
		level = ai.ThinkingOff
	}
	if a.onSelection != nil {
		a.onSelection(a.state.Model, level)
	}
	a.setThinkingLevel(level)
	return nil
}

func (a *Agent) setThinkingLevel(level ai.ThinkingLevel) {
	a.state.ThinkingLevel = level
	a.cfg.StreamOptions.Reasoning = level
	a.cfg.StreamOptions.Thinking = nil
}

// Prompt submits text and optional images and blocks until the run ends.
// Use Subscribe for streaming updates and ctx or Abort for cancellation.
func (a *Agent) Prompt(ctx context.Context, text string, images ...ai.ImageContent) error {
	return a.PromptMessages(ctx, promptMessage(text, images))
}

func promptMessage(text string, images []ai.ImageContent) ai.UserMessage {
	m := ai.User(text)
	for _, image := range images {
		m.Content = append(m.Content, image)
	}
	return m
}

// PromptMessages appends one or more immutable messages and runs the loop.
func (a *Agent) PromptMessages(ctx context.Context, messages ...ai.Message) error {
	if len(messages) == 0 {
		return ErrNoMessages
	}
	return a.run(ctx, messages, nil)
}

// Continue resumes an unfinished transcript. After an assistant reply,
// queued input is required. Steering takes precedence over follow-ups.
func (a *Agent) Continue(ctx context.Context) error { return a.run(ctx, nil, nil) }

// Keep one reservation and cancellation context across session continuations.
func (a *Agent) run(ctx context.Context, prompts []ai.Message, execute func(context.Context, []ai.Message, Context, LoopConfig) error) (err error) {
	a.mu.Lock()
	if a.done != nil {
		a.mu.Unlock()
		return ErrBusy
	}
	if ctx.Err() != nil {
		a.mu.Unlock()
		return ctx.Err()
	}
	if a.cfg.Stream == nil {
		a.mu.Unlock()
		return ErrMissingStream
	}
	skipSteering := false
	if len(prompts) == 0 {
		if reason := validateContinue(a.state.Messages); reason != nil {
			if reason == ErrAssistantLast {
				prompts, skipSteering = a.queuedContinuation()
			}
			if len(prompts) == 0 {
				a.mu.Unlock()
				return reason
			}
		}
	}
	ctx = a.begin(ctx)
	input := a.state.Context
	cfg := a.cfg
	prepare := a.prepare
	a.mu.Unlock()
	defer func() { a.finish(err) }()
	steering, followUp := cfg.GetSteeringMessages, cfg.GetFollowUpMessages
	cfg.GetSteeringMessages = func() []ai.Message {
		if skipSteering {
			skipSteering = false
			return nil
		}
		return a.drain(&a.steering, steering)
	}
	cfg.GetFollowUpMessages = func() []ai.Message { return a.drain(&a.followUp, followUp) }
	if execute != nil {
		return execute(ctx, prompts, input, cfg)
	}
	_, err = executeLoop(ctx, prompts, input, cfg, func(e Event) { a.process(ctx, e) }, prepare)
	return err
}

// queuedContinuation takes one batch with steering priority under a.mu.
// The bool reports whether this turn has already consumed its steering.
func (a *Agent) queuedContinuation() ([]ai.Message, bool) {
	if messages := a.steering.drain(); len(messages) > 0 {
		return messages, true
	}
	return a.followUp.drain(), false
}

// begin is called with a.mu held.
func (a *Agent) begin(ctx context.Context) context.Context {
	ctx, a.cancel = context.WithCancel(ctx)
	a.done = make(chan struct{})
	a.state.IsStreaming = true
	a.state.Err = nil
	return ctx
}

func (a *Agent) finish(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Continue can take a batch and be canceled before EventAgentStart.
	a.steering.restorePending()
	a.followUp.restorePending()
	a.cancel()
	a.state.IsStreaming = false
	a.state.StreamingMessage = nil
	a.state.PendingToolCalls = nil
	a.state.Err = err
	a.cancel = nil
	close(a.done)
	a.done = nil
}
