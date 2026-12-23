package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/tokove/gi/ai"
)

// RunToolCallOptions supplies the tools and hooks for a single call. Tools
// is the explicit allowlist. Context and AssistantMessage are read-only hook
// inputs. OnUpdate receives progress synchronously during execution.
type RunToolCallOptions struct {
	Tools            []Tool
	Context          Context
	AssistantMessage ai.AssistantMessage
	BeforeToolCall   func(context.Context, ToolCallContext) (BeforeToolCallResult, error)
	AfterToolCall    func(context.Context, ToolCallContext, ToolResult) (AfterToolCallResult, error)
	MissingToolError func(ai.ToolCall) string
	OnUpdate         func(ToolResult)
}

// ToolCallOutcome contains the original call and the final result.
// Duration covers execution only and is zero for rejected calls.
type ToolCallOutcome struct {
	ToolCall ai.ToolCall
	Result   ToolResult
	Duration time.Duration
}

// RunToolCall uses the loop's validation, authorization and result hooks.
// It adds no messages and emits no agent events. Cancellation and failures
// return a result with IsError set. The host must forward its permission hooks.
func RunToolCall(ctx context.Context, call ai.ToolCall, opts RunToolCallOptions) ToolCallOutcome {
	cfg := LoopConfig{BeforeToolCall: opts.BeforeToolCall, AfterToolCall: opts.AfterToolCall, MissingToolError: opts.MissingToolError}
	c := resolveCall(opts.Tools, call)
	c.prepare(ctx, opts.Context, opts.AssistantMessage, cfg, call.ID == "")
	if c.ready {
		c.execute(ctx, cfg, func(e Event) {
			if opts.OnUpdate != nil {
				opts.OnUpdate(e.Result)
			}
		})
	}
	return ToolCallOutcome{ToolCall: call, Result: c.result, Duration: c.duration}
}

func resolveCall(tools []Tool, call ai.ToolCall) *preparedCall {
	c := &preparedCall{info: ToolCallContext{ToolCall: call}}
	for _, tool := range tools {
		if tool.Name == call.Name {
			c.tool = tool
			break
		}
	}
	return c
}

type preparedCall struct {
	info     ToolCallContext
	tool     Tool
	result   ToolResult
	ready    bool
	duration time.Duration
}

func failure(reason string) ToolResult {
	return ToolResult{IsError: true, Content: []ai.Content{ai.TextContent{Text: reason}}}
}

func validatedArguments(tool Tool, call ai.ToolCall) (map[string]any, error) {
	if tool.PrepareArguments != nil && call.ArgumentsError == "" {
		invalid := errors.New("Tool argument preparation failed")
		if !json.Valid(call.Arguments) {
			return nil, invalid
		}
		dec := json.NewDecoder(bytes.NewReader(call.Arguments))
		dec.UseNumber()
		var args map[string]any
		if dec.Decode(&args) != nil || args == nil {
			return nil, invalid
		}
		args, err := tool.PrepareArguments(args)
		if err != nil {
			return nil, invalid
		}
		call.Arguments, err = json.Marshal(args)
		if err != nil {
			return nil, invalid
		}
	}
	return ai.ValidateToolArguments(tool.Tool, call)
}

func (c *preparedCall) prepare(ctx context.Context, current Context, msg ai.AssistantMessage, cfg LoopConfig, invalidID bool) {
	defer func() {
		if recover() != nil {
			c.result = failure("Tool preparation failed")
			c.ready = false
		}
	}()
	call := c.info.ToolCall
	switch {
	case ctx.Err() != nil:
		c.result = failure("Operation aborted")
		return
	case msg.StopReason == ai.StopReasonLength:
		c.result = failure("The response reached its token limit. Reissue this tool call with complete arguments.")
		return
	case invalidID:
		c.result = failure("Missing or duplicate tool call ID")
		return
	case c.tool.Execute == nil:
		reason := ""
		if cfg.MissingToolError != nil {
			reason = cfg.MissingToolError(call)
		}
		if reason == "" {
			reason = "Unknown or disabled tool: " + call.Name
		}
		c.result = failure(reason)
		return
	}
	args, err := validatedArguments(c.tool, call)
	if err != nil {
		c.result = failure(err.Error())
		return
	}
	if ctx.Err() != nil {
		c.result = failure("Operation aborted")
		return
	}
	c.info.Args = args
	if cfg.BeforeToolCall != nil || cfg.AfterToolCall != nil {
		c.info.Context = snapshot(current)
		c.info.AssistantMessage = msg
	}
	if cfg.BeforeToolCall != nil {
		decision, err := cfg.BeforeToolCall(ctx, c.info)
		if ctx.Err() != nil {
			c.result = failure("Operation aborted")
			return
		}
		if err != nil {
			c.result = failure("Tool authorization failed")
			return
		}
		if decision.Block {
			if decision.Reason == "" {
				decision.Reason = "Tool execution was blocked"
			}
			c.result = failure(decision.Reason)
			c.result.Terminate = decision.Terminate
			return
		}
	}
	c.ready = true
}

