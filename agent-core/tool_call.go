package agent

import (
	"context"
	"sync"
	"time"

	"github.com/tokove/gi/ai"
)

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

func (c *preparedCall) prepare(ctx context.Context, current Context, msg ai.AssistantMessage, cfg LoopConfig, invalidID bool) {
	call := c.info.ToolCall
	switch {
	case ctx.Err() != nil:
		c.result = failure("Operation aborted")
		return
	case msg.StopReason == ai.Length:
		c.result = failure("The response reached its token limit. Reissue this tool call with complete arguments.")
		return
	case invalidID:
		c.result = failure("Missing or duplicate tool call ID")
		return
	case c.tool.Execute == nil:
		c.result = failure("Unknown or disabled tool: " + call.Name)
		return
	}
	args, err := ai.ValidateToolArguments(c.tool.Tool, call)
	if err != nil {
		c.result = failure(err.Error())
		return
	}
	c.info.Args = args
	if cfg.BeforeToolCall != nil || cfg.AfterToolCall != nil {
		c.info.Context = snapshot(current)
		c.info.AssistantMessage = msg
	}
	if cfg.BeforeToolCall != nil {
		decision, err := cfg.BeforeToolCall(ctx, c.info)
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

func (c *preparedCall) execute(ctx context.Context, cfg LoopConfig, emit EventSink) {
	if ctx.Err() != nil {
		c.result = failure("Operation aborted")
		return
	}
	call := c.info.ToolCall
	start := time.Now()
	// Isolate a panic in host code, including tools running on worker goroutines.
	// Never replay the call or send panic details to the model.
	defer func() {
		if recover() != nil {
			c.result = failure("Tool execution failed")
		}
		c.duration = time.Since(start)
	}()
	result, err := c.tool.Execute(ctx, call.ID, c.info.Args, func(partial ToolResult) {
		if ctx.Err() == nil {
			emit(Event{Type: ToolExecutionUpdate, ToolCall: call, Result: partial})
		}
	})
	if err != nil {
		result = failure("Tool execution failed")
	}
	if ctx.Err() != nil {
		c.result = failure("Operation aborted")
		return
	}
	if cfg.AfterToolCall != nil {
		result, err = cfg.AfterToolCall(ctx, c.info, result)
		if err != nil {
			result = failure("Tool result processing failed")
		}
	}
	c.result = result
}

func (c *preparedCall) end(emit EventSink) {
	emit(Event{Type: ToolExecutionEnd, ToolCall: c.info.ToolCall, Result: c.result, Duration: c.duration})
}

func (c *preparedCall) publish(emit EventSink) ai.ToolResultMessage {
	m := ai.ToolResultMessage{
		Timestamp:  time.Now().UnixMilli(),
		ToolCallID: c.info.ToolCall.ID,
		ToolName:   c.info.ToolCall.Name,
		Content:    c.result.Content,
		Details:    c.result.Details,
		IsError:    c.result.IsError,
	}
	emit(Event{Type: MessageStart, Message: m})
	emit(Event{Type: MessageEnd, Message: m})
	return m
}

func executeToolCalls(ctx context.Context, current Context, msg ai.AssistantMessage, cfg LoopConfig, emit EventSink) ([]ai.ToolResultMessage, bool) {
	sequential := cfg.ToolExecution == Sequential || msg.StopReason == ai.Length
	var calls []*preparedCall
	counts := make(map[string]int)
	for _, block := range msg.Content {
		call, ok := block.(ai.ToolCall)
		if !ok {
			continue
		}
		counts[call.ID]++
		c := &preparedCall{info: ToolCallContext{ToolCall: call}}
		for _, tool := range current.Tools {
			if tool.Name == call.Name {
				c.tool = tool
				if tool.ExecutionMode == Sequential {
					sequential = true
				}
				break
			}
		}
		calls = append(calls, c)
	}
	if len(calls) == 0 {
		return nil, false
	}
	results := make([]ai.ToolResultMessage, 0, len(calls))
	for _, c := range calls {
		call := c.info.ToolCall
		emit(Event{Type: ToolExecutionStart, ToolCall: call})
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
