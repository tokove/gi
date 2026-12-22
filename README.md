# gi

**English** · [简体中文](README.zh-CN.md)

**Build AI agents that call your Go functions and remember the conversation.** Requires Go 1.23 or later.

When a user asks “How many P1 units are in stock?”, the model can request your `stock` function. gi validates the arguments, runs the tool and sends its result back to the model. The model can then answer “12 units available.” Your application decides which tools to expose and which operations to authorize.

## Try it locally

Run the inventory example with a simulated model on a local HTTP server. No API key or model charges are involved.

```sh
git clone https://github.com/tokove/gi.git
cd gi/agent-core
go run ./examples/tools
```

Expected output

```text
Calling stock
12 units available.
Recorded 5 messages (including tool declarations).
```

[Read the example](agent-core/examples/tools/main.go) · [Learn how to authorize tools](docs/guide.md#tool-execution)

## Installation

Start a new Go project in a fresh terminal. These commands pin both modules to the same commit. This revision of `agent-core` requires an unpublished `ai v0.0.0`, so the example project excludes that version.

```sh
mkdir gi-demo && cd gi-demo
go mod init example.com/gi-demo
go mod edit -exclude=github.com/tokove/gi/ai@v0.0.0
go get github.com/tokove/gi/ai@5745720 github.com/tokove/gi/agent-core@5745720
```

For direct model calls alone, run `go get github.com/tokove/gi/ai@5745720` in your project.

## Build your first agent

Save this as `main.go` in `gi-demo`. The program asks one question and prints the full answer when it arrives.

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

Enter your DeepSeek API key in Bash and run the example. Bash hides the key as you type. This makes **one paid model request**.

```bash
read -rsp 'DEEPSEEK_API_KEY: ' DEEPSEEK_API_KEY && echo
export DEEPSEEK_API_KEY
go mod tidy
go run .
```

`a.Prompt` waits for the turn to finish. To ask a follow-up, call `a.Prompt` again on the same agent. Use a separate agent for each independent conversation.

### Stream the reply

Keep the agent `a` from the previous example. In `main`, replace the code from `if err := a.Prompt` through `fmt.Println(reply.Text())` with this snippet.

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

The callback prints each new piece of text as it arrives. Subscribe once per agent. Registering the same callback on every turn prints each piece multiple times.

[Manage subscriptions](docs/guide.md#stream-replies) · [Add a custom tool](agent-core/examples/tools/main.go) · [Manage sessions](docs/guide.md#optional-session-history)

## Modules and examples

| Module | Use it for | Example |
| --- | --- | --- |
| [ai](ai/) | Direct model calls, streamed or complete replies and usage reporting | [Stream a DeepSeek reply](ai/examples/streaming/main.go) |
| [agent-core](agent-core/) | Multi-turn conversations, tool execution and optional session history on top of `ai` | [Custom tool and session](agent-core/examples/tools/main.go) |

## Provider bindings

gi ships with 15 providers including DeepSeek, OpenAI, Anthropic, Google and OpenRouter. Import the packages you need, register each provider with `models.SetProvider` and select a model with `models.GetModel`.

[All providers, environment variables and protocols](docs/guide.md#provider-bindings) · [Authentication](docs/guide.md#credentials)

## Documentation

- [Model calls and streaming](docs/guide.md#try-a-model) · [Usage and errors](docs/guide.md#usage-and-errors)
- [Agent loop](docs/guide.md#agent-loop) · [Session history, branching and compaction](docs/guide.md#optional-session-history)
- [Local tools](docs/guide.md#local-tools) · [Skills](docs/guide.md#skills) · [Connect MCP tools](docs/guide.md#mcp-tools)
- [Local verification](docs/guide.md#verify-locally) · [Porting status](PORTING.md) · [Changelog](CHANGELOG.md)

## License

[MIT](LICENSE) · [Third-party notices](ai/THIRD_PARTY_NOTICES.md)
