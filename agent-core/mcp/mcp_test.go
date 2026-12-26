package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

func testServer() *sdk.Server {
	return sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1"}, &sdk.ServerOptions{PageSize: 1})
}

func discover(t *testing.T, ctx context.Context, server *sdk.Server) []agent.Tool {
	t.Helper()
	a, b := sdk.NewInMemoryTransports()
	ss, err := server.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	session, tools, err := Connect(ctx, "demo-server", b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return tools
}

func TestDiscoveryAndProgress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server := testServer()
	schema := map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer"}}, "required": []string{"id"}}
	// Keep each call active until its progress arrives. Notifications are
	// asynchronous and a completed call must never receive a late update.
	received := map[string]chan struct{}{}
	for _, name := range []string{"get-item", "get_item", strings.Repeat("long", 15)} {
		received[name] = make(chan struct{})
		server.AddTool(&sdk.Tool{Name: name, InputSchema: schema}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			if string(req.Params.Arguments) != `{"id":42}` {
				return nil, errors.New("invalid input")
			}
			if req.Params.GetProgressToken() == nil {
				return nil, errors.New("missing progress token")
			}
			err := req.Session.NotifyProgress(ctx, &sdk.ProgressNotificationParams{ProgressToken: req.Params.GetProgressToken(), Progress: 1, Total: 2, Message: name})
			if err != nil {
				return nil, err
			}
			select {
			case <-received[name]:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: name}, &sdk.ImageContent{Data: []byte("abc"), MIMEType: "image/png"}}}, nil
		})
	}
	tools := discover(t, ctx, server)
	if len(tools) != 3 {
		t.Fatal(len(tools))
	}
	wantNames := map[string]string{
		"demo-server/get-item": "mcp__demo_server__get_item_0b381718",
		"demo-server/get_item": "mcp__demo_server__get_item_43d38b2f",
	}
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for _, tool := range tools {
		if seen[tool.Name] || len(tool.Name) > 64 || !strings.HasPrefix(tool.Name, "mcp__demo_server__") {
			t.Fatal(tool.Name)
		}
		seen[tool.Name] = true
		if want, ok := wantNames[tool.Label]; ok && want != tool.Name {
			t.Errorf("%s: got %s, want %s", tool.Label, tool.Name, want)
		}
		if _, err := ai.ValidateToolArguments(tool.Tool, ai.ToolCall{Name: tool.Name, Arguments: []byte(`{}`)}); err == nil {
			t.Fatal("missing id accepted")
		}
		args, err := ai.ValidateToolArguments(tool.Tool, ai.ToolCall{Name: tool.Name, Arguments: []byte(`{"id":42}`)})
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var progress string
			r, err := tool.Execute(ctx, "same-id", args, func(update agent.ToolResult) {
				progress = update.Content[0].(ai.TextContent).Text
				close(received[strings.TrimPrefix(tool.Label, "demo-server/")])
			})
			if err != nil || r.IsError || len(r.Content) != 2 {
				t.Errorf("%+v %v", r, err)
				return
			}
			want := strings.TrimPrefix(tool.Label, "demo-server/")
			if progress != want || r.Content[0].(ai.TextContent).Text != want || r.Content[1].(ai.ImageContent).Data != "YWJj" {
				t.Errorf("want %s, got %q: %+v", want, progress, r)
			}
		}()
	}
	wg.Wait()
}

func TestInFlightCancellation(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	server := testServer()
	started, stopped := make(chan struct{}), make(chan struct{})
	server.AddTool(&sdk.Tool{Name: "wait", InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, _ *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return nil, ctx.Err()
	})
	tool := discover(t, ctx, server)[0]
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := tool.Execute(call, "call", map[string]any{}, nil); done <- err }()
	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		t.Fatal("tool not started")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("call not canceled")
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("server not canceled")
	}
}

func TestStreamableHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server := testServer()
	server.AddTool(&sdk.Tool{Name: "reject", OutputSchema: map[string]any{"type": "object"}, InputSchema: map[string]any{"type": "object"}}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "declined"}}, StructuredContent: map[string]any{"ok": false}}, nil
	})
	httpServer := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil))
	defer httpServer.Close()
	session, tools, err := Connect(ctx, "local", &sdk.StreamableClientTransport{Endpoint: httpServer.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if len(tools) != 1 || tools[0].Name != "mcp__local__reject" || len(tools[0].OutputSchema) == 0 {
		t.Fatal(tools)
	}
	r, err := tools[0].Execute(ctx, "call", map[string]any{}, nil)
	if err != nil || !r.IsError || r.Content[0].(ai.TextContent).Text != "declined" || r.Details.(ToolDetails).StructuredContent == nil || r.StructuredContent == nil {
		t.Fatal(r, err)
	}
}

func TestResultConversion(t *testing.T) {
	r := convert("s", "t", &sdk.CallToolResult{StructuredContent: map[string]any{"ok": true}})
	if r.Content[0].(ai.TextContent).Text != `{"ok":true}` {
		t.Fatal(r)
	}
	r = convert("s", "t", &sdk.CallToolResult{Content: []sdk.Content{
		&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{Text: "start" + strings.Repeat("汉", 10000) + "end"}},
		&sdk.ImageContent{Data: []byte("abc"), MIMEType: "image/png"},
	}})
	got := r.Content[0].(ai.TextContent).Text
	if !utf8.ValidString(got) || len(got) > 20*1024 || !strings.HasPrefix(got, "start") || !strings.HasSuffix(got, "end") || len(r.Content) != 2 {
		t.Fatal(len(got))
	}
}

func TestStdio(t *testing.T) {
	if os.Getenv("GI_MCP_TEST_CHILD") == "1" {
		server := testServer()
		server.AddTool(&sdk.Tool{Name: "hello", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "hello"}}}, nil
		})
		if err := server.Run(context.Background(), &sdk.StdioTransport{}); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestStdio$")
	cmd.Env = append(os.Environ(), "GI_MCP_TEST_CHILD=1")
	session, tools, err := Connect(ctx, "child", &sdk.CommandTransport{Command: cmd})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if len(tools) != 1 {
		t.Fatal(len(tools))
	}
	r, err := tools[0].Execute(ctx, "id", nil, nil)
	if err != nil || len(r.Content) != 1 || r.Content[0].(ai.TextContent).Text != "hello" {
		t.Fatal(r, err)
	}
}

func TestNamesIndependentOfDiscoveryOrder(t *testing.T) {
	names := []string{"get-item", "get_item", "plain", strings.Repeat("x", 70)}
	makeTools := func(names ...string) []agent.Tool {
		var tools []agent.Tool
		for _, name := range names {
			tools = append(tools, agent.Tool{Tool: ai.Tool{Name: name}})
		}
		return tools
	}
	forward := makeTools(names...)
	backward := makeTools(names[3], names[2], names[1], names[0])
	for _, tools := range [][]agent.Tool{forward, backward} {
		if err := assignToolNames("docs", tools); err != nil {
			t.Fatal(err)
		}
	}
	for i, tool := range forward {
		if tool.Name != backward[len(forward)-1-i].Name {
			t.Fatalf("name changed for %s", names[i])
		}
	}
	if forward[2].Name != "mcp__docs__plain" || len(forward[3].Name) != 64 {
		t.Fatal("unexpected plain or long name")
	}
	if err := assignToolNames("docs", makeTools("same", "same")); err == nil {
		t.Fatal("accepted duplicate tools")
	}
}

func TestRefreshTools(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server := testServer()
	received := make(chan struct{})
	register := func(name string) {
		server.AddTool(&sdk.Tool{Name: name, InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			if token := req.Params.GetProgressToken(); token != nil {
				if err := req.Session.NotifyProgress(ctx, &sdk.ProgressNotificationParams{ProgressToken: token, Progress: 1, Message: name}); err != nil {
					return nil, err
				}
				select {
				case <-received:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: name}}}, nil
		})
	}
	register("old")
	a, b := sdk.NewInMemoryTransports()
	ss, err := server.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	session, old, err := Connect(ctx, "demo", b)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	stopped, stop := context.WithCancel(ctx)
	stop()
	if tools, err := RefreshTools(stopped, "demo", session); !errors.Is(err, context.Canceled) || tools != nil {
		t.Fatal(tools, err)
	}
	if _, err := old[0].Execute(ctx, "old", nil, nil); err != nil {
		t.Fatal(err)
	}
	server.RemoveTools("old")
	register("new-tool")
	register("new_tool")
	tools, err := RefreshTools(ctx, "demo", session)
	if err != nil || len(tools) != 2 || tools[0].Name == tools[1].Name || len(old) != 1 || old[0].Name != "mcp__demo__old" {
		t.Fatal(tools, old, err)
	}
	var message string
	r, err := tools[0].Execute(ctx, "new", nil, func(update agent.ToolResult) {
		message = update.Content[0].(ai.TextContent).Text
		close(received)
	})
	if err != nil || "demo/"+message != tools[0].Label || r.Content[0].(ai.TextContent).Text != message {
		t.Fatal(message, r, err)
	}
	server.RemoveTools("new-tool", "new_tool")
	tools, err = RefreshTools(ctx, "demo", session)
	if err != nil || len(tools) != 0 {
		t.Fatal(tools, err)
	}
}
