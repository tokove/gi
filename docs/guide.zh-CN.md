# gi 使用指南

[返回首页](../README.zh-CN.md) · [English](guide.md)

## 快速开始

以下示例都从仓库根目录开始运行。

### 本地体验工具调用

[两轮工具调用示例](../agent-core/examples/tools/main.go) 使用本地 HTTP 服务模拟模型回复，无需 API 密钥。第一轮模型请求查询库存，工具返回结果后，第二轮模型给出答案。

```sh
cd agent-core
go run ./examples/tools
```

### 调用真实模型

先设置环境变量 `DEEPSEEK_API_KEY`。[流式输出示例](../ai/examples/streaming/main.go) 会发起**一次付费请求**，只输出用户可见的文本。按 Ctrl+C 可取消。

```sh
cd ai
go run ./examples/streaming "用两句话解释 Go 的接口。"
```

调用 `models.Complete` 获取完整回复，或遍历 `models.Stream` 逐个读取事件。遍历结束后，`stream.Result()` 直接返回缓存的结果，不会再次请求模型。提前退出循环会停止消费事件。使用 `ai` 时，应用负责维护对话历史，并决定是否执行工具调用。

## 模型与供应商

使用 `models.SetProvider(openai.New())` 注册供应商，再通过 `models.Model("openai", "gpt-4.1-mini")` 查找模型。先检查两次调用返回的错误，再发起请求。

| `ai/providers` 下的包 | 默认凭证环境变量 | 协议 |
| --- | --- | --- |
| `azure` | `AZURE_OPENAI_API_KEY` | Azure Responses / Chat Completions |
| `openaicodex` | OAuth | Codex Responses (SSE) |
| `googlevertex` | `GOOGLE_CLOUD_API_KEY` / ADC | Google Vertex |
| `amazonbedrock` | `AWS_BEARER_TOKEN_BEDROCK` / AWS SDK | ConverseStream |
| `googleaiultra` | OAuth bearer | Google Interactions |
| `radius` | `RADIUS_API_KEY` / OAuth | Pi Messages, Image, Decision |
| `typesafe` | `TYPESAFE_API_KEY` | System One |
| `cloudflareworkersai` | `CLOUDFLARE_API_KEY` + `CLOUDFLARE_ACCOUNT_ID` | Workers AI System One |
| `anthropic` | `ANTHROPIC_API_KEY` | Anthropic Messages |
| `cerebras` | `CEREBRAS_API_KEY` | Chat Completions |
| `deepseek` | `DEEPSEEK_API_KEY` | Chat Completions |
| `google` | `GEMINI_API_KEY` | Gemini GenerateContent |
| `groq` | `GROQ_API_KEY` | Chat Completions |
| `huggingface` | `HF_TOKEN` | Chat Completions |
| `meta` | `META_API_KEY` | OpenAI Responses |
| `minimax` | `MINIMAX_API_KEY` | Anthropic Messages |
| `mistral` | `MISTRAL_API_KEY` | Mistral Conversations |
| `nvidia` | `NVIDIA_API_KEY` | Chat Completions |
| `openai` | `OPENAI_API_KEY` | Responses, Decisions |
| `openrouter` | `OPENROUTER_API_KEY` | Chat Completions, Anthropic Messages, Images, Chat Images, System One |
| `together` | `TOGETHER_API_KEY` | Chat Completions |
| `xai` | `XAI_API_KEY` | OpenAI Responses |
| `zai` | `ZAI_API_KEY` | Chat Completions |

TypeSafe 和 Cloudflare Workers AI 目前只提供分类模型。本地 llama.cpp 使用 `classifier.LlamaCPP(baseURL)` 绑定 `llama-cpp-classify`，模型由宿主指定。

Bedrock 通过 `AWS_REGION` 选择区域。使用 AWS SDK 时，配置 `AWS_PROFILE`、访问密钥、ECS 凭证或 Web 身份令牌文件。查询可用模型只检查本地配置，不向 AWS 或 Google 请求令牌。Google AI Ultra 可通过 `StreamOptions.APIKey` 或 `Authorization` 请求头传入访问令牌，也可按下文配置 OAuth。

Azure 设置 `AZURE_OPENAI_RESOURCE_NAME` 或 `AZURE_OPENAI_BASE_URL`，可用 `AZURE_OPENAI_DEPLOYMENT_NAME_MAP=model=deployment` 映射部署名。Vertex 使用 ADC 时，在 `googlevertex.New()` 前设置 `GOOGLE_CLOUD_PROJECT` 和 `GOOGLE_CLOUD_LOCATION`。调用 `models.Login(ctx, "openai-codex", auth.OAuth, in)` 时，提供 `in.Authorize` 返回完整浏览器回调地址，或提供 `in.Notify` 使用设备码。`openai` 登录需传 `Authorize` 和稳定的安装 UUID（`DeviceID`）。回环回调由宿主处理。

