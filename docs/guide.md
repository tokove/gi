# gi user guide

[Back to README](../README.md) · [简体中文](guide.zh-CN.md)

## Try a model

Set `DEEPSEEK_API_KEY` in your environment. The [streaming example](../ai/examples/streaming/main.go) makes one paid request and prints only the visible text. Press Ctrl+C to cancel.

```sh
cd ai
go run ./examples/streaming "Explain Go interfaces in two sentences."
```

Use `models.Complete` for a single response or iterate over `models.Stream` for incremental events. After iteration, `stream.Result()` returns the cached response without issuing another request. Breaking early stops consumption. The application owns message history and decides whether to execute tool calls.

### Provider bindings

Register a provider using `models.SetProvider(openai.New())` and resolve a model using `models.Model("openai", "gpt-4.1-mini")`. Check both errors before starting a request.

| Package under `ai/providers` | Default credential | Protocol |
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

TypeSafe and Cloudflare Workers AI expose classifiers only. The `llama-cpp-classify` binding uses `classifier.LlamaCPP(baseURL)` with a host-supplied model.

Use `AWS_REGION` to select a Bedrock region. For SDK authentication, configure `AWS_PROFILE`, access keys, ECS credentials or a web identity token file. A model lookup checks configuration without asking AWS or Google for tokens. For Google AI Ultra, supply an access token in `StreamOptions.APIKey` or an `Authorization` header, or configure OAuth as described below.

For Azure, set `AZURE_OPENAI_RESOURCE_NAME` or `AZURE_OPENAI_BASE_URL` and optionally `AZURE_OPENAI_DEPLOYMENT_NAME_MAP=model=deployment`. For Vertex ADC, set `GOOGLE_CLOUD_PROJECT` and `GOOGLE_CLOUD_LOCATION` before `googlevertex.New()`. For `models.Login(ctx, "openai-codex", auth.OAuth, in)`, supply `in.Authorize` to return the full browser redirect or `in.Notify` for device login. Direct `openai` login requires `Authorize` and a stable installation UUID in `DeviceID`. The host handles loopback callbacks.

Except for DeepSeek, these model catalogs are [snapshots from Pi AI](../ai/THIRD_PARTY_NOTICES.md). Availability and prices can change. The offline tests check request construction and simulated responses. They do not establish access to a particular hosted model.

Use `Provider(id)` or `Providers()` to inspect registrations. `ListModels()` lists chat models in registration order. `ListModels(id)` lists just one. Changes via `SetProvider`, `DeleteProvider` and `ClearProviders` take effect at the next provider lookup.

The streaming adapters under `ai/api/` accept a trusted base URL. Use `openaicompletions.API` and `openairesponses.API` with the versioned root, `anthropicmessages.API` and `mistralconversations.API` with the host root, and `googlegenerative.API` with the versioned Gemini root. Each adapter normalizes text, reasoning, tool calls and token usage. `ai.SupportedThinkingLevels` reports the model's allowed efforts and `ai.ClampThinkingLevel` selects a supported level for portable calls.

Custom providers bind both functions in `ai.ProviderStreams` for each API. Use `models.Stream` or `models.Complete` with native protocol options, such as `ai.StreamOptions{ProtocolOptions: openaicompletions.Options{ReasoningEffort: "high"}}`. For a portable request use `models.StreamSimple` or `models.CompleteSimple` with `ai.SimpleStreamOptions{Reasoning: ai.ThinkingHigh}`.

For streaming updates read `event.Partial` as a read-only snapshot. Tool arguments in partial messages are best-effort JSON previews and can lag for large inputs. Use only final tool calls for execution. Check `ai.ValidateToolCall(input.Tools, call)` and authorize the operation in the host before invoking a tool.

Message timestamps use Unix milliseconds. Set timestamps on host-created messages. `ai.User` and model streams populate them automatically. `ToolResultMessage.Details` stays with the host.

Set `SimpleStreamOptions.ToolChoice` to `ai.ToolChoiceAuto` or `ai.ToolChoiceNone`. Chat Completions also accepts native `openaicompletions.Options{ToolChoice: "required"}` or `openaicompletions.Options{ToolName: "lookup"}` on endpoints that support them.

