# gi

[English](README.md) · **简体中文**

**用 Go 给应用添加能调用工具、记住对话的 AI 智能体。** 需要 Go 1.23 或更高版本。

例如，用户问「P1 还有多少库存？」时，模型可以请求调用你提供的 `stock` 函数。gi 校验参数、执行工具，再把结果发回模型，生成「还有 12 件」这样的回答。你决定开放哪些工具、允许哪些操作。

## 快速体验

在本地跑一遍上面的库存查询。示例用本地 HTTP 服务模拟模型，无需 API 密钥，也不会产生模型费用。

```sh
git clone https://github.com/tokove/gi.git
cd gi/agent-core
go run ./examples/tools
```

预期输出

```text
Calling stock
12 units available.
Recorded 5 messages (including tool declarations).
```

[查看完整示例](agent-core/examples/tools/main.go) · [了解工具执行与授权](docs/guide.zh-CN.md#工具声明与执行)

## 安装

在新终端中创建一个独立的 Go 项目。下面的命令将两个模块固定到同一提交。该版本的 `agent-core` 引用了尚未发布的 `ai v0.0.0`，因此需要在示例项目中排除这个版本。

```sh
mkdir gi-demo && cd gi-demo
go mod init example.com/gi-demo
go mod edit -exclude=github.com/tokove/gi/ai@v0.0.0
go get github.com/tokove/gi/ai@5745720 github.com/tokove/gi/agent-core@5745720
```

只需要直接调用模型时，单独运行 `go get github.com/tokove/gi/ai@5745720` 即可。

## 创建第一个智能体

在 `gi-demo` 中新建 `main.go`，粘贴以下代码。程序向同一个智能体连续提问两次，逐段打印回复。第二次提问时，智能体会用到第一轮提供的项目名。

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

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
	unsubscribe := a.Subscribe(func(e agent.Event) {
		if e.Type == agent.MessageUpdate && e.AssistantMessageEvent.Type == ai.EventTextDelta {
			fmt.Print(e.AssistantMessageEvent.Delta)
		}
	})
	defer unsubscribe()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, prompt := range []string{"我的项目叫 gi。", "我的项目叫什么？"} {
		if err := a.Prompt(ctx, prompt); err != nil {
			log.Print(err)
			return
		}
		fmt.Println()
	}
}
```

在 Bash 中输入 DeepSeek API 密钥并运行。密钥输入时不回显。此示例会发起**两次付费模型请求**。

```bash
read -rsp 'DEEPSEEK_API_KEY: ' DEEPSEEK_API_KEY && echo
export DEEPSEEK_API_KEY
go mod tidy
go run .
```

第二次回答应包含 `gi`。需要同时服务多个用户时，为每段独立对话创建一个 `Agent`，避免混用历史。

## 模块与示例

| 模块 | 适用场景 | 示例 |
| --- | --- | --- |
| [ai](ai/) | 直接请求模型，读取完整回复或流式事件，统计用量 | [DeepSeek 流式输出](ai/examples/streaming/main.go) |
| [agent-core](agent-core/) | 在 `ai` 之上管理多轮对话、工具调用和可选的会话历史 | [自定义工具与会话](agent-core/examples/tools/main.go) |

## 模型供应商

内置 15 个供应商，包括 DeepSeek、OpenAI、Anthropic、Google 和 OpenRouter。按需导入供应商包，用 `models.SetProvider` 注册，再用 `models.GetModel` 选择模型。

[完整列表、环境变量与协议](docs/guide.zh-CN.md#模型与供应商) · [认证与登录](docs/guide.zh-CN.md#认证)

## 使用指南

- [模型请求与流式事件](docs/guide.zh-CN.md#协议与请求选项) · [用量与错误处理](docs/guide.zh-CN.md#用量与错误处理)
- [智能体执行循环](docs/guide.zh-CN.md#智能体执行循环) · [会话、分支与上下文压缩](docs/guide.zh-CN.md#会话与上下文)
- [本地工具](docs/guide.zh-CN.md#本地工具) · [Skills](docs/guide.zh-CN.md#skills) · [连接 MCP 工具](docs/guide.zh-CN.md#mcp-工具)
- [本地验证](docs/guide.zh-CN.md#本地验证) · [移植进度](PORTING.md) · [更新日志](CHANGELOG.md)

## 许可证

[MIT](LICENSE) · [第三方声明](ai/THIRD_PARTY_NOTICES.md)
