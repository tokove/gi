# gi

**English** · [简体中文](README.zh-CN.md)

gi is a Go SDK for calling language models, managing multi-turn conversations and running tools in your application. Requires Go 1.23+.

- [ai](ai/) provides a common model API across [15 providers](docs/guide.md#provider-bindings).
- [agent-core](agent-core/) manages conversation state and tool calls on top of `ai`.

## Installation

```sh
mkdir gi-demo && cd gi-demo
go mod init example.com/gi-demo
go mod edit -exclude=github.com/tokove/gi/ai@v0.0.0
go get github.com/tokove/gi/ai@5745720 github.com/tokove/gi/agent-core@5745720
```

This revision of `agent-core` requires an unpublished `ai v0.0.0`. The commands above exclude that version and pin both modules to the same commit.

## Basic chat

Save this DeepSeek example as `main.go` in the current directory.

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/providers/deepseek"
)

func main() {
	models := ai.NewModels()
	if err := models.SetProvider(deepseek.New()); err != nil {
		log.Fatal(err)
	}
	model, err := models.GetModel("deepseek", "deepseek-flash")
	if err != nil {
		log.Fatal(err)
	}

	a := agent.New(agent.Options{
		LoopConfig: agent.LoopConfig{Model: model, Stream: models.StreamSimple},
	})

	if err := a.Prompt(context.Background(), "Explain a goroutine in one sentence."); err != nil {
		log.Fatal(err)
	}

	messages := a.State().Messages
	reply, ok := messages[len(messages)-1].(ai.AssistantMessage)
	if !ok {
		log.Fatal("expected an assistant reply")
	}
	fmt.Println(reply.Text())
}
```

In `gi-demo`, enter your key in Bash and run the program. Each run makes one paid request.

```bash
read -rsp 'DEEPSEEK_API_KEY: ' DEEPSEEK_API_KEY && echo
export DEEPSEEK_API_KEY
go mod tidy
go run .
```

Call `a.Prompt` again on the same agent to continue the conversation. Use a separate agent for each independent conversation.

## Streaming

Keep the `agent.New` call above. Replace the code from `if err := a.Prompt` through `fmt.Println(reply.Text())` with this snippet.

```go
a.Subscribe(func(e agent.Event) {
	if e.Type == agent.MessageUpdate && e.AssistantMessageEvent.Type == ai.EventTextDelta {
		fmt.Print(e.AssistantMessageEvent.Delta)
	}
})

if err := a.Prompt(context.Background(), "Explain a goroutine in one sentence."); err != nil {
	log.Fatal(err)
}
fmt.Println()
```

Register the callback once per agent. Each `EventTextDelta` carries only the new text in `Delta`.

## Tool calls

The [inventory example](agent-core/examples/tools/main.go) uses a local simulated model and requires no API key. When the model requests `stock`, gi validates the arguments, runs the tool and returns the count to the model for its reply.

```sh
git clone https://github.com/tokove/gi.git
cd gi/agent-core
go run ./examples/tools
```

```text
Calling stock
12 units available.
Recorded 5 messages (including tool declarations).
```

## Documentation

- [Model calls](docs/guide.md#try-a-model) · [Authentication](docs/guide.md#credentials) · [Usage and errors](docs/guide.md#usage-and-errors)
- [Event subscriptions](docs/guide.md#stream-replies) · [Tool execution and authorization](docs/guide.md#tool-execution) · [Sessions and compaction](docs/guide.md#optional-session-history)
- [Local tools](docs/guide.md#local-tools) · [Skills](docs/guide.md#skills) · [MCP](docs/guide.md#mcp-tools)
- [Porting status](PORTING.md) · [Changelog](CHANGELOG.md) · [MIT license](LICENSE) · [Third-party notices](ai/THIRD_PARTY_NOTICES.md)
