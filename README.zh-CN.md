<p align="center">
  <img src="docs/gi.svg" alt="gi" width="128" height="128">
</p>

<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong>
</p>

gi 是一个轻量的 Go 智能体 SDK，支持多轮对话、流式输出和工具调用。内置 DeepSeek、OpenAI、Anthropic 等 [23 家模型供应商](docs/guide.zh-CN.md#模型与供应商)。

**agent-core · Go 1.26+** · **ai · Go 1.23+** · [v0.2.0](CHANGELOG.md) · [使用指南](docs/guide.zh-CN.md) · [免密钥示例](#工具调用)

## 安装

| 用途 | 模块 | 在已有 Go 项目中安装 |
| --- | --- | --- |
| 构建智能体，管理对话和工具 | [agent-core](agent-core/) | `go get github.com/tokove/gi/agent-core` |
| 只调用模型 | [ai](ai/) | `go get github.com/tokove/gi/ai` |

## 普通对话

从零创建示例项目。安装 `agent-core` 会自动引入 `ai`。

```sh
mkdir gi-demo && cd gi-demo
go mod init example.com/gi-demo
go get github.com/tokove/gi/agent-core
```

将以下代码保存为 `main.go`。`a.Prompt` 等待本轮结束，`a.State().Messages` 保存对话历史。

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

在 Bash 中输入 DeepSeek API 密钥并运行。每次运行会发起一次付费请求。

```bash
read -rsp 'DEEPSEEK_API_KEY: ' DEEPSEEK_API_KEY && echo
export DEEPSEEK_API_KEY
go mod tidy
go run .
```

继续对话时，在同一个智能体上再次调用 `a.Prompt`。不同会话各用一个智能体。

## 流式输出

以下示例使用开发版回调签名。使用 v0.2.0 时，回调写成 `func(e agent.Event)`。

保留上面的 `agent.New`，将 `main` 中创建智能体之后的代码替换为以下片段。只需订阅一次，回调会逐段打印新增文本。

```go
a.Subscribe(func(_ context.Context, e agent.Event) {
	if e.Type == agent.EventMessageUpdate && e.StreamEvent.Type == ai.EventTextDelta {
		fmt.Print(e.StreamEvent.Delta)
	}
})

if err := a.Prompt(context.Background(), "用一句话解释什么是 goroutine。"); err != nil {
	log.Fatal(err)
}
fmt.Println()
```

## 工具调用

在已安装 `agent-core` 的 Go 项目中运行[库存查询示例](agent-core/examples/tools/main.go)，无需 API 密钥。

```sh
go run github.com/tokove/gi/agent-core/examples/tools
```

本地模拟模型请求调用 `stock`。gi 校验参数、执行工具，并将结果交回模型生成回答。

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