### System instructions and request hooks

Use ordered `ai.SystemMessage.Sections` to replace instructions by name. For example, `ai.SystemSection{Name: "rules", Text: "Use Go"}` updates the section in place and `ai.SystemSection{Name: "rules", Remove: true}` deletes it. By default the bundled protocols consolidate system instructions before sending a request. Set `Model.SupportsMidConversationSystemMessages` for endpoints that accept updates in the transcript. Gemini always consolidates them.

Use `StreamOptions.OnPayload` to edit or replace the JSON object before the first HTTP attempt. `OnResponse` receives a private status and header snapshot for each attempt. `OnProviderStreamEvent` receives a detached JSON object before each streamed event is normalized. All three callbacks receive the request context and model. A hook error stops the request. Keep payloads, headers and events private.

Chat Completions and Responses merge `SamplingParams` by key from the model, the effective thinking level and request options, in that order. Provider defaults supply missing request options. Nested values are shared and must be immutable.

The bundled `StreamSimple` adapters estimate input size and fit the output budget to the remaining model window, independently of session compaction. This also applies to summaries sent through `StreamSimple`. For budget-based Anthropic models the adapter adds thinking tokens to an explicit answer target within the model limits, reserves 1,024 tokens for the answer and skips thinking when its minimum budget cannot fit. Gemini uses model-specific thinking budgets unless overridden. Native `Stream` skips window estimation. Responses enforces a minimum explicit output limit of 16 tokens and omits the limit for ChatGPT sign-in.

Set `Model.SupportsMidConversationEffort` only for endpoints that accept per-message effort changes. Anthropic Messages and OpenAI Responses then record the native effort in `AssistantMessage.ProviderThinkingLevel` and replay it with compatible history. ChatGPT sign-in skips these updates. The agent's `ThinkingLevel` still records the portable level.

### Catalog refresh

`models.Refresh(ctx, ai.RefreshOptions{})` calls only providers with a `FetchModels` function. The callback gets the provider's resolved credentials and HTTP client. By default, results overlay the original catalog by type and ID. With `Provider.CatalogSource` set, a successful refresh replaces the catalog. Radius uses this to respect account restrictions, including an empty model list. Offline restoration requires the same gateway origin. A failed refresh keeps the last good snapshot. Inspect the returned `Errors` by provider and `Aborted` for caller cancellation.

Each `ai.NewModels()` starts with an independent `ai.MemoryCatalogStore`. Set `models.CatalogStore` to a host-owned `ai.CatalogStore` before use to reuse catalogs across restarts. For file storage in a host application, use `models.CatalogStore = agent.NewFileCatalogStore(dir)` from `github.com/tokove/gi/agent-core`. Scope the directory to one account. Each provider gets a separate JSON file. Refresh restores the cached dynamic snapshot before credential lookup. Pass `ai.RefreshOptions{Offline: true}` to skip authentication and network access. Model headers are excluded from these snapshots. A store write must succeed before the new catalog becomes visible.

To restrict OpenRouter to the models allowed for a key, keep a separate copy of its original catalog and start the dynamic provider with an empty baseline. Call `Refresh` after registration and after account changes.

```go
p := openrouter.New()
catalog := p.Models
p.Models = nil
p.FetchModels = func(ctx context.Context, opts ai.FetchModelsOptions) ([]ai.Model, error) {
	return openrouter.PersonalizeCatalog(ctx, catalog, opts)
}
```

The OpenRouter helper retains the original list for HTTP 401, 403 and 404, matching Pi. Treat model discovery as a convenience. The provider enforces access on each request.

### Credentials

Use `models.CheckAuth(ctx, id)` to inspect configured access without exchanging or refreshing OAuth tokens. A nil check with no error means credentials are missing. A provider that requires no authentication has source `anonymous`.

Use `models.Login(ctx, id, auth.APIKey, auth.Interaction{Prompt: prompt})` to prompt for and save a key. For `auth.OAuth`, supply `Notify` for device codes or `CallbackBaseURL` and `Authorize` for OpenRouter. The host owns all interaction. Login saves the credential on success. `models.Logout(ctx, id)` removes the local credential. Environment keys and provider defaults remain available.

