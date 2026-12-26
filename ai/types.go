// Package ai provides model discovery and streaming, tool-aware model calls.
// Callers own conversation history and execute any tools requested by the model.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Model identifies a catalog entry. Provider and API select the service and
// wire protocol respectively. A zero token limit means unspecified.
type Model struct {
	// Type defaults to chat. Output lists image generation modalities.
	Type                                  ModelType `json:",omitempty"`
	Output                                []string  `json:",omitempty"`
	ID, Name, Provider, API               string
	Reasoning                             bool
	AdaptiveThinking                      bool
	DisableTemperature                    bool
	DisableReasoningEffort                bool
	DisableLongCacheRetention             bool
	SupportsMidConversationSystemMessages bool `json:"SupportsMidConvoSystemMessages"`
	SupportsMidConversationEffort         bool `json:"SupportsMidConvoEffort"`
	Input                                 []string
	Cost                                  ModelCost
	CostTiers                             []CostTier
	// ThinkingLevelMap translates normalized levels to protocol effort names.
	ThinkingLevelMap map[ThinkingLevel]string
	// Sampling defaults are merged per key for supported protocols. Nested
	// values must be immutable and safe to share between calls.
	SamplingParams                SamplingParams
	SamplingParamsByThinkingLevel map[ThinkingLevel]SamplingParams
	Headers                       http.Header
	ContextWindow, MaxTokens      int
}

// Context is the input to one model call. Treat its messages, tools and
// associated slices as read-only until the stream has returned.
type Context struct {
	SystemPrompt string
	Messages     []Message
	Tools        []Tool
}

// Message is one turn of the transcript, represented by a value of one of
// the four message types below. Timestamps are Unix milliseconds. Zero
// means unknown for messages supplied by the host.
type Message interface {
	Role() string
}

// Content is a text, thinking, image or tool call block.
type Content interface {
	content()
}

type TextContent struct{ Text, TextSignature string }

type ThinkingContent struct {
	Thinking, ThinkingSignature string
	Redacted                    bool
}

// ImageContent carries base64-encoded image data without a URL prefix.
type ImageContent struct{ Data, MIMEType string }

// ToolCall preserves the original JSON, including large integers. The caller
// must validate arguments against the tool schema before executing the tool.
type ToolCall struct {
	ID, Name         string
	Namespace        string
	Arguments        json.RawMessage
	ThoughtSignature string
	// ArgumentsError marks malformed input. Never execute a call with this field set.
	ArgumentsError string
	// ItemID identifies a provider output item for same-model replay.
	// Use ID to pair a call with its tool result.
	ItemID string `json:",omitempty"`
}

func (TextContent) content()     {}
func (ThinkingContent) content() {}
func (ImageContent) content()    {}
func (ToolCall) content()        {}

type SystemMessage struct {
	Text string
	// Sections are ordered, read-only updates to the prompt.
	Sections  []SystemSection
	Timestamp int64
}

type UserMessage struct {
	Content   []Content
	Timestamp int64
}

type AssistantMessage struct {
	// ErrorMessage is a sanitized diagnostic for message history. Use the
	// returned Go error for the full failure, without logging secrets.
	ErrorMessage              string
	Timestamp                 int64
	Content                   []Content
	API, Provider, Model      string
	ResponseID, ResponseModel string
	// ProviderThinkingLevel preserves the native effort for replay on models
	// that support per-message effort changes.
	ProviderThinkingLevel string
	// ThinkingLevel is the normalized effort requested by the agent loop.
	ThinkingLevel ThinkingLevel
	Usage         Usage
	StopReason    StopReason
	Deferred      *DeferredHandle
}

type ToolResultMessage struct {
	Timestamp int64
	// Usage and Duration describe tool execution for session accounting only.
	// A zero duration may mean the call was blocked. Treat Usage as read-only.
	Usage    *Usage
	Duration time.Duration
	// Details carries JSON-compatible data for the host only. The caller
	// owns it and must not mutate it while the message is in use.
	Details              any
	ToolCallID, ToolName string
	Content              []Content
	IsError              bool
}

func (SystemMessage) Role() string     { return "system" }
func (UserMessage) Role() string       { return "user" }
func (AssistantMessage) Role() string  { return "assistant" }
func (ToolResultMessage) Role() string { return "toolResult" }

// User constructs a single text message.
func User(text string) UserMessage {
	return UserMessage{Timestamp: time.Now().UnixMilli(), Content: []Content{TextContent{Text: text}}}
}