除 DeepSeek 外，以上模型目录均取自 [Pi AI 的快照](../ai/THIRD_PARTY_NOTICES.md)。模型可用性和价格可能变化。离线测试验证请求构造与模拟响应，实际访问权限由供应商决定。

- `Provider(id)` 和 `Providers()` 用于查看已注册的供应商。
- `ListModels()` 按注册顺序列出所有供应商的聊天模型，`ListModels(id)` 只列出指定供应商的模型。
- `SetProvider`、`DeleteProvider` 和 `ClearProviders` 的变更从下一次查找供应商时生效。

### 协议与请求选项

`ai/api/` 下的流式适配器接收可信的基础 URL。各协议对地址的要求如下。

| 适配器 | 基础 URL |
| --- | --- |
| `openaicompletions.API`、`openairesponses.API` | 包含版本号的 API 根地址 |
| `anthropicmessages.API`、`mistralconversations.API` | 服务根地址，不含版本号 |
| `googlegenerative.API` | 包含版本号的 Gemini API 根地址 |

各适配器将文本、推理内容、工具调用和 Token 用量转换为统一格式。自定义供应商需要为每种 API 绑定 `ai.ProviderStreams` 中的两个函数。

- **跨协议调用**使用 `models.StreamSimple` 或 `models.CompleteSimple`，例如传入 `ai.SimpleStreamOptions{Reasoning: ai.ThinkingHigh}`。
- **使用协议原生选项**时调用 `models.Stream` 或 `models.Complete`，例如传入 `ai.StreamOptions{ProtocolOptions: openaicompletions.Options{ReasoningEffort: "high"}}`。

`ai.SupportedThinkingLevels` 列出模型支持的推理等级。`ai.ClampThinkingLevel` 为跨协议请求选择模型支持的等级。

### 流式消息与工具调用

将 `event.Partial` 视为只读快照。流式消息中的工具参数是 JSON 预览，输入较大时可能滞后。**只执行最终确定的工具调用**，并在执行前调用 `ai.ValidateToolCall(input.Tools, call)` 校验参数，再由宿主应用授权。

OpenAI Responses 会分别跟踪交错到达的输出项。如果响应结束时仍有工具调用缺少完成事件，整个流会报错，该批工具调用均不会交给执行方。

消息时间戳使用 Unix 毫秒。宿主创建消息时需要设置时间戳，`ai.User` 和模型流会自动填写。`ToolResultMessage.Details` 仅供宿主使用。

将 `SimpleStreamOptions.ToolChoice` 设为 `ai.ToolChoiceAuto` 或 `ai.ToolChoiceNone`。如果服务端支持，Chat Completions 还可通过 `openaicompletions.Options{ToolChoice: "required"}` 强制调用工具，或通过 `openaicompletions.Options{ToolName: "lookup"}` 指定工具。

### 系统指令与请求钩子

`ai.SystemMessage.Sections` 按顺序保存系统指令，支持按名称更新。`ai.SystemSection{Name: "rules", Text: "Use Go"}` 会原位更新指令，`ai.SystemSection{Name: "rules", Remove: true}` 会将其删除。内置协议默认在请求前合并系统指令。若服务端允许在对话中更新指令，可启用 `Model.SupportsMidConversationSystemMessages`。Gemini 始终合并系统指令。

| 钩子 | 调用时机与用途 |
| --- | --- |
| `StreamOptions.OnPayload` | 首次发起 HTTP 请求前，可修改或替换请求的 JSON 对象。 |
| `OnResponse` | 每次收到 HTTP 响应时，获取独立的状态码和响应头快照。 |
| `OnProviderStreamEvent` | 每个原始流事件转换为统一格式前，获取该事件的独立 JSON 副本。 |

三个钩子都会收到请求上下文和模型。任一钩子返回错误都会中止请求。请求体、请求头、响应头和事件内容可能含有敏感信息，请妥善保管。

### 采样、推理与输出预算

Chat Completions 和 Responses 按模型、当前生效的推理等级、请求选项的顺序，逐键合并 `SamplingParams`，后者覆盖前者。缺失的请求选项由供应商默认值补齐。嵌套值会共享，请勿修改。

内置 `StreamSimple` 适配器会估算输入大小，根据模型上下文窗口的剩余空间调整输出预算。这一步独立于会话压缩，也适用于通过 `StreamSimple` 生成的摘要。原生 `Stream` 跳过窗口估算。

- **Anthropic** 对使用推理预算的模型，在模型限额内将推理预算加到显式指定的回答目标上，为回答预留 1,024 个 Token。若剩余空间不足以满足最低推理预算，就跳过推理。
- **Gemini** 默认使用各模型对应的推理预算，调用方可以覆盖。
- **Responses** 显式设置的输出上限至少为 16 个 Token。使用 ChatGPT 登录时不发送该上限。

