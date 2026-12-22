# gi

[English](README.md) · **简体中文**

gi 是一个 Go SDK，用于在应用中调用大模型、管理多轮对话和执行工具。需要 Go 1.23+。

- [ai](ai/) 提供统一的模型接口，支持 [15 个供应商](docs/guide.zh-CN.md#模型与供应商)。
- [agent-core](agent-core/) 在 `ai` 之上管理对话状态和工具调用。

## 安装

```sh
mkdir gi-demo && cd gi-demo
go mod init example.com/gi-demo
go mod edit -exclude=github.com/tokove/gi/ai@v0.0.0
go get github.com/tokove/gi/ai@5745720 github.com/tokove/gi/agent-core@5745720
```

`agent-core` 依赖的 `ai v0.0.0` 尚未发布。以上命令排除该版本，并将两个模块固定到同一提交。

## 普通对话

在当前目录新建 `main.go`，使用 DeepSeek 完成一次对话。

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

	if err := a.Prompt(context.Background(), "用一句话解释什么是 goroutine。"); err != nil {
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

在 `gi-demo` 目录下用 Bash 输入密钥并运行。每次运行会发起一次付费请求。

```bash
read -rsp 'DEEPSEEK_API_KEY: ' DEEPSEEK_API_KEY && echo
export DEEPSEEK_API_KEY
go mod tidy
go run .
```

继续对话时，复用同一个 `Agent` 调用 `a.Prompt`。不同会话使用独立的 `Agent`。

## 流式输出

保留上面的 `agent.New`，将其后从 `if err := a.Prompt` 到 `fmt.Println(reply.Text())` 的代码替换为以下片段。

```go
a.Subscribe(func(e agent.Event) {
	if e.Type == agent.MessageUpdate && e.AssistantMessageEvent.Type == ai.EventTextDelta {
		fmt.Print(e.AssistantMessageEvent.Delta)
	}
})

if err := a.Prompt(context.Background(), "用一句话解释什么是 goroutine。"); err != nil {
	log.Fatal(err)
}
fmt.Println()
```

同一个回调只需注册一次。每次收到 `EventTextDelta` 时，`Delta` 只包含新增文本。

## 工具调用

[库存查询示例](agent-core/examples/tools/main.go) 使用本地模拟模型，无需密钥。模型请求调用 `stock`，gi 校验参数、执行工具，再将库存数量交给模型生成回答。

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

## 文档

- [模型调用](docs/guide.zh-CN.md#协议与请求选项) · [认证](docs/guide.zh-CN.md#认证) · [用量与错误处理](docs/guide.zh-CN.md#用量与错误处理)
- [事件订阅](docs/guide.zh-CN.md#流式输出) · [工具执行与授权](docs/guide.zh-CN.md#工具声明与执行) · [会话与上下文压缩](docs/guide.zh-CN.md#会话与上下文)
- [本地工具](docs/guide.zh-CN.md#本地工具) · [Skills](docs/guide.zh-CN.md#skills) · [MCP](docs/guide.zh-CN.md#mcp-工具)
- [移植进度](PORTING.md) · [更新日志](CHANGELOG.md) · [MIT 许可证](LICENSE) · [第三方声明](ai/THIRD_PARTY_NOTICES.md)
