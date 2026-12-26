<p align="center">
  <img src="docs/gi.svg" alt="gi" width="128" height="128">
</p>

<p align="center">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
</p>

gi is a lightweight Go SDK for building agents that hold conversations, stream replies and call tools. It supports [15 model providers](docs/guide.md#provider-bindings), including DeepSeek, OpenAI and Anthropic.

**agent-core · Go 1.26+** · **ai · Go 1.23+** · [v0.2.0](CHANGELOG.md) · [User guide](docs/guide.md) · [Try without an API key](#tool-calls)

## Installation

| Use case | Module | Install in an existing Go project |
| --- | --- | --- |
| Build an agent with conversation history and tools | [agent-core](agent-core/) | `go get github.com/tokove/gi/agent-core` |
| Call models directly | [ai](ai/) | `go get github.com/tokove/gi/ai` |

## Basic chat

Start a new project for this example. Installing `agent-core` also brings in `ai`.

```sh
mkdir gi-demo && cd gi-demo
go mod init example.com/gi-demo
go get github.com/tokove/gi/agent-core
```

Save this as `main.go`. The call to `a.Prompt` waits for the turn to finish. Read the conversation history from `a.State().Messages`.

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
	model, err := models.Model("deepseek", "deepseek-flash")
	if err != nil {
		log.Fatal(err)
	}

	a := agent.New(agent.Config{
		Loop: agent.LoopConfig{Model: model, Stream: models.StreamSimple},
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

Enter your DeepSeek API key in Bash and run the program. Each run makes one paid request.

```bash
read -rsp 'DEEPSEEK_API_KEY: ' DEEPSEEK_API_KEY && echo
export DEEPSEEK_API_KEY
go mod tidy
go run .
```

Call `a.Prompt` again on the same agent to continue the conversation. Use a separate agent for each independent conversation.

## Streaming

The example uses the unreleased callback signature. With v0.2.0, use `func(e agent.Event)` instead.

Keep the `agent.New` call above and replace the rest of the body of `main` with this snippet. Subscribe once to print each new piece of text as it arrives.

```go
a.Subscribe(func(_ context.Context, e agent.Event) {
	if e.Type == agent.EventMessageUpdate && e.StreamEvent.Type == ai.EventTextDelta {
		fmt.Print(e.StreamEvent.Delta)
	}
})

if err := a.Prompt(context.Background(), "Explain a goroutine in one sentence."); err != nil {
	log.Fatal(err)
}
fmt.Println()
```

## Tool calls

Run the [inventory example](agent-core/examples/tools/main.go) in a Go project that already depends on `agent-core`. No API key is required.

```sh
go run github.com/tokove/gi/agent-core/examples/tools
```

A simulated model requests the `stock` tool. gi validates the arguments, runs the tool and sends the result back to the model for its reply.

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