仅在服务端支持逐条消息切换推理等级时启用 `Model.SupportsMidConversationEffort`。启用后，Anthropic Messages 和 OpenAI Responses 会在 `AssistantMessage.ProviderThinkingLevel` 中记录原生推理等级，并在回放兼容的历史消息时使用。ChatGPT 登录会跳过这些更新。智能体的 `ThinkingLevel` 仍记录跨协议使用的推理等级。

### 刷新模型目录

`models.Refresh(ctx, ai.RefreshOptions{})` 只调用实现了 `FetchModels` 的供应商。回调接收已解析的供应商凭证和 HTTP 客户端。默认按类型和模型 ID 合并到初始目录。设置 `Provider.CatalogSource` 后，有效响应会替换整个目录。Radius 以当前账号的权限为准，即使可用模型列表为空也会生效。离线恢复时只读取同一网关的快照。刷新失败时保留最近一次成功的快照。可通过返回值中的 `Errors` 查看各供应商的错误，通过 `Aborted` 判断调用方是否取消了操作。

每次调用 `ai.NewModels()` 都会创建独立的 `ai.MemoryCatalogStore`。要在应用重启后复用目录，请在首次使用前将 `models.CatalogStore` 设为宿主管理的 `ai.CatalogStore`。

如需文件存储，可导入 `github.com/tokove/gi/agent-core`，并设置 `models.CatalogStore = agent.NewFileCatalogStore(dir)`。每个账号使用独立目录，每个供应商对应一个 JSON 文件。刷新时先恢复动态目录快照，再查找凭证。传入 `ai.RefreshOptions{Offline: true}` 可跳过认证和网络请求。快照不包含模型请求头。新目录只有在写入成功后才会生效。

要按密钥的访问权限筛选 OpenRouter 模型，先单独保存原始目录，再以空目录注册动态供应商。注册后和切换账号后都要调用 `Refresh`。

```go
p := openrouter.New()
catalog := p.Models
p.Models = nil
p.FetchModels = func(ctx context.Context, opts ai.FetchModelsOptions) ([]ai.Model, error) {
	return openrouter.PersonalizeCatalog(ctx, catalog, opts)
}
```

与 Pi 一致，OpenRouter 辅助函数收到 HTTP 401、403 或 404 时会保留原始列表。模型发现只方便查找，供应商仍会逐次检查请求权限。

## 认证

| 操作 | 行为 |
| --- | --- |
| `models.CheckAuth(ctx, id)` | 检查认证配置，跳过 OAuth 令牌交换和刷新。返回 `nil` 且无错误表示缺少凭证。无需认证的供应商会返回来源 `anonymous`。 |
| `models.AvailableModels(ctx)` | 根据当前凭证列出可用模型，不刷新 OAuth 令牌，也不查询远端权限。 |
| `models.ResolveAuth(ctx, id)` | 解析本次请求的凭证。请求中显式提供的凭证优先于默认值、已保存的凭证和环境变量。 |
| `models.Login(ctx, id, auth.APIKey, auth.Interaction{Prompt: prompt})` | 提示用户输入密钥，登录成功后保存凭证。 |
| `models.Logout(ctx, id)` | 删除本地凭证。环境变量中的密钥和供应商默认值仍可生效。 |

每个 `ai.NewModels()` 实例都有独立的 `auth.MemoryCredentialStore` 内存凭证存储。如需自定义存储，请在共享注册表之前通过 `models.Credentials` 提供 `auth.CredentialStore`。使用 `Modify` 保存凭证，使用 `Delete` 删除凭证。不要将凭证写入日志。

使用 `auth.OAuth` 时，宿主负责用户交互。设备码流程需要提供 `Notify`，OpenRouter 需要提供 `CallbackBaseURL` 和 `Authorize`。供应商可以实现 `OAuth.ToAuth` 和 `OAuth.Refresh`。同一供应商的刷新操作串行执行。取消请求会终止等待中的操作。令牌轮换一旦开始，就使用独立的 15 秒超时，以便在返回取消错误前保存已成功更换的凭证。

### OpenRouter 登录

`openrouter.Login(ctx, httpClient, callbackBase, authorize)` 执行 PKCE 授权码交换。浏览器和回调处理程序由宿主管理。回调地址前缀应使用本机回环地址或 HTTPS，处理程序必须接受该前缀下的随机路径段。`authorize` 接收登录 URL 并返回完整的重定向 URL。

成功后，通过 `models.Credentials.Modify` 将返回的永久密钥作为 `auth.Credential` 保存在 `"openrouter"` 下。切勿记录回调 URL 或密钥。

### xAI 和 Meta 设备登录

注册供应商之前，使用宿主应用的 OAuth 客户端 ID 设置 `p.OAuth = xai.OAuth(clientID, httpClient)` 或 `p.OAuth = meta.OAuth(clientID, httpClient)`。

调用 `p.OAuth.LoginDevice(ctx, notify)`，由 `notify` 向发起登录的用户显示 `auth.DeviceCode`。通过 `models.Credentials.Modify` 将返回的凭证保存在 `p.ID` 下。SDK 会按需刷新 xAI 令牌，或使用保存的身份令牌申请新的 Meta API 密钥。