`ai.NewModels()` gives each registry an independent `auth.MemoryCredentialStore`. Supply your own `auth.CredentialStore` through `models.Credentials` before sharing the registry. Use `Modify` to save a credential and `Delete` to sign out. An environment key may still be available after deletion.

`models.AvailableModels(ctx)` checks configured credentials without refreshing OAuth or querying remote access. `models.ResolveAuth(ctx, id)` resolves credentials for a request. Explicit request credentials take precedence over defaults, stored credentials and environment keys. Keep these values out of logs.

Radius accepts `Authorize` for browser sign-in or `Notify` alone for a device code. The default browser callback is `http://127.0.0.1:1456/oauth/callback`. Set `CallbackBaseURL` to use a different loopback origin. Credentials are scoped to `https://radius.pi.dev`.

For Google AI Ultra, set `p.OAuth = googleaiultra.OAuth(clientID, clientSecret, httpClient)` before registration. Use your application's Google desktop client. Pass `Authorize` and a loopback `CallbackBaseURL` with a port to `models.Login`. The callback path is `/oauth2callback`. Present Google's [Unpaid Services terms](https://ai.google.dev/gemini-api/terms#unpaid-services) alongside the login link. Protect the stored DPoP signing key and nonce along with the refresh token.

A provider may implement `OAuth.ToAuth` and `OAuth.Refresh`. Refresh is serialized per provider. Cancellation stops waiting for another writer. Once rotation starts, it has an independent 15-second timeout so a successful replacement can be saved before returning cancellation.

For OpenRouter, `openrouter.Login(ctx, httpClient, callbackBase, authorize)` runs the PKCE exchange. The host owns the callback handler and browser. Use a loopback or HTTPS URL prefix. The handler must accept a random path segment under that prefix. The `authorize` function receives the sign-in URL and returns the full redirect URL. On success, save the permanent key returned as an `auth.Credential` through `models.Credentials.Modify` under `"openrouter"`. Never log the callback URL or the key.

For device login, configure `p.OAuth = xai.OAuth(clientID, httpClient)` or `p.OAuth = meta.OAuth(clientID, httpClient)` before registering the provider. Supply the host application's OAuth client ID. Call `p.OAuth.LoginDevice(ctx, notify)` where `notify` presents the `auth.DeviceCode` to the initiating user. Store the returned credential under `p.ID` with `models.Credentials.Modify`. The SDK refreshes xAI tokens or requests a new Meta API key from the saved identity token when needed.

### Usage and errors

`message.Usage.Cost` estimates USD from catalog prices per million tokens. DeepSeek uses the [published peak rates](https://api-docs.deepseek.com/quick_start/pricing/) and excludes off-peak discounts. A zero estimate can mean pricing is unavailable. Use your provider's statement for billing.

Use `ai.IsContextOverflow(message, model.ContextWindow)` to check for explicit errors and silent truncation. A zero window disables token-based checks. Chat Completions also exposes explicit overflow through `errors.Is(err, ai.ErrContextOverflow)`. The caller decides whether to compact history.

Use `errors.As` with `*ai.HTTPError` for HTTP status codes across all bundled protocol adapters. The SDK omits the response body from errors and retries only when `MaxRetries` is positive, on transient HTTP status codes before any stream data. `MaxRetryDelay` limits the wait. The HTTP layer skips recognized quota failures and does not replay interrupted streams. For a caller-controlled assistant request, `ai.RetryAssistantCall` applies an independent `ai.RetryPolicy` with cancellable exponential backoff. Pass only a function that can safely be repeated.

## Model types and deferred responses

`Model`, `ListModels` and `AvailableModels` select chat models. Use `AllModels` or `AllAvailable` for all types. Select a specific entry with `ModelOfType`. The same provider and ID can name multiple model types.

For a chat binding with `FetchDeferred`, pass `Deferred: &ai.DeferredOptions{}` in `StreamOptions`. On `StopReasonDeferred`, keep the handle. Each `StreamDeferred` or `FetchDeferred` call checks once. Honor `PollAfter` in the host. `CancelDeferred` requests remote cancellation when supported. Cancelling a fetch context only stops that fetch.

With `openrouter.New()` and `openai.New()` registered, these calls use the corresponding provider credentials. Both requests can incur charges.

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

## Agent loop

Run `go run ./examples/tools` from `agent-core/` for a [local two-turn tool example](../agent-core/examples/tools/main.go). It uses a scripted HTTP server and requires no credentials.

Use `agent.New` from `github.com/tokove/gi/agent-core` for a stateful conversation. The host registers providers in `models` and selects `model` before creating the agent.

### Stream replies

For a complete reply, use `a.Prompt` and `a.State()` as shown in the README. To display text as it arrives, register a callback with `a.Subscribe` before calling `a.Prompt`. The returned `unsubscribe` function removes that callback. Here `defer` removes it when the enclosing function returns.

During a blocking operation, select on `ctx.Done()` as well as your result. It closes on `a.Abort()`, parent cancellation or run completion. A synchronous callback must return before the run can finish.

```go
a := agent.New(agent.Config{
	InitialContext: agent.Context{SystemPrompt: "Answer concisely."},
	Loop:           agent.LoopConfig{Model: model, Stream: models.StreamSimple},
})
unsubscribe := a.Subscribe(func(ctx context.Context, e agent.Event) {
	if e.Type == agent.EventMessageUpdate && e.StreamEvent.Type == ai.EventTextDelta {
		fmt.Print(e.StreamEvent.Delta)
	}
})
defer unsubscribe()
if err := a.Prompt(ctx, "Explain Go interfaces."); err != nil {
	return err
}
```

`Prompt` and `Continue` block until completion. A second concurrent prompt returns `agent.ErrBusy`. Use `Steer` to insert instructions before the next model call, `FollowUp` to queue input for after tool activity, and `Abort` to cancel. Make a separate agent for each simultaneous conversation.

If next-turn preparation fails or is canceled, the agent restores undelivered `Steer` and `FollowUp` messages ahead of later arrivals in their original queue. Clearing a queue during preparation prevents restoration. Hosts manage recovery for input supplied through `GetSteeringMessages` or `GetFollowUpMessages`.

Use `agent.RunLoop` with `agent.Context`, a slice of prompt messages and `agent.LoopConfig{Model: model, Stream: models.StreamSimple}`. The return value contains new messages only. Use `agent.ContinueLoop` after restoring a user or tool message. A synchronous event sink observes agent and turn boundaries, messages, model updates and tool progress.

Use `LoopConfig.PrepareNextTurn` to update the next turn after `turn_end` when execution continues. Its messages precede steering or follow-up input and are recorded normally. `PrepareRequest` now takes `agent.PrepareRequestContext` and returns `(agent.RequestUpdate, error)`. Migrate an existing context replacement by reading `req.Context` and returning `agent.RequestUpdate{Context: &replacement}`. Both hooks can change the model or thinking level for the rest of the run. Zero updates preserve the current values. Use `ai.ThinkingOff` to disable reasoning.

For agents that switch providers, configure credentials and headers per provider in `ai.Models` and use `models.StreamSimple`. Setting an API key or any headers in `LoopConfig.StreamOptions` restricts `SetModel`, both preparation hooks and session restoration to the original provider. A rejected switch returns an error before sending a request to the new provider.

For short-lived keys, set `LoopConfig.GetAPIKey` to a function with signature `func(ctx context.Context, provider string) (string, error)`. The loop calls it after message conversion for each assistant request, including a session retry. A non-empty key overrides `StreamOptions.APIKey` for that request only. Return `"", nil` to keep the configured credential lookup. An error stops the request before streaming. Built-in compaction and branch summaries use the configured stream and its normal credential options independently.

### Tool execution

Tool declarations appear in agent history as `agent.ToolStateChanges` system messages. A new agent with tools starts with their declarations. Changes record removals and additions before the next model call. A definition change records both. Model requests receive current schemas through `ai.Context.Tools` and any accompanying system text as an ordinary system message. Restoring history never grants permission to execute a tool.

Expose only trusted tools. Arguments are validated against the tool schema before `BeforeToolCall` authorizes each operation. Tools receive a cancellation context. They run in parallel by default, with results recorded in call order. Use `agent.ToolSequential` on the loop or any tool in a batch to serialize the batch. Return a model-safe `ToolResult` with `IsError` for actionable feedback. Unexpected tool errors and panics become generic failures. The loop does not retry a tool on its own.

Use `agent.RunToolCall(ctx, call, opts)` for individual or nested calls. Supply the allowed tools and the same authorization hooks through `agent.RunToolCallOptions`. The function returns `ToolCallOutcome` without adding history. `PrepareArguments` adapts a detached JSON object before validation. The hooks see the validated arguments and the original call. The built-in edit tool accepts legacy replacements, single objects and encoded edit arrays.

`Tool.OutputSchema` describes `ToolResult.StructuredContent` for the host. The tool owns output conformance. Tool usage and structured results are available in the outcome or final execution event. Replay policy is metadata only.

Both loop and standalone `AfterToolCall` hooks now return `(agent.AfterToolCallResult, error)`. Return only changed fields, for example `agent.AfterToolCallResult{Details: "checked"}`. Nil fields preserve the original values. Replacing content also clears stale structured content unless supplied together. Use a pointer to explicitly clear an error or termination flag. Completed assistant messages record the requested `ThinkingLevel` separately from the provider's native level.

OpenAI Responses tracks interleaved output items separately. Use the final tool call for execution. A completed response with a missing tool item completion fails the stream and withholds the entire tool batch.

### Proxy streaming

To use a trusted Pi-compatible proxy, supply a stream function that calls `agent.StreamProxy(ctx, model, input, agent.ProxyStreamOptions{SimpleStreamOptions: opts, ProxyURL: baseURL, AuthToken: token})`. The server receives a POST to `/api/stream` and resolves the upstream endpoint and credentials from the model identity. `ProxyStreamOptions.SamplingOverrides` merges onto `StreamOptions.SamplingParams` by key without mutating either map. The proxy receives explicit request headers and metadata. Keep secrets out of those fields. Provider API keys in `APIKey`, model headers and tool details stay local. Cancel the context to interrupt the stream.

### Optional session history

Use `session.ContextUsage()` for the active branch. It returns nil without a context window and reports `Known == false` after compaction until fresh assistant usage arrives. `session.Stats()` counts the entire history, including other branches. Token and cost totals include assistant calls, tool charges, summaries and standalone usage added with `AppendUsage` on a detached manager. Tool usage and duration are host metadata and do not increase the context estimate.

`agent.NewSession(agent.SessionConfig{Agent: a, SessionManager: history})` attaches one idle agent to an in-memory `*agent.SessionManager`. A nil manager starts a new history. Use `session.Prompt` or `session.Continue`. The history records completed messages and changes to the selected model and thinking level. Call `session.Close()` before attaching the manager to another agent. The host owns durable conversation storage.

Session prompts, continuations and built-in summaries retry transient model failures up to three times by default. Backoff starts at two seconds and doubles up to one minute. Set `Retry: &ai.RetryPolicy{}` to disable this independently of HTTP retries. A retry can incur additional model charges. The failed assistant message stays in history and a context edit omits it from subsequent model input. In an attached session, message changes from `PrepareRequest` apply to one request. A transient retry reuses the messages selected by `PrepareNextTurn`, including queued input and completed tool results, then runs `PrepareRequest` again. The session retains the original history. Direct `a.Prompt` and `a.Continue` calls skip session retries.

A session checks context usage before a request and again after the final reply. A failed post-reply summary reports an error through `EventCompactionEnd` and preserves the completed reply. Input queued during `EventAgentEnd` or post-reply compaction is processed before `EventAgentSettled`. This final session event is synchronous. Wait for `Prompt` or `Continue` to return before starting another run.

Session summaries apply `TransformContext` and then `ConvertToLLM` to the selected messages before serialization or a custom `Summarize` call. Split summaries transform each part separately. With either hook installed, the prior checkpoint goes through the same filtering as history. File lists are derived from the converted messages so removed paths cannot return through unfiltered metadata. A hook error stops summarization before any session changes.

Observe `EventAutoRetryStart`, `EventAutoRetryEnd` and the `EventSummarizationRetry*` events via `a.Subscribe`. `EventAgentEnd` sets `WillRetry` to signal a planned transient retry. Cancel the context or call `a.Abort()` to interrupt backoff. Treat event errors as private diagnostics.

### Compaction and recovery

With automatic compaction enabled, an explicit context overflow or an early length stop can trigger one compact-and-retry per interrupted turn. Reaching the requested output cap alone does not trigger recovery. A complete response over the context window can trigger compaction without replay. `EventCompactionStart` and `EventCompactionEnd` report `manual`, `threshold` or `overflow`. `EventCompactionEnd` sets `WillRetry` to indicate whether a successful recovery will resume the turn. If no safe cut exists, the original outcome is preserved.

Before overflow recovery, the session omits the interrupted response from model input and keeps the original in history, even if summarization fails. When the last text request alone reaches the retention budget, the omitted entry can serve as the first retained entry. The session avoids replacing image input or tool batches with a text-only checkpoint. Each built-in summary request uses the model's output limit. The provider can reject a transcript that exceeds its context window. In that case the session reports the failure and stops recovery. It never splits a single text message into extra requests.

The token estimate starts with the last valid model usage and adds newer messages. After a compaction or context edit, earlier usage is stale. Until the next valid report, the estimate includes the host prompt, combined system instructions and current tool schemas once. Text uses roughly four UTF-16 code units per token and each image counts as 1,200 tokens.

Start with `cfg := compaction.DefaultConfig()` to use the defaults. Set `cfg.ModelOverrides` to a `map[string]compaction.ModelOverride` keyed by the exact `provider/model` ID. Each non-nil `ReserveTokens` or `KeepRecentTokens` pointer overrides that field, including zero. The session copies these settings on creation and selects the matching budget when the model changes.

Each compaction checkpoint preserves system text from the summarized prefix, including instructions attached to tool changes. The session restores it before the summary and leaves later instructions in place. The host supplies the live system prompt and executable tools.

### Branches and restoration

Use `history.BranchEntries("")` for the active path and `history.Tree()` for all roots. With the manager detached, `history.Branch(id)` makes that entry the parent of the next append. `history.ResetLeaf()` starts an independent root. The previous branches remain accessible by ID. Each path uses only its own compactions.

Use `session.NavigateTree(id)` when the agent is idle and has no queued input. Selecting a user message returns its text for editing and moves to its parent. Other targets become the new leaf. Navigation preserves the live model, reasoning level, system prompt and allowed tools.

Use `session.NavigateTreeWithSummary(ctx, id, compaction.BranchSummaryOptions{})` to carry a summary of the branch you are leaving into the destination. This opts into a separate model request. It considers recent messages after the common ancestor, honors context edits, and skips tool results. Set `ReserveTokens` below the model context window to control the input budget (default 16,384 reserved). Use `CustomInstructions` to focus the summary or `ReplaceInstructions` to supply your own format. If the newest ordinary message exceeds the input budget, navigation fails before calling the model. Cancellation, failed generation or newly queued input leaves the current branch selected.

On reopening, the session restores the recorded thinking level. Pass `Models: models` in `SessionConfig` to resolve the latest model ID from a trusted `*ai.Models` catalog. Without a catalog the agent keeps its configured model. A missing catalog entry or a provider change with explicit request credentials or headers fails before attachment. History records provider and model IDs only. Use `a.SetModel` and `a.SetThinkingLevel` while idle to record changes.

Use `history.Projection()` to inspect the messages contributed by each active entry, or `history.ContextMessages()` for the flattened active transcript. On a detached manager, `AppendContextEdit(id, content)` replaces model-facing content without rewriting the original message. A nil slice hides a message. Keep tool calls paired with their results. Edits invalidate prior token totals. `BranchWithSummary(parentID, summary)` starts a branch with a summary supplied by the host.

Automatic compaction normally issues one summary request, or two when the retention boundary splits a turn. The built-in summarizer sends a text transcript, omits thinking and images, limits each tool result to 2,000 characters and updates the previous checkpoint with newly compacted messages. Summary entries record request usage and cumulative paths from `read`, `write` and `edit` calls. A custom `Summarize` callback receives the whole prefix including the previous checkpoint once. The defaults reserve 16,384 tokens and aim to retain the most recent 20,000 tokens. Supply `Compaction: &compaction.Config{Enabled: false}` to disable automatic summaries, or set `Summarize` to a host callback. `session.Compact(ctx)` explicitly requests compaction. Original entries remain available through `history.Entries()`. The active transcript uses the newest summary and retained messages with tool calls and results kept together. After compaction the session estimates this transcript until the model reports fresh usage. The original usage remains available in history.

### Local tools

Pass `tools.ReadOnly(cwd)` (read, grep, find, ls), `tools.Coding(cwd)` (read, bash, edit, write), or individual tools such as `tools.PowerShell(cwd)` in `agent.Context.Tools`. Import `github.com/tokove/gi/agent-core/tools`. No tool is enabled automatically.

The working directory is a path base, not a sandbox. Absolute paths, parent paths and symlinks can reach other files. Shell commands inherit host privileges and environment. Authorize calls with `BeforeToolCall` and isolate untrusted work outside the SDK. The built-in `write` and `edit` tools queue changes to the same resolved path across agents in one process. Coordinate other writers separately, including shell commands and other processes. On Unix cancellation signals the shell process group. Elsewhere it stops the direct child.

Read keeps small images intact. Large images are scaled to at most 2000 pixels per side and less than 4.5 MiB after Base64 encoding. Inputs over 64 MiB or 40 million pixels produce a text notice. Resizing an animation retains the first frame.

Bash and PowerShell return the last 2000 lines or 50 KiB. When truncated, check `ToolResult.Details` for `tools.ShellDetails`. The model also receives the full output path. Treat this file as sensitive and remove it when done. A save failure leaves the tail available.

Search uses Go regexes and glob patterns with common directory ignore rules. Edit tries exact text first, then normalizes Unicode punctuation, compatibility characters and trailing whitespace. Ambiguous and overlapping edits fail before writing. Only affected lines may be normalized.

### Skills

Call `list, diagnostics, err := skills.Load(ctx, userDir, projectDir)` with trusted directories or Markdown files, in precedence order. Directory links are followed. Review diagnostics for missing descriptions and duplicate names. Discovery reads YAML frontmatter and stops descending at each `SKILL.md`.

With a read tool enabled, append `skills.FormatForPrompt(list)` to the system prompt. The host can load the current instructions using `list[i].Read(ctx)`, including for manual-only skills omitted from the prompt. The host selects roots and handles explicit invocation. No scripts run during discovery.

### MCP tools

Use `mcp.Connect` from `github.com/tokove/gi/agent-core/mcp` with a trusted transport from `github.com/modelcontextprotocol/go-sdk/mcp` (imported as `sdk`). Choose distinct server names after punctuation is replaced with underscores. Within each server, all tools whose names normalize to the same identifier receive a stable hash suffix. Check name-based allowlists when upgrading. Keep the returned session open while its tools are in use.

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

The host supplies authentication and may use `sdk.CommandTransport` for an approved local process. Tools expose server replies to the model, so review the server, arguments and returned data. Progress is forwarded during calls. Text over 20 KiB retains the beginning and end. The server's structured output is available through both `ToolResult.StructuredContent` and `mcp.ToolDetails`.

To refresh on demand, call `next, err := mcp.RefreshTools(ctx, "docs", session)`. On success, review the new list, reapply your allowlist, combine it with other enabled tools and call `a.SetTools` while idle. A failed refresh leaves the session open and the old list unchanged.

This implements direct tools. Automatic project configuration, OAuth flows, Code Mode, automatic tool refresh, standalone resource browsing and saving large or binary results to disk are not included.

## Verify locally

Run these commands from both `ai/` and `agent-core/`. The normal suite uses fakes and local HTTP servers.

```sh
go test ./...
go vet ./...
go test -race ./...
```

From `ai/` with credentials configured, `GI_LIVE_DEEPSEEK=1 go test -count=1 -run '^TestLive$' ./providers/deepseek` opts into a paid smoke test.