// Text returns only the visible response, excluding reasoning and tool calls.
func (m AssistantMessage) Text() string {
	var b strings.Builder
	for _, block := range m.Content {
		if text, ok := block.(TextContent); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

// Tool describes a function and its JSON Schema for the model.
type Tool struct {
	Name, Description string
	Parameters        json.RawMessage
}

// ModelCost is the catalog price in USD per million tokens of each kind.
type ModelCost struct {
	Input, Output, CacheRead, CacheWrite float64
}

// CostTier overrides rates when the input exceeds InputTokensAbove.
type CostTier struct {
	InputTokensAbove int
	ModelCost
}

// UsageCost holds estimated USD amounts. An unpriced model has zero estimates.
type UsageCost struct {
	Input, Output, CacheRead, CacheWrite, Total float64
}

// Usage counts uncached input separately from cache reads and writes.
// Reasoning tokens, when reported, are included in Output.
type Usage struct {
	Input, Output, CacheRead, CacheWrite, Reasoning, TotalTokens int
	Cost                                                         UsageCost
}

// StopReason identifies why an assistant message ended.
type StopReason string

const (
	StopReasonDeferred StopReason = "deferred"
	StopReasonStop     StopReason = "stop"
	StopReasonLength   StopReason = "length"
	StopReasonToolUse  StopReason = "toolUse"
	StopReasonError    StopReason = "error"
	StopReasonAborted  StopReason = "aborted"
)

// SamplingParams holds provider-specific, JSON-compatible sampling options.
type SamplingParams = map[string]any

// HTTPError reports a non-2xx provider HTTP status without exposing the body.
type HTTPError struct {
	StatusCode int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("model request: HTTP %d", e.StatusCode)
}

// ProviderResponse is a snapshot of HTTP metadata. Treat headers as private.
type ProviderResponse struct {
	StatusCode int
	Headers    http.Header
}

// StreamOptions overrides provider defaults for one call. A nil Temperature
// leaves sampling to the service. Do not log options containing credentials.
type StreamOptions struct {
	// Deferred requests asynchronous completion on supporting protocols.
	Deferred *DeferredOptions
	// OnPayload runs once before HTTP retries. Mutate the detached JSON object
	// in place or return a replacement. JSON numbers use json.Number.
	OnPayload func(context.Context, map[string]any, Model) (map[string]any, error)
	// OnResponse runs before reading each HTTP response, including failures.
	// Hook errors stop the request. Shared callbacks must be concurrency-safe.
	OnResponse func(context.Context, ProviderResponse, Model) error
	// OnProviderStreamEvent runs synchronously before each native JSON event
	// is normalized. The detached snapshot uses json.Number and may contain
	// private data. Return an error to stop the stream.
	OnProviderStreamEvent func(context.Context, map[string]any, Model) error
	SamplingParams        SamplingParams
	// MaxRetries opts into retries of transient HTTP status codes before
	// streaming begins. Zero disables retries. MaxRetryDelay defaults to 60s.
	MaxRetries     int
	MaxRetryDelay  time.Duration
	SessionID      string
	CacheRetention CacheRetention
	APIKey         string
	MaxTokens      int
	Temperature    *float64
	HTTPClient     *http.Client
	Headers        http.Header
	// ProtocolOptions is the selected protocol's typed options value for Stream.
	ProtocolOptions any
}

// CacheRetention selects provider prompt caching when available.
type CacheRetention string

const (
	CacheNone  CacheRetention = "none"
	CacheShort CacheRetention = "short"
	CacheLong  CacheRetention = "long"
)

// ThinkingLevel is a provider-neutral request for reasoning effort.
type ThinkingLevel string

const (
	ThinkingOff     ThinkingLevel = "off"
	ThinkingMinimal ThinkingLevel = "minimal"
	ThinkingLow     ThinkingLevel = "low"
	ThinkingMedium  ThinkingLevel = "medium"
	ThinkingHigh    ThinkingLevel = "high"
	ThinkingXHigh   ThinkingLevel = "xhigh"
	ThinkingMax     ThinkingLevel = "max"
)

// ToolChoice is the portable tool selection policy. The zero value leaves
// the decision to the protocol. It does not grant execution permission.
type ToolChoice string

const (
	ToolChoiceAuto ToolChoice = "auto"
	ToolChoiceNone ToolChoice = "none"
)

// SimpleStreamOptions accepts a normalized reasoning level. Reasoning takes
// precedence over the optional boolean. ProtocolOptions belongs to Stream.
type SimpleStreamOptions struct {
	StreamOptions
	Thinking        *bool
	ThinkingBudgets map[ThinkingLevel]int
	Reasoning       ThinkingLevel
	ToolChoice      ToolChoice
}

// EventType identifies a normalized assistant stream event.
type EventType string

const (
	EventStart         EventType = "start"
	EventTextStart     EventType = "text_start"
	EventTextDelta     EventType = "text_delta"
	EventTextEnd       EventType = "text_end"
	EventThinkingStart EventType = "thinking_start"
	EventThinkingDelta EventType = "thinking_delta"
	EventThinkingEnd   EventType = "thinking_end"
	EventToolCallStart EventType = "toolcall_start"
	EventToolCallDelta EventType = "toolcall_delta"
	EventToolCallEnd   EventType = "toolcall_end"
	EventDone          EventType = "done"
	EventError         EventType = "error"
)

// StreamEvent is a read-only update. ContentIndex identifies a
// block across interleaved deltas. Block is complete on block-end events.
// Done and error carry the final or partial Message, respectively.
type StreamEvent struct {
	Type         EventType
	ContentIndex int
	Delta        string
	Block        Content
	// Partial is the read-only state at this event, including the latest delta.
	Partial AssistantMessage
	Message AssistantMessage
	Err     error
}

// EventStream is a lazy synchronous sequence. Streams created
// by NewEventStream run once. Later iterations receive only the terminal event.
// Cancel the request context to interrupt a blocked read.
type EventStream iter.Seq[StreamEvent]

// ErrStreamInUse indicates that another reader is still consuming the stream.
var ErrStreamInUse = errors.New("ai: response stream is in use")

// NewEventStream wraps a synchronous producer. It must stop when yield returns
// false. An early break cancels consumption. A competing reader fails fast,
// so a callback can never deadlock waiting for its own producer.
func NewEventStream(produce iter.Seq[StreamEvent]) EventStream {
	var mu sync.Mutex
	var started bool
	var final *StreamEvent
	return func(yield func(StreamEvent) bool) {
		mu.Lock()
		if started {
			event := final
			mu.Unlock()
			if event == nil {
				yield(ErrorEvent(AssistantMessage{}, ErrStreamInUse))
			} else {
				yield(*event)
			}
			return
		}
		started = true
		mu.Unlock()

		startedAt := time.Now().UnixMilli()
		partial := AssistantMessage{Timestamp: startedAt}
		// Publish before calling yield: Result is valid inside a done/error callback.
		publish := func(e StreamEvent) {
			mu.Lock()
			final = &e
			mu.Unlock()
		}
		produce(func(e StreamEvent) bool {
			if e.Type == EventStart || e.Type == EventDone || e.Type == EventError {
				if e.Message.Timestamp == 0 {
					e.Message.Timestamp = startedAt
				}
			}
			if e.Type == EventDone || e.Type == EventError {
				publish(e)
				yield(e)
				return false
			}
			if e.Partial.Timestamp == 0 {
				e.Partial.Timestamp = startedAt
			}
			partial = e.Partial
			if !yield(e) {
				publish(ErrorEvent(partial, context.Canceled))
				return false
			}
			return true
		})
		if final == nil {
			e := ErrorEvent(partial, errors.New("ai: stream ended without a terminal event"))
			publish(e)
			yield(e)
		}
	}
}

// Result starts an unread stream or returns its cached terminal result.
// The returned message, like its events, is read-only.
func (s EventStream) Result() (AssistantMessage, error) {
	for e := range s {
		switch e.Type {
		case EventDone:
			return e.Message, nil
		case EventError:
			if e.Err == nil {
				return e.Message, errors.New("ai: stream failed without a cause")
			}
			return e.Message, e.Err
		}
	}
	return AssistantMessage{}, errors.New("ai: stream ended without a terminal event")
}

// StreamFunc is the simple model invocation signature used by agents.
type StreamFunc func(context.Context, Model, Context, SimpleStreamOptions) EventStream

// ProviderStreams binds both entry points of a protocol. Stream accepts
// protocol-specific options. StreamSimple translates portable preferences.
// Both functions must honor ctx and be safe for concurrent calls.
type ProviderStreams struct {
	// Optional operations on a submitted request.
	FetchDeferred  func(context.Context, Model, DeferredHandle, DeferredFetchOptions) EventStream
	CancelDeferred func(context.Context, Model, DeferredHandle, StreamOptions) error
	Stream         func(context.Context, Model, Context, StreamOptions) EventStream
	StreamSimple   StreamFunc
}
