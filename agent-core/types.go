package agent

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/tokove/gi/ai"
)

var (
	ErrBusy          = errors.New("agent: already running")
	ErrNoMessages    = errors.New("agent: no messages to continue")
	ErrAssistantLast = errors.New("agent: cannot continue from an assistant message")
	ErrMissingStream = errors.New("agent: missing model stream function")
)

// Context holds the active conversation and the tools exposed to the model.
// Treat messages and tool definitions as immutable after handing them off.
type Context struct {
	SystemPrompt string
	Messages     []ai.Message
	Tools        []Tool
}

// ToolExecutionMode controls whether tool batches run concurrently or serially.
type ToolExecutionMode string

const (
	ToolParallel   ToolExecutionMode = "parallel"
	ToolSequential ToolExecutionMode = "sequential"
)

// ToolReplay declares whether the host can safely repeat a call whose
// outcome is unknown. The loop never retries tools automatically.
type ToolReplay string

const (
	ReplayNever ToolReplay = "never"
	ReplaySafe  ToolReplay = "safe"
)

// Tool is an opt-in host function. Execute must respect cancellation and
// return only after all calls to update have finished. Unless marked
// ToolSequential, a tool must be safe to invoke concurrently. Never put secrets
// in model-visible content. Execution errors yield a generic tool failure.
type Tool struct {
	ai.Tool
	Label string
	// PrepareArguments can adapt a detached JSON object before validation.
	// Numbers use json.Number. The original call stays in the transcript.
	PrepareArguments func(map[string]any) (map[string]any, error)
	// OutputSchema describes successful StructuredContent for host callers.
	OutputSchema  json.RawMessage
	Replay        ToolReplay
	ExecutionMode ToolExecutionMode
	Execute       func(ctx context.Context, callID string, args map[string]any, update func(ToolResult)) (ToolResult, error)
}

// ToolResult passes Content to the model and keeps Details on the host.
// A batch terminates the loop only when every result requests termination.
type ToolResult struct {
	Content []ai.Content
	Details any
	// StructuredContent and Usage are for the host. They do not contribute
	// to model input or the conversation's token estimate.
	StructuredContent any
	Usage             *ai.Usage
	IsError           bool
	Terminate         bool
}

// ToolCallContext provides the validated arguments and transcript to hooks.
// Treat all fields as read-only. The tool receives the validated arguments.
type ToolCallContext struct {
	Context          Context
	AssistantMessage ai.AssistantMessage
	ToolCall         ai.ToolCall
	Args             map[string]any
}

// BeforeToolCallResult lets the host block an invocation before any effect.
// Reason is sent to the model and must be safe to disclose.
type BeforeToolCallResult struct {
	Block     bool
	Reason    string
	Terminate bool
}

// AfterToolCallResult overrides only non-nil fields of a completed result.
// Providing Content clears stale StructuredContent unless replaced together.
// An empty, non-nil Content clears the output. Use pointers to set flags false.
type AfterToolCallResult struct {
	Content           []ai.Content
	Details           any
	StructuredContent any
	Usage             *ai.Usage
	IsError           *bool
	Terminate         *bool
}

// TurnContext describes a completed model response and its paired results.
type TurnContext struct {
	Context     Context
	Message     ai.AssistantMessage
	ToolResults []ai.ToolResultMessage
	NewMessages []ai.Message
}

// PrepareRequestContext describes the active request after pending messages
// have been delivered. Nested data is read-only.
type PrepareRequestContext struct {
	Context       Context
	Model         ai.Model
	ThinkingLevel ai.ThinkingLevel
}

// RequestUpdate overrides options for the remainder of this run. With an
// attached session, Context.Messages applies to this request only. Use
// TurnUpdate.Context for changes that must survive a retry. Nil fields
// and an empty thinking level keep the current values. Use ai.ThinkingOff
// to explicitly disable reasoning.
type RequestUpdate struct {
	Context       *Context
	Model         *ai.Model
	ThinkingLevel ai.ThinkingLevel
}

// TurnUpdate also allows the host to inject messages before queued input.
// These messages receive the usual events and become part of history.
type TurnUpdate struct {
	Context       *Context
	Model         *ai.Model
	ThinkingLevel ai.ThinkingLevel
	Messages      []ai.Message
}

// TurnDecision selects whether the loop continues or stops after a turn.
type TurnDecision string

const (
	ContinueTurn TurnDecision = "continue"
	EndTurn      TurnDecision = "end"
)

