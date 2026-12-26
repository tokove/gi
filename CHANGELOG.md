# Changelog

## [Unreleased]

### Added

- Preserve the Responses output item ID in `ai.ToolCall.ItemID`. Pair results using `ID` as before. Positional literals need an additional field.
- Refresh the Radius account catalog and restore matching gateway snapshots offline.
- Add Radius browser and device login and Google AI Ultra OAuth with key-bound refresh tokens.
- Bind Pi Image, both OpenRouter image APIs and the Pi, OpenAI, System One, Cloudflare and llama.cpp classification protocols.
- Add typed catalogs, image and classifier dispatch and optional deferred submission, fetch and cancellation on chat protocols.
- Add Amazon Bedrock ConverseStream, Google AI Ultra Interactions and Radius Pi Messages with indexed text, reasoning and tool events.
- Add Azure Responses, Codex SSE and Vertex with OpenAI and Codex OAuth login and refresh.
- Let hosts rediscover MCP tools on an existing connection with `mcp.RefreshTools`.
- Save truncated Bash and PowerShell output in a temporary file and expose its path in `tools.ShellDetails`.
- Resize large images in the read tool and bound the encoded attachment size.
- Match Unicode variants and trailing whitespace in file edits while rejecting ambiguous replacements.
- Run govulncheck for each module on pull requests and pushes to main.
- Report statement coverage for both modules in the GitHub Actions job summary.
- Run Go tests and vet on Linux, macOS, and Windows for pull requests and pushes to main. Linux also checks formatting, data races, and standalone module builds.

### Changed

- Breaking change: `Agent.Subscribe` now takes `func(context.Context, Event)`. Use the first parameter to observe cancellation.
- Require Go 1.26 for agent-core and workspace development. Standalone ai still supports Go 1.23.

### Fixed

- Recognize nested Responses overflow errors and transient stream failures without retaining provider error bodies. Handle Chat Completions `end` and `function_call` stops.
- Preserve identified Responses reasoning items for same-model replay, including encrypted content supplied only at stream completion. Keep paragraph breaks in reasoning summaries.
- Replay completed Responses function calls with their original item IDs on the same model. Send text, blank and image results in their expected formats.
- Count Responses cache writes separately from uncached input and use the provider's reported token total when available.
- Deliver the last SSE event when a clean stream ends without a blank line. Handle CR, LF and CRLF across read boundaries.
- Omit automatic Codex SSE session headers when caching is off and use the same 64-character key in both headers and the request body. Preserve Unicode cache keys in Responses and opted-in Chat Completions.
- Check Bedrock and Vertex SDK credential configuration without fetching tokens during model discovery.
- Read bounded Bedrock frames with checksum validation without the vulnerable AWS eventstream dependency (GO-2026-5764).
- Upgrade the MCP Go SDK to v1.4.1 for GO-2026-4770, GO-2026-4773 and GO-2026-5771.
- Cancel Windows shell command trees on timeout or cancellation, falling back to stopping the shell if taskkill fails.
- Prevent concurrent catalog stores in the same Windows process from racing to replace a provider file.

## [0.2.0] - 2026-12-23

This release includes `ai/v0.2.0` and `agent-core/v0.2.0`. Upgrade both modules together.

When migrating proxy code, change assignments to `proxyOpts.SamplingParams` to `proxyOpts.SamplingOverrides`. The old assignment still compiles but replaces the embedded request parameters instead of merging overrides.

### Added

- Hoisted `*ai.HTTPError` to the `ai` root package so `errors.As` reports HTTP status codes uniformly across all five protocol adapters, including wrapped overflow and quota errors.

### Changed