func (c *preparedCall) invoke(ctx context.Context, emit EventSink) (result ToolResult) {
	call := c.info.ToolCall
	var mu sync.Mutex
	accepting := true
	start := time.Now()
	defer func() {
		c.duration = time.Since(start)
		mu.Lock()
		accepting = false
		mu.Unlock()
		if recover() != nil {
			result = failure("Tool execution failed")
		}
	}()
	result, err := c.tool.Execute(ctx, call.ID, c.info.Args, func(partial ToolResult) {
		mu.Lock()
		defer mu.Unlock()
		if accepting && ctx.Err() == nil {
			emit(Event{Type: EventToolExecutionUpdate, ToolCall: call, Result: partial})
		}
	})
	if err != nil {
		return failure("Tool execution failed")
	}
	return result
}

func (c *preparedCall) execute(ctx context.Context, cfg LoopConfig, emit EventSink) {
	if ctx.Err() != nil {
		c.result = failure("Operation aborted")
		return
	}
	c.result = c.invoke(ctx, emit)
	defer func() {
		if recover() != nil {
			c.result = failure("Tool result processing failed")
		}
		if ctx.Err() != nil {
			c.result = failure("Operation aborted")
		}
	}()
	if cfg.AfterToolCall != nil && ctx.Err() == nil {
		patch, err := cfg.AfterToolCall(ctx, c.info, c.result)
		if err != nil {
			c.result = failure("Tool result processing failed")
			return
		}
		if patch.Content != nil {
			c.result.Content = patch.Content
		}
		if patch.Content != nil || patch.StructuredContent != nil {
			c.result.StructuredContent = patch.StructuredContent
		}
		if patch.Details != nil {
			c.result.Details = patch.Details
		}
		if patch.Usage != nil {
			c.result.Usage = patch.Usage
		}
		if patch.IsError != nil {
			c.result.IsError = *patch.IsError
		}
		if patch.Terminate != nil {
			c.result.Terminate = *patch.Terminate
		}
	}
}

func (c *preparedCall) end(emit EventSink) {
	emit(Event{Type: EventToolExecutionEnd, ToolCall: c.info.ToolCall, Result: c.result, Duration: c.duration})
}

func (c *preparedCall) publish(emit EventSink) ai.ToolResultMessage {
	m := ai.ToolResultMessage{
		Timestamp:  time.Now().UnixMilli(),
		ToolCallID: c.info.ToolCall.ID,
		ToolName:   c.info.ToolCall.Name,
		Content:    c.result.Content,
		Details:    c.result.Details,
		Usage:      c.result.Usage,
		Duration:   c.duration,
		IsError:    c.result.IsError,
	}
	emit(Event{Type: EventMessageStart, Message: m})
	emit(Event{Type: EventMessageEnd, Message: m})
	return m
}

func executeToolCalls(ctx context.Context, current Context, msg ai.AssistantMessage, cfg LoopConfig, emit EventSink) ([]ai.ToolResultMessage, bool) {
	sequential := cfg.ToolExecution == ToolSequential || msg.StopReason == ai.StopReasonLength
	var calls []*preparedCall
	counts := make(map[string]int)
	for _, block := range msg.Content {
		call, ok := block.(ai.ToolCall)
		if !ok {
			continue
		}
		counts[call.ID]++
		c := resolveCall(current.Tools, call)
		if c.tool.ExecutionMode == ToolSequential {
			sequential = true
		}
		calls = append(calls, c)
	}
	if len(calls) == 0 {
		return nil, false
	}
	results := make([]ai.ToolResultMessage, 0, len(calls))
	for _, c := range calls {
		call := c.info.ToolCall
		emit(Event{Type: EventToolExecutionStart, ToolCall: call})
		c.prepare(ctx, current, msg, cfg, call.ID == "" || counts[call.ID] != 1)
		if sequential {
			if c.ready {
				c.execute(ctx, cfg, emit)
			}
			c.end(emit)
			results = append(results, c.publish(emit))
		} else if !c.ready {
			c.end(emit)
		}
	}
	if !sequential {
		var wg sync.WaitGroup
		var mu sync.Mutex
		send := func(event Event) {
			mu.Lock()
			defer mu.Unlock()
			emit(event)
		}
		for _, c := range calls {
			if !c.ready {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				c.execute(ctx, cfg, send)
				c.end(send)
			}()
		}
		wg.Wait()
		for _, c := range calls {
			results = append(results, c.publish(emit))
		}
	}
	for _, c := range calls {
		if !c.result.Terminate {
			return results, true
		}
	}
	return results, false
}