// LoopConfig is read-only during a run. A typical Stream is models.StreamSimple.
// An explicit API key or any headers in StreamOptions bind this configuration
// to Model.Provider. Configure credentials per provider to allow switching.
// Context transforms receive a copy of the message slice, including for
// session summaries. Each part of a split summary is transformed separately.
// Neither transform changes history. BeforeToolCall runs in call order after schema validation.
// AfterToolCall can patch the result and may run concurrently in parallel mode.
type LoopConfig struct {
	Model         ai.Model
	Stream        ai.StreamFunc
	StreamOptions ai.SimpleStreamOptions
	// GetAPIKey runs after message conversion for each assistant request,
	// including session retries. A non-empty key overrides StreamOptions.APIKey
	// for that request only. Return "", nil to keep the configured fallback.
	// An error stops the request. Respect ctx and keep errors free of secrets.
	// Built-in summaries use the configured stream's own credential resolution.
	GetAPIKey     func(ctx context.Context, provider string) (string, error)
	ToolExecution ToolExecutionMode
	// PrepareNextTurn runs after turn_end only when another turn is scheduled.
	PrepareNextTurn func(context.Context, TurnContext) (TurnUpdate, error)
	// PrepareRequest runs on every request, before the context transforms.
	PrepareRequest   func(context.Context, PrepareRequestContext) (RequestUpdate, error)
	TransformContext func(context.Context, []ai.Message) ([]ai.Message, error)
	ConvertToLLM     func(context.Context, []ai.Message) ([]ai.Message, error)
	// MissingToolError may return a model-safe diagnostic for an unavailable tool.
	MissingToolError    func(ai.ToolCall) string
	BeforeToolCall      func(context.Context, ToolCallContext) (BeforeToolCallResult, error)
	AfterToolCall       func(context.Context, ToolCallContext, ToolResult) (AfterToolCallResult, error)
	FinishTurn          func(context.Context, TurnContext) (TurnDecision, error)
	GetSteeringMessages func() []ai.Message
	GetFollowUpMessages func() []ai.Message
}

// CompactionReason identifies the trigger for a session summary.
type CompactionReason string

const (
	CompactionManual    CompactionReason = "manual"
	CompactionThreshold CompactionReason = "threshold"
	CompactionOverflow  CompactionReason = "overflow"
)

// EventType distinguishes agent lifecycle events from model stream events.
type EventType string

const (
	EventAgentSettled                   EventType = "agent_settled"
	EventCompactionStart                EventType = "compaction_start"
	EventCompactionEnd                  EventType = "compaction_end"
	EventAutoRetryStart                 EventType = "auto_retry_start"
	EventAutoRetryEnd                   EventType = "auto_retry_end"
	EventSummarizationRetryScheduled    EventType = "summarization_retry_scheduled"
	EventSummarizationRetryAttemptStart EventType = "summarization_retry_attempt_start"
	EventSummarizationRetryFinished     EventType = "summarization_retry_finished"
	EventAgentStart                     EventType = "agent_start"
	EventAgentEnd                       EventType = "agent_end"
	EventTurnStart                      EventType = "turn_start"
	EventTurnEnd                        EventType = "turn_end"
	EventMessageStart                   EventType = "message_start"
	EventMessageUpdate                  EventType = "message_update"
	EventMessageEnd                     EventType = "message_end"
	EventToolExecutionStart             EventType = "tool_execution_start"
	EventToolExecutionUpdate            EventType = "tool_execution_update"
	EventToolExecutionEnd               EventType = "tool_execution_end"
)

// Event is a read-only snapshot. EventMessageUpdate wraps a model stream event.
// Tool events carry the original call and any partial or final result.
// EventTurnEnd carries ToolResults in model order. EventAgentEnd contains only
// new messages. EventAgentSettled is the last synchronous session event after
// recovery and queued continuations. The agent remains reserved until listeners return.
type Event struct {
	// Done closes when this Agent run is canceled or finishes. Subscribers
	// must not block waiting for normal completion. Standalone loop and
	// tool events leave Done nil because the caller owns their context.
	Done        <-chan struct{} `json:"-"`
	Type        EventType
	Message     ai.Message
	StreamEvent ai.StreamEvent
	ToolCall    ai.ToolCall
	Result      ToolResult
	Duration    time.Duration
	ToolResults []ai.ToolResultMessage
	Messages    []ai.Message
	Err         error
	// Session recovery events share the agent's ordered event stream.
	// Attempt is one-based. Source identifies compaction or branchSummary.
	Attempt, MaxAttempts int
	Delay                time.Duration
	Success, WillRetry   bool
	Source               string
	Reason               CompactionReason
	Aborted              bool
	// Compaction is the committed entry on a successful EventCompactionEnd.
	Compaction *SessionEntry
}

// EventSink receives events synchronously and serially. A slow listener
// applies backpressure to the run. It must not wait for that run to finish.
type EventSink func(Event)