Radius 通过 `Authorize` 使用浏览器登录，只传 `Notify` 时使用设备码。默认回调地址为 `http://127.0.0.1:1456/oauth/callback`，可用 `CallbackBaseURL` 指定其他本机回环地址和端口。凭证绑定到 `https://radius.pi.dev`。

Google AI Ultra 需要宿主自己的 Google 桌面客户端。注册前设置 `p.OAuth = googleaiultra.OAuth(clientID, clientSecret, httpClient)`。调用 `models.Login` 时提供 `Authorize` 和包含端口的本机回环地址 `CallbackBaseURL`，回调路径为 `/oauth2callback`。宿主在登录链接旁展示 Google 的[免费服务条款](https://ai.google.dev/gemini-api/terms#unpaid-services)。凭证存储需要一并保护 DPoP 签名密钥、随机数和刷新令牌。

## 用量与错误处理

`message.Usage.Cost` 根据目录中的每百万 Token 单价估算美元费用。DeepSeek 使用[公布的高峰时段费率](https://api-docs.deepseek.com/quick_start/pricing/)，不计入低峰折扣。估算值为零也可能是因为缺少定价信息，实际费用以供应商账单为准。

使用 `ai.IsContextOverflow(message, model.ContextWindow)` 检查显式溢出错误和静默截断。窗口大小为零时跳过基于 Token 数量的检查。Chat Completions 还可通过 `errors.Is(err, ai.ErrContextOverflow)` 识别显式溢出。调用方决定是否压缩历史。

使用 `errors.As` 和 `*ai.HTTPError` 可在全部五个内置协议适配器中获取 HTTP 状态码。错误信息会省略响应体。只有在 `MaxRetries` 大于零、尚未收到流数据且 HTTP 状态码表明故障是暂时的情况下，SDK 才会重试。`MaxRetryDelay` 限制等待时间。HTTP 层会跳过已识别的配额错误，也不会重放中断的流。

如需自行控制模型调用的重试，可使用 `ai.RetryAssistantCall` 和独立的 `ai.RetryPolicy`。它支持可取消的指数退避。只传入能够安全重复执行的函数。

## 模型类型和延迟响应

`Model`、`ListModels`、`AvailableModels` 只查询聊天模型。`AllModels` 和 `AllAvailable` 包含所有类型。同一供应商下不同类型可以共用 ID，用 `ModelOfType` 指定类型。

聊天协议实现 `FetchDeferred` 后，可以在 `StreamOptions` 中设置 `Deferred: &ai.DeferredOptions{}`。收到 `StopReasonDeferred` 时保存返回的句柄。`StreamDeferred` 或 `FetchDeferred` 每次只查询一次，由宿主按 `PollAfter` 安排下一次查询。取消查询的上下文只会停止本次查询。远端取消需要协议实现 `CancelDeferred`。

注册 `openrouter.New()` 和 `openai.New()` 后，下面的示例使用各自的凭证生成图片并判断工单是否紧急。两次请求都可能产生费用。

```go
imageModel, err := models.ModelOfType(ai.ModelTypeImage, "openrouter", "google/gemini-2.5-flash-image")
if err != nil {
    return err
}
images, err := models.GenerateImages(ctx, imageModel, ai.ImagesContext{
    Input: []ai.Content{ai.TextContent{Text: "A lighthouse in fog"}},
}, ai.ImagesOptions{AspectRatio: "1:1"})
if err != nil {
    return err
}
fmt.Println(len(images.Output))

judge, err := models.ModelOfType(ai.ModelTypeClassifier, "openai", "gpt-6-luna")
if err != nil {
    return err
}
result, err := models.Classify(ctx, judge, ai.ClassifierContext{
    State: map[string]any{"ticket": "All checkout requests are failing"},
    Questions: map[string]ai.ClassifierQuestion{
        "urgent": {
            Type: ai.QuestionBool,
            Instructions: "Does this need immediate attention?",
            Criteria: map[string]string{"true": "Active outage", "false": "Routine request"},
        },
    },
}, ai.StreamOptions{})
if err != nil {
    return err
}
fmt.Println(result.Answers["urgent"].Probability)
```

## 智能体执行循环

从 `github.com/tokove/gi/agent-core` 导入 `agent` 包。创建智能体之前，先在 `models` 中注册供应商并选好 `model`。使用 `agent.New` 创建有状态的智能体，订阅事件即可逐段输出回复。

### 流式输出

如果只需要完整回答，用首页的 `a.Prompt` 和 `a.State()` 即可。要在生成过程中逐段显示文本，可在调用 `a.Prompt` 前用 `a.Subscribe` 注册回调。它返回的 `unsubscribe` 函数用于移除该回调。示例用 `defer` 在当前函数返回时取消订阅。

回调等待外部结果时，可用 `select` 同时监听 `ctx.Done()`。调用 `a.Abort()`、取消上层上下文或本次运行结束时，该通道会关闭。回调是同步的，不能在回调中等待本次运行正常结束。

```go
a := agent.New(agent.Config{
	InitialContext: agent.Context{SystemPrompt: "请简明回答。"},
	Loop:           agent.LoopConfig{Model: model, Stream: models.StreamSimple},
})
unsubscribe := a.Subscribe(func(ctx context.Context, e agent.Event) {
	if e.Type == agent.EventMessageUpdate && e.StreamEvent.Type == ai.EventTextDelta {
		fmt.Print(e.StreamEvent.Delta)
	}
})
defer unsubscribe()
if err := a.Prompt(ctx, "请解释 Go 的接口。"); err != nil {
	return err
}
```

`Prompt` 和 `Continue` 会阻塞到本次运行结束。同一智能体并发收到第二次提示时会返回 `agent.ErrBusy`。并发对话应各自使用独立的智能体。

| 方法 | 用途 |
| --- | --- |
| `Steer` | 在下一次模型调用前插入指令。 |
| `FollowUp` | 将后续输入排队，等工具调用结束后再处理。 |
| `Abort` | 取消当前运行。 |

如果下一轮准备失败或被取消，智能体会将尚未送达的 `Steer` 和 `FollowUp` 消息放回原队列，排在后来到达的消息之前。准备期间主动清空的队列不会恢复。对通过 `GetSteeringMessages` 或 `GetFollowUpMessages` 提供的输入，宿主负责恢复。

### 直接运行循环

调用 `agent.RunLoop` 时，传入 `agent.Context`、提示消息切片和 `agent.LoopConfig{Model: model, Stream: models.StreamSimple}`。返回值只包含新增消息。恢复用户消息或工具结果后，可用 `agent.ContinueLoop` 继续执行。同步事件回调可观察智能体和每轮执行的起止、消息、模型更新及工具进度。

### 调整下一轮与当前请求

- 当执行需要继续时，`LoopConfig.PrepareNextTurn` 在 `turn_end` 之后运行。它插入的消息会正常记入历史，顺序先于 `Steer` 和 `FollowUp` 提供的输入。
- `PrepareRequest` 接收 `agent.PrepareRequestContext`，返回 `(agent.RequestUpdate, error)`。迁移已有的上下文替换逻辑时，读取 `req.Context` 并返回 `agent.RequestUpdate{Context: &replacement}`。
- 两个钩子都可修改本次运行后续使用的模型或推理等级。返回零值会保留现有设置。使用 `ai.ThinkingOff` 可关闭推理。

### 切换供应商与短期密钥

需要切换供应商时，请在 `ai.Models` 中分别配置凭证和请求头，并使用 `models.StreamSimple`。如果在 `LoopConfig.StreamOptions` 中显式指定了 API 密钥或任何请求头，`SetModel`、两个准备钩子以及会话恢复都只能使用原供应商。切换被拒绝时，SDK 会在向新供应商发出请求前返回错误。

使用短期密钥时，可配置 `LoopConfig.GetAPIKey` 回调，函数签名为 `func(ctx context.Context, provider string) (string, error)`。每次请求模型生成回复时，包括会话重试，循环都会在消息转换后调用该函数。

- 返回非空密钥，仅覆盖本次请求的 `StreamOptions.APIKey`。
- 返回 `"", nil`，沿用原有的凭证解析方式。
- 返回错误，在流式请求开始前停止。

内置压缩和分支摘要独立使用已配置的流函数及其常规凭证选项。

### 工具声明与执行

工具声明以 `agent.ToolStateChanges` 系统消息的形式写入历史。新建智能体时会先声明已配置的工具。工具集变化后，循环会在下次请求模型前记录移除和新增的工具。修改定义会同时记录移除与新增。

模型通过 `ai.Context.Tools` 接收当前工具定义，附带的系统文本作为普通系统消息发送。恢复历史不会授予工具执行权限。

只向模型开放可信工具。执行前，循环先按工具定义校验参数，再通过 `BeforeToolCall` 请求宿主授权。

- 工具会收到支持取消的上下文。默认并行执行，结果按调用顺序记录。在循环或批次中的任一工具上设置 `agent.ToolSequential`，即可让整批工具串行执行。
- 需要让模型根据错误调整操作时，返回可安全展示给模型的 `ToolResult` 并设置 `IsError`。未预期的错误和 panic 会转换为通用失败信息。循环不会自行重试工具。
- 单次调用或嵌套调用可使用 `agent.RunToolCall(ctx, call, opts)`，通过 `agent.RunToolCallOptions` 指定允许的工具和相同的授权钩子。该函数返回 `ToolCallOutcome`，不写入历史。
- `PrepareArguments` 可在校验前调整独立的 JSON 对象副本。钩子可以读取已校验的参数和原始调用。内置编辑工具接受旧版替换格式、单个对象和编码后的编辑数组。

`Tool.OutputSchema` 向宿主描述 `ToolResult.StructuredContent` 的结构，工具负责保证输出符合定义。宿主可以从调用结果或执行结束事件中获取用量和结构化结果。重放策略仅作为元数据保存。

循环和独立调用的 `AfterToolCall` 钩子都返回 `(agent.AfterToolCallResult, error)`。只需填写有变化的字段，例如 `agent.AfterToolCallResult{Details: "checked"}`。值为 `nil` 的字段保留原值。替换内容时若未同时提供新的结构化内容，旧的结构化内容会被清除。要显式取消错误或终止标志，请使用指向 `false` 的指针。

已完成的助手消息会分别记录请求的 `ThinkingLevel` 和供应商原生推理等级。

### 通过代理接收流式响应

使用可信的 Pi 兼容代理时，提供一个调用 `agent.StreamProxy(ctx, model, input, agent.ProxyStreamOptions{SimpleStreamOptions: opts, ProxyURL: baseURL, AuthToken: token})` 的流函数。

代理服务接收发往 `/api/stream` 的 POST 请求，根据模型标识解析上游地址和凭证。`ProxyStreamOptions.SamplingOverrides` 按键覆盖 `StreamOptions.SamplingParams`，且不修改传入的 map。显式设置的请求头和元数据会发送到代理，请勿在这些字段中放入敏感信息。`APIKey` 中的供应商密钥、模型请求头和工具详情只保留在本地。取消上下文即可中断响应流。

## 会话与上下文

会话管理可按需启用。通过 `agent.NewSession(agent.SessionConfig{Agent: a, SessionManager: history})` 将空闲的智能体与内存中的 `*agent.SessionManager` 关联。传入 `nil` 管理器会创建新的历史记录。

使用 `session.Prompt` 或 `session.Continue` 运行会话。历史会记录已完成的消息、模型选择和推理等级变化。要将管理器交给另一个智能体，先调用 `session.Close()` 解除关联。宿主负责持久化对话。

### 用量统计

| 方法 | 统计范围 |
| --- | --- |
| `session.ContextUsage()` | 当前分支的上下文用量。未配置上下文窗口时返回 `nil`。压缩后，在收到新的助手用量报告前，`Known == false`。 |
| `session.Stats()` | 所有分支的历史总量。Token 和费用统计涵盖模型调用、工具费用、摘要，以及管理器解除关联后通过 `AppendUsage` 添加的独立用量记录。 |

工具用量和执行时长属于宿主元数据，不计入上下文估算。

### 重试与运行结束

通过 `session.Prompt`、`session.Continue` 或内置摘要请求模型时，如果遇到暂时性错误，默认最多重试 3 次。首次等待 2 秒，随后逐次翻倍，上限为 1 分钟。设置 `Retry: &ai.RetryPolicy{}` 可关闭会话重试，HTTP 重试独立配置。重试可能产生额外的模型费用。直接调用 `a.Prompt` 和 `a.Continue` 会跳过会话重试。

失败的助手消息仍保留在历史中，会话通过上下文编辑将其从后续模型输入中排除。关联会话后，`PrepareRequest` 对消息的修改只对本次请求有效。遇到暂时性错误时，重试会复用 `PrepareNextTurn` 选定的消息，包括排队输入和已完成的工具结果，然后重新执行 `PrepareRequest`。原始历史保持不变。

会话在发起请求前和收到最终回复后检查上下文用量。如果回复后的摘要生成失败，`EventCompactionEnd` 会报告错误，已完成的回复会保留。会话会在同步发出最终事件 `EventAgentSettled` 前，处理 `EventAgentEnd` 期间或回复后压缩期间排队的输入。请等 `Prompt` 或 `Continue` 返回后再启动下一次运行。

通过 `a.Subscribe` 订阅 `EventAutoRetryStart`、`EventAutoRetryEnd` 和 `EventSummarizationRetry*` 系列事件。`EventAgentEnd` 的 `WillRetry` 表示会话已计划重试。取消上下文或调用 `a.Abort()` 可中断等待。事件中的错误仅供内部排查使用。

### 上下文压缩

默认设置会预留 16,384 个 Token，并尽量保留最近 20,000 个 Token 的消息。用 `cfg := compaction.DefaultConfig()` 获取默认设置。

| 需求 | 设置或操作 |
| --- | --- |
| 按模型调整预算 | 将 `cfg.ModelOverrides` 设为 `map[string]compaction.ModelOverride`，使用完整的 `provider/model` ID 作为键。 |
| 禁用自动压缩 | 传入 `Compaction: &compaction.Config{Enabled: false}`。 |
| 自定义摘要 | 设置宿主的 `Summarize` 回调。它一次接收整个待压缩前缀，包括上一次的检查点。 |
| 手动压缩 | 调用 `session.Compact(ctx)`。 |
| 读取原始历史 | 调用 `history.Entries()`。 |

`ReserveTokens` 和 `KeepRecentTokens` 只要指针非空就会覆盖对应的默认值，包括显式设置为零的情况。会话创建时复制这些设置，在模型变化时选用匹配的预算。

自动压缩通常发起一次摘要请求。如果保留边界落在一轮对话中间，则发起两次。内置摘要器发送纯文本对话记录，省略推理内容和图片，每条工具结果最多保留 2,000 个字符，并将新压缩的消息合并到已有摘要中。摘要条目记录请求用量，以及历次 `read`、`write` 和 `edit` 调用涉及的文件路径。

生成摘要时，会话对选中的消息依次应用 `TransformContext` 和 `ConvertToLLM`，然后再序列化消息或调用自定义 `Summarize`。拆分摘要时分别处理每一部分。只要启用了任一钩子，上一次的检查点也会经过相同的过滤。文件列表从转换后的消息中生成，已移除的路径不会通过原始元数据重新出现。钩子报错时，摘要生成会在写入会话变更前停止。

每个压缩检查点都会保留已摘要部分中的系统文本，包括随工具变更附加的指令。重建上下文时，会话先恢复这些指令，再加入最新摘要和保留的消息。后续指令保留原位，工具调用与结果始终配对。宿主提供当前的系统提示词和可执行工具。

### Token 估算与溢出恢复

会话从最近一次有效的模型用量开始估算，再加上后续消息。压缩或编辑上下文后，旧用量失效，但原始数据仍保留在历史中。在收到新的有效报告前，会话根据当前对话记录估算用量。宿主提示词、合并后的系统指令和当前工具定义各计入一次。文本约每 4 个 UTF-16 码元计 1 个 Token，每张图片计 1,200 个 Token。

启用自动压缩后，明确的上下文溢出或提前因长度限制而中断，都可能触发恢复。每个被中断的轮次最多压缩并重试一次。仅达到请求指定的输出上限不会触发恢复。完整回复超出上下文窗口时，会话可以只压缩而不重新请求。

`EventCompactionStart` 和 `EventCompactionEnd` 会报告触发原因，取值为 `manual`、`threshold` 或 `overflow`。`EventCompactionEnd` 的 `WillRetry` 表示恢复成功后是否会继续本轮执行。找不到安全的切分位置时保留原有结果。

恢复前，会话从模型输入中排除被中断的回复，即使摘要失败也会在历史中保留原文。如果最后一条纯文本请求本身就达到了保留预算，被排除的条目可作为首个保留条目。会话不会用纯文本摘要替换图片输入或整批工具调用。

每次内置摘要请求都受模型输出上限约束。对话记录超过上下文窗口时，供应商可能拒绝请求。此时会话报告错误并停止恢复，不会将一条文本消息拆成多个额外请求。

### 分支与历史恢复

- `history.BranchEntries("")` 返回当前路径，`history.Tree()` 返回所有根节点。
- 在已解除关联的管理器上，`history.Branch(id)` 将指定条目设为下一条新增记录的父节点。`history.ResetLeaf()` 开启独立的根节点。旧分支仍可按 ID 访问，每条路径只使用自己的压缩记录。
- 智能体空闲且没有排队输入时，可调用 `session.NavigateTree(id)`。选中用户消息会返回可供编辑的文本，并将当前位置移到其父节点。选中其他条目时，该条目成为新的叶节点。导航会保留当前模型、推理等级、系统提示词及允许使用的工具。

调用 `session.NavigateTreeWithSummary(ctx, id, compaction.BranchSummaryOptions{})` 可将离开分支的摘要带到目标分支。这会额外请求一次模型。摘要使用共同祖先之后的近期消息，遵循上下文编辑，并跳过工具结果。

将 `ReserveTokens` 设为小于模型上下文窗口的值来控制输入预算，默认预留 16,384 个 Token。`CustomInstructions` 指定摘要重点，`ReplaceInstructions` 可替换摘要格式。若最新一条普通消息已超出输入预算，导航会在调用模型前失败。取消操作、摘要生成失败或出现新的排队输入时，仍停留在当前分支。

重新打开会话时会恢复已记录的推理等级。在 `SessionConfig` 中传入 `Models: models`，即可从可信的 `*ai.Models` 目录解析最后记录的模型 ID。未提供目录时，智能体沿用当前配置的模型。如果目录中找不到目标模型，或切换供应商时请求已显式设置凭证或请求头，会话会在关联前返回错误。模型选择记录只保存供应商和模型 ID。智能体空闲时，可用 `a.SetModel` 和 `a.SetThinkingLevel` 记录变更。

通过 `history.Projection()` 可查看当前路径上各条目向模型提供的消息，或通过 `history.ContextMessages()` 获取展平后的当前对话消息。管理器解除关联后，可调用 `AppendContextEdit(id, content)` 替换模型看到的内容，原消息保持不变。传入 `nil` 切片可隐藏消息。编辑时保持工具调用和结果配对。编辑会使旧的 Token 统计失效。`BranchWithSummary(parentID, summary)` 使用宿主提供的摘要创建分支。

## 本地工具

导入 `github.com/tokove/gi/agent-core/tools`，在 `agent.Context.Tools` 中传入需要的工具。默认不启用任何工具。

| 调用 | 启用的工具 |
| --- | --- |
| `tools.ReadOnly(cwd)` | read、grep、find、ls |
| `tools.Coding(cwd)` | read、bash、edit、write |
| `tools.PowerShell(cwd)` | 单独启用 PowerShell |

> **安全提示**
>
> 工作目录只用于解析路径，无法提供沙箱隔离。绝对路径、父目录和符号链接都可能指向其他文件。Shell 命令会继承宿主的权限和环境。请通过 `BeforeToolCall` 授权，并在 SDK 外隔离不可信操作。

同一进程内，多个智能体通过内置 `write` 和 `edit` 修改解析后相同的路径时，操作会排队执行。宿主需要另行协调 Shell 命令和其他进程等写入方。在 Unix 上，取消操作会向 Shell 进程组发送信号。在其他系统上只停止直接子进程。

Read 保留小图原始数据。大图缩放到每边不超过 2000 像素，Base64 编码后小于 4.5 MiB。输入超过 64 MiB 或 4000 万像素时只返回文字提示。动图缩放后只保留首帧。

Bash 和 PowerShell 最多返回末尾 2000 行或 50 KiB。截断后从 `ToolResult.Details` 读取 `tools.ShellDetails`。模型也会收到完整输出文件路径。文件可能含敏感数据，使用后由宿主删除。保存失败时仍返回末尾内容。

搜索使用 Go 正则表达式、glob 通配模式和常见的目录忽略规则。Edit 优先精确匹配，必要时规范化 Unicode 标点、兼容字符和行尾空白。匹配不唯一或范围重叠时拒绝写入。只有受影响的行可能被规范化。

## Skills

调用 `list, diagnostics, err := skills.Load(ctx, userDir, projectDir)`，按优先级传入可信目录或 Markdown 文件。发现技能时会跟随目录符号链接，读取文件头部的 YAML 元数据，并在遇到 `SKILL.md` 时停止向该目录的下层搜索。检查 `diagnostics` 中关于缺少描述和名称重复的提示。

启用读取工具后，可将 `skills.FormatForPrompt(list)` 的结果追加到系统提示词。宿主可通过 `list[i].Read(ctx)` 按需读取最新指令，包括只能手动调用、未列入提示词的技能。宿主负责选择搜索根目录和处理显式调用。发现技能时不会运行脚本。

## MCP 工具

使用 `github.com/tokove/gi/agent-core/mcp` 中的 `mcp.Connect` 连接可信的 MCP 服务。传输实现由 `github.com/modelcontextprotocol/go-sdk/mcp` 提供，示例将其导入为 `sdk`。

下面的示例只启用发现列表中的 `mcp__docs__search`。使用工具期间，请保持返回的会话处于打开状态。

```go
session, discovered, err := mcp.Connect(ctx, "docs", &sdk.StreamableClientTransport{Endpoint: endpoint})
if err != nil {
	return err
}
defer session.Close()
for _, tool := range discovered {
	if tool.Name == "mcp__docs__search" {
		initial.Tools = append(initial.Tools, tool)
	}
}
```

命名时请确保将标点替换为下划线后，各服务器名称仍然唯一。同一服务器内，若多个工具名规范化后相同，它们都会获得稳定的哈希后缀。升级时请检查按名称配置的允许列表。

宿主负责认证。对于已获批准的本地进程，可使用 `sdk.CommandTransport`。工具会将服务端回复提供给模型，请审查服务端、调用参数和返回数据。

调用期间会转发进度。超过 20 KiB 的文本只保留开头和结尾。可通过 `ToolResult.StructuredContent` 和 `mcp.ToolDetails` 获取服务端的结构化输出。

需要刷新时调用 `next, err := mcp.RefreshTools(ctx, "docs", session)`。成功后重新审核、筛选工具，合并其他已启用的工具，在智能体空闲时调用 `a.SetTools`。刷新失败时连接仍然可用，原列表不变。

当前支持直接调用 MCP 工具。尚未包含项目自动配置、MCP OAuth 流程、Code Mode、自动刷新工具、独立浏览资源，以及将大型或二进制结果保存到磁盘的功能。

## 本地验证

在 `ai/` 和 `agent-core/` 两个模块的根目录下分别执行以下命令。常规测试使用模拟实现和本地 HTTP 服务。

```sh
go test ./...
go vet ./...
go test -race ./...
```

如需验证真实的 DeepSeek 请求，请先配置凭证，再在 `ai/` 下执行 `GI_LIVE_DEEPSEEK=1 go test -count=1 -run '^TestLive$' ./providers/deepseek`。该测试会产生费用。