- **Breaking (`ai`)**: Renamed `Models` read methods (`GetModel` -> `Model`, `GetModels` -> `ListModels`, `GetProvider` -> `Provider`, `GetProviders` -> `Providers`, `GetAuth` -> `ResolveAuth`, `GetAvailable` -> `AvailableModels`) and package helpers (`GetSupportedThinkingLevels` -> `SupportedThinkingLevels`, `GetCurrentSystemMessage` -> `CurrentSystemMessage`, `GetSystemMessageText` -> `SystemMessageText`).
- **Breaking (`ai`)**: Renamed `AssistantMessageEvent` -> `StreamEvent`, `AssistantMessageEventStream` -> `EventStream`, `ModelsRefreshOptions` -> `RefreshOptions`, `ModelsRefreshResult` -> `RefreshResult`, `RefreshModelsContext` -> `FetchModelsOptions`, `ModelsStore` -> `CatalogStore`, `ModelsStoreEntry` -> `CatalogEntry`, `InMemoryModelsStore` -> `MemoryCatalogStore`, `Models.ModelsStore` -> `Models.CatalogStore`, `RetryPolicy.MaxAgentDelay` -> `RetryPolicy.MaxDelay`, `ProviderResponse.Status` -> `ProviderResponse.StatusCode`, `Model.SupportsMidConvoEffort` -> `Model.SupportsMidConversationEffort`, `Model.SupportsMidConvoSystemMessages` -> `Model.SupportsMidConversationSystemMessages` (retaining existing disk-cache JSON field names), and prefixed `StopReason` constants with `StopReason*`.
- **Breaking (`ai/auth`)**: Renamed `auth.ModelAuth` -> `auth.RequestCredentials`, `auth.InMemoryCredentialStore` -> `auth.MemoryCredentialStore`, and `Interaction.CallbackBase` -> `Interaction.CallbackBaseURL`.
- **Breaking (`agent-core`)**: Renamed `agent.Options` -> `agent.Config` (`InitialState` -> `InitialContext`, `LoopConfig` -> `Loop`), `AgentSession` -> `Session`, `AgentSessionConfig` -> `SessionConfig`, `NewAgentSession` -> `NewSession`, `FileModelsStore` -> `FileCatalogStore`, `NewFileModelsStore` -> `NewFileCatalogStore`, `Event.AssistantMessageEvent` -> `Event.StreamEvent`, `RunAgentLoop` -> `RunLoop`, `RunAgentLoopContinue` -> `ContinueLoop`, `(*Session).GetSessionStats` -> `Stats`, `(*Session).GetContextUsage` -> `ContextUsage`, `(*SessionManager).GetBranch` -> `BranchEntries`, `(*SessionManager).BuildSessionContext` -> `ContextMessages`, and `(*SessionManager).BuildSessionProjection` -> `Projection`.
- **Breaking (`agent-core`)**: Prefixed `QueueMode` constants with `Queue*`, `ToolExecutionMode` constants with `Tool*`, all 18 `EventType` constants with `Event*`, and `SessionEntryType` constants with `Entry*` while keeping all wire and event string values unchanged.
- **Breaking (`agent-core`)**: Renamed `ProxyStreamOptions.SamplingParams` to `SamplingOverrides` (`ai.SamplingParams`), preserving per-key overrides on top of `StreamOptions.SamplingParams` and the wire `samplingParams` JSON field.
- **Breaking (`agent-core/compaction`)**: Renamed `Settings` -> `Config`, `DefaultSettings` -> `DefaultConfig`, `PrepareCompaction` -> `Prepare`, and `GenerateBranchSummary` -> `SummarizeBranch`.

### Removed

- **Breaking (`ai/api/openaicompletions`)**: Removed the `openaicompletions.HTTPError` alias in favor of `ai.HTTPError`.

## [0.1.0] - 2026-12-22

This release includes `ai/v0.1.0` and `agent-core/v0.1.0`.

### Added

- Added two Go 1.23 modules. Applications can use [ai](ai/) independently or inject a model stream into [agent-core](agent-core/).
- Added per-instance model registries with 15 opt-in [providers](docs/guide.md#provider-bindings) and five streaming protocols. Native and portable calls support text, reasoning, tool calls, usage and cost estimates.
- Added credential checks, login, logout, OAuth refresh and offline catalog restoration. Hosts can supply credential and catalog storage.
- Added hooks for request payloads, HTTP responses and native stream events. Compatible Responses and Anthropic models can record and replay per-message reasoning effort.
- Added a stateful agent and standalone loop with streaming events, steering, follow-ups, cancellation, per-turn preparation and a Pi proxy client.
- Added `LoopConfig.GetAPIKey` to resolve short-lived credentials for each assistant request. Session retries look up the current provider again.
- Added schema validation, host authorization hooks and standalone tool execution. Parallel tool batches return results in call order.
- Added optional in-memory sessions with branching, context edits, restoration, usage totals, compaction and model retry policies.
- Added opt-in [local tools](docs/guide.md#local-tools), [skills](docs/guide.md#skills) and [direct MCP tools](docs/guide.md#mcp-tools) over host-provided transports.

### Changed

- `PrepareRequest` now receives `PrepareRequestContext` and returns a `RequestUpdate` plus an error. Session message overrides apply to one request.
- `AfterToolCall` now returns an `AfterToolCallResult` patch plus an error. Omitted fields preserve their original values.
- Portable requests now fit output budgets to the remaining context window. Anthropic reserves room for the answer, and Gemini uses model-specific thinking budgets.
- MCP tool names that collide after normalization now receive stable suffixes. Review name-based allowlists when upgrading.

### Fixed

- OpenAI Responses now separates interleaved calls and honors final argument corrections. A missing tool item completion fails the stream before any call in the batch can execute.
- Provider switches now fail before sending a request when explicit credentials or headers would cross provider boundaries.
- Failed turn preparation restores undelivered input in queue order. Session retries preserve completed tool results and avoid repeating their side effects.
- Compaction now preserves active instructions and tool pairs, ignores stale usage after context changes and isolates checkpoints by branch.
- Concurrent writes and edits to the same resolved path now run serially within the process.
