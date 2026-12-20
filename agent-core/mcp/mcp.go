// Package mcp exposes explicitly selected MCP tools through agent.Tool.
package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

// Connect initializes a trusted transport and discovers direct tools. The caller
// chooses which tools to expose and closes the session after all calls finish.
// Give each server a distinct namespace after replacing punctuation with '_'.
// The context controls discovery. Each invocation uses its own context.
func Connect(ctx context.Context, server string, transport sdk.Transport) (*sdk.ClientSession, []agent.Tool, error) {
	if strings.TrimSpace(server) == "" || transport == nil {
		return nil, nil, errors.New("mcp: missing server name or transport")
	}
	var pending sync.Map
	var seq atomic.Uint64
	client := sdk.NewClient(&sdk.Implementation{Name: "gi", Version: "dev"}, &sdk.ClientOptions{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ProgressNotificationHandler: func(_ context.Context, req *sdk.ProgressNotificationClientRequest) {
			p := req.Params
			token, ok := p.ProgressToken.(string)
			if !ok {
				return
			}
			if v, ok := pending.Load(token); ok {
				v.(*progress).notify(p)
			}
		},
	})
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, nil, err
	}
	var tools []agent.Tool
	used := make(map[string]bool)
	for remote, err := range session.Tools(ctx, nil) {
		if err != nil {
			session.Close()
			return nil, nil, err
		}
		if remote == nil || remote.Name == "" {
			session.Close()
			return nil, nil, errors.New("mcp: missing tool name")
		}
		original := remote.Name
		name := toolName(server, original, used)
		if used[name] {
			session.Close()
			return nil, nil, errors.New("mcp: duplicate tool name")
		}
		used[name] = true
		schema, err := inputSchema(remote.InputSchema)
		if err != nil {
			session.Close()
			return nil, nil, fmt.Errorf("mcp: invalid schema for %s: %w", name, err)
		}
		tools = append(tools, agent.Tool{
			Tool:  ai.Tool{Name: name, Description: remote.Description, Parameters: schema},
			Label: server + "/" + original,
			Execute: func(ctx context.Context, _ string, args map[string]any, update func(agent.ToolResult)) (agent.ToolResult, error) {
				if err := ctx.Err(); err != nil {
					return agent.ToolResult{}, err
				}
				params := &sdk.CallToolParams{Name: original, Arguments: args}
				if update != nil {
					token := strconv.FormatUint(seq.Add(1), 10)
					p := &progress{update: update}
					pending.Store(token, p)
					defer func() {
						pending.Delete(token)
						p.mu.Lock()
						p.update = nil
						p.mu.Unlock()
					}()
					// The SDK setter populates an existing metadata map.
					params.Meta = sdk.Meta{}
					params.SetProgressToken(token)
				}
				resp, err := session.CallTool(ctx, params)
				if ctx.Err() != nil {
					return agent.ToolResult{}, ctx.Err()
				}
				if err != nil {
					return agent.ToolResult{}, err
				}
				return convert(server, original, resp), nil
			},
		})
	}
	return session, tools, nil
}

// Serialize progress delivery with teardown so callbacks never outlive Execute.
type progress struct {
	mu     sync.Mutex
	update func(agent.ToolResult)
}

func (p *progress) notify(params *sdk.ProgressNotificationParams) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.update == nil {
		return
	}
	text := params.Message
	if text == "" {
		text = fmt.Sprintf("Progress %g", params.Progress)
		if params.Total != 0 {
			text += fmt.Sprintf("/%g", params.Total)
		}
	}
	p.update(agent.ToolResult{Content: []ai.Content{ai.TextContent{Text: text}}})
}

var unsafeName = regexp.MustCompile(`[^a-zA-Z0-9_]`)

func toolName(server, tool string, used map[string]bool) string {
	name := unsafeName.ReplaceAllString("mcp__"+server+"__"+tool, "_")
	if len(name) <= 64 && !used[name] {
		return name
	}
	sum := sha256.Sum256([]byte(server + "\x00" + tool))
	return fmt.Sprintf("%s_%x", name[:min(55, len(name))], sum[:4])
}

func inputSchema(schema any) (json.RawMessage, error) {
	data, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, errors.New("expected object schema")
	}
	if obj["type"] == nil {
		obj["type"] = json.RawMessage(`"object"`)
	}
	if string(obj["type"]) != `"object"` {
		return nil, errors.New("expected object schema")
	}
	if obj["properties"] == nil {
		obj["properties"] = json.RawMessage(`{}`)
	}
	return json.Marshal(obj)
}
