// Package ai provides model discovery and streaming, tool-aware model calls.
// Callers own conversation history and execute any tools requested by the model.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"strings"
)

// Model identifies a catalog entry. Provider and API select the service and
// wire protocol respectively. A zero token limit means unspecified.
type Model struct {
	ID, Name, Provider, API  string
	Reasoning                bool
	Input                    []string
	ContextWindow, MaxTokens int
}

// Context is the input to one model call. Treat its messages, tools and
// associated slices as read-only until the stream has returned.
type Context struct {
	SystemPrompt string
	Messages     []Message
	Tools        []Tool
}

// Message is one turn of the transcript, represented by a value of one of
// the four message types below.
type Message interface {
	Role() string
}

// Content is a text, thinking, image or tool call block.
type Content interface {
	content()
}

type TextContent struct{ Text string }
type ThinkingContent struct{ Thinking string }

// ImageContent carries base64-encoded image data without a URL prefix.
type ImageContent struct{ Data, MIMEType string }

// ToolCall preserves the original JSON, including large integers. The caller
// must validate arguments against the tool schema before executing the tool.
type ToolCall struct {
	ID, Name  string
	Arguments json.RawMessage
}

func (TextContent) content()     {}
func (ThinkingContent) content() {}
func (ImageContent) content()    {}
func (ToolCall) content()        {}

type SystemMessage struct{ Text string }
type UserMessage struct{ Content []Content }

type AssistantMessage struct {
	Content                   []Content
	API, Provider, Model      string
	ResponseID, ResponseModel string
	Usage                     Usage
	StopReason                StopReason
}

type ToolResultMessage struct {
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
	return UserMessage{Content: []Content{TextContent{Text: text}}}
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

// Usage counts uncached input separately from cache reads and writes.
// Reasoning tokens, when reported, are included in Output.
type Usage struct {
	Input, Output, CacheRead, CacheWrite, Reasoning, TotalTokens int
}

type StopReason string

const (
	Stop    StopReason = "stop"
	Length  StopReason = "length"
	ToolUse StopReason = "toolUse"
	Error   StopReason = "error"
	Aborted StopReason = "aborted"
)

// StreamOptions overrides provider defaults for one call. A nil Temperature
// leaves sampling to the service. Do not log options containing credentials.
type StreamOptions struct {
	APIKey      string
	MaxTokens   int
	Temperature *float64
	HTTPClient  *http.Client
}

// SimpleStreamOptions adds a provider-neutral reasoning preference.
// A nil Thinking leaves the model's default unchanged.
type SimpleStreamOptions struct {
	StreamOptions
	Thinking *bool
}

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

// AssistantMessageEvent is a read-only update. ContentIndex identifies a
// block across interleaved deltas. Block is complete on block-end events.
// Done and error carry the final or partial Message, respectively.
type AssistantMessageEvent struct {
	Type         EventType
	ContentIndex int
	Delta        string
	Block        Content
	Message      AssistantMessage
	Err          error
}

// AssistantMessageEventStream runs synchronously on iteration. Consume it
// once. Break to release resources early or cancel the request context to
// interrupt a blocked read. A producer must stop when yield returns false.
type AssistantMessageEventStream iter.Seq[AssistantMessageEvent]

// Result consumes the stream and returns the terminal message. Do not call
// Result after iterating the same stream.
func (s AssistantMessageEventStream) Result() (AssistantMessage, error) {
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
type StreamFunc func(context.Context, Model, Context, SimpleStreamOptions) AssistantMessageEventStream
