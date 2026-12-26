# Porting status

The baseline is gi [v0.2.0](CHANGELOG.md#020---2026-12-23). The comparison uses [Pi at `1a801c3`](https://github.com/earendil-works/pi/tree/1a801c34731f57d06804f96fa60d439bf7795b07/packages). The [catalog notice](ai/THIRD_PARTY_NOTICES.md) separately records the Pi AI 1.10.0 archive used to generate model data. DeepSeek has its own catalog.

The target is public SDK behavior in Pi AI and Pi Agent Core. The session, compaction, skills, MCP and tool rows cover selected reusable features only. See the [README](README.md) for usage and the [changelog](CHANGELOG.md) for changes.

## Reading the evidence

| Status | Meaning |
| --- | --- |
| Test-verified | The linked gi tests passed for the behavior named in the row. |
| Implemented | The code exists. The behavior still needs direct verification. |
| Partial | A subset works. The row states a limit or missing case. |
| Missing | No equivalent public behavior was found in gi at this revision. |

The evidence comes from offline Go test runs. The Pi links identify source and test expectations. We did not run Pi and gi against the same live services. A passing case covers only the stated behavior. Update the relevant row, evidence and reviewed revision when behavior changes.

## AI

| Behavior | Status | Evidence and limits |
| --- | --- | --- |
| [Provider registration and chat dispatch][models] | Test-verified | [Registry tests](ai/models_test.go) cover provider replacement, lookup, cancellation and separate native and simple entry points. [Stream tests](ai/types_test.go) cover cached results and early exit. |
| [Catalog refresh and storage][models] | Test-verified | [Refresh](ai/refresh_test.go), [cache](ai/models_store_test.go) and [file store](agent-core/models_store_test.go) tests cover replacement, offline reads and concurrent writes. The file store holds model catalogs only. On Windows, gi coordinates access across store instances in one process, without Pi's cross-process file locking. |
| [Credential resolution and login][models] | Partial | [Auth tests](ai/auth_test.go) cover request overrides, availability and refresh. OAuth coverage includes [OpenRouter](ai/providers/openrouter/oauth_test.go) and [xAI and Meta device flows](ai/providers/device_test.go). [Cloud tests](ai/providers/cloud_test.go) exercise OpenAI and Codex browser grants, invalid state and device login. [Login tests](ai/providers/oauth_test.go) verify Radius browser and device grants, gateway checks, Google AI Ultra proof signatures, nonce and clock challenges, and refresh through the credential store. The host handles loopback callbacks and Google notices. Live accounts and other Pi flows remain unverified. |
| [Chat protocols][types] and [provider bindings](ai/providers/) | Partial | The [catalog tests](ai/providers/providers_test.go) cover 14 providers and [DeepSeek](ai/providers/deepseek/deepseek_test.go) has separate tests. The original five adapters cover Chat Completions, Responses, Anthropic Messages, Gemini GenerateContent and Mistral Conversations. See the [binding table](docs/guide.md#provider-bindings). |
| [Additional chat protocols][types] | Partial | [Cloud tests](ai/providers/cloud_test.go) cover Azure deployment mapping, Codex SSE and Vertex express requests, AWS credential discovery, and deferred Vertex ADC token exchange with a simulated endpoint. No Codex WebSocket cache. Vertex ADC is unverified live. [Protocol tests](ai/providers/protocols_test.go) exercise Bedrock bearer and SigV4, Google Interactions with host OAuth, and Radius Pi Messages. [Radius tests](ai/providers/radius_test.go) cover account catalog replacement, empty results and origin-scoped offline recovery. gi binds the default Radius endpoint only. Live endpoints and AWS profiles remain unverified. |
| [Model families and deferred requests][models] | Partial | [Registry tests](ai/families_test.go) cover overlapping IDs, typed lookup, image and classification dispatch, deferred submission, polling and cancellation with fake bindings. No built-in remote deferred service. |
| [OpenAI prompt cache keys](https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/src/api/openai-prompt-cache.ts) and [Codex SSE affinity](https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/test/openai-codex-stream.test.ts#L762) | Test-verified | [Request tests](ai/api/protocols_test.go) cover 64 Unicode code points and disabled caching in Responses and opted-in Chat Completions. [Codex tests](ai/api/openairesponses/responses_test.go) check matching keys and headers, omission for disabled or missing sessions, and omission of the retention field. No live cache hit measurements. |
| [Images and classifiers][types] | Partial | [Binding tests](ai/providers/families_test.go) exercise all three image protocols and five classifier protocols, including missing labels, option validation and simulated usage. The static catalogs contain 88 image and 62 classifier entries. llama.cpp uses host models and sorted Go map keys. Other provider catalogs, image-specific pricing and live results remain outside this evidence. |
| [Stream events and request hooks][types] | Test-verified | [Protocol tests](ai/api/protocols_test.go) check native event callbacks and `ai.HTTPError` status preservation across the original five adapters. Selected streams also exercise block order, usage, callback failures and cancellation. [Pi stream scenarios][stream-tests] include live calls outside this evidence. |
| [SSE framing](https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/src/utils/sse.ts) | Test-verified | [Reader tests](ai/internal/wire/events_test.go) cover CR, LF, split CRLF, multiline data, clean EOF, transport errors and cancellation. [Codex tests](ai/api/openairesponses/responses_test.go) verify final usage and callback order without a trailing blank line. gi delivers data payloads only. |
| [Responses tool calls][responses] | Test-verified | [Regression tests](ai/api/openairesponses/responses_test.go) cover interleaved output indices, final argument replacement and unfinished calls. gi rejects the entire batch when a call lacks its final item. |
| [Responses function replay][responses] | Partial | [Round-trip tests](ai/api/openairesponses/responses_test.go) verify same-model `fc_` IDs, status, namespace, model switches, text, blank and image results. gi keeps `ToolCall.ItemID` separate from the pairing ID and drops it on model changes. Pi also supports grammar tools and rewriting foreign item IDs. |
| [Responses usage][responses] | Test-verified | [Terminal event tests](ai/api/openairesponses/responses_test.go) cover cached reads, writes, reasoning, token totals and estimated costs on completed and length-limited replies. For compatibility with endpoints omitting a positive total, gi retains the [input plus output fallback](ai/api/protocols_test.go). |
| [Responses reasoning replay](https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/test/azure-openai-responses-reasoning-replay.test.ts) | Test-verified | [Replay tests](ai/api/openairesponses/responses_test.go) cover interleaved IDs, terminal backfill, preserved signatures, summary boundaries, invalid items and model switches. Identified items use Pi's JSON signature. Items without IDs retain an opaque encrypted string. Azure was simulated. |
| Transcript conversion and tool arguments | Test-verified | [Transcript](ai/transform_test.go), [argument](ai/arguments_test.go) and [schema](ai/validation_test.go) tests cover system sections, cross-model conversion, partial JSON previews and validation before execution. |
| [Portable output limits][budget] and native effort | Test-verified | [Budget](ai/internal/wire/budget_test.go) and [protocol](ai/api/protocols_test.go) tests cover window estimates, [Anthropic][anthropic] answer space, [Gemini][google] budgets and per-message effort replay on compatible [Responses][openai] and Anthropic models. The bundled catalogs do not enable `SupportsMidConversationEffort`. |
| Overflow and retries | Test-verified | [Overflow](ai/overflow_test.go), [HTTP](ai/internal/wire/http_test.go) and [assistant retry](ai/retry_test.go) tests cover detection, quota errors and cancellable backoff. HTTP retries stop once streaming begins. |
| [Stream failure classification](https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/src/utils/retry.ts) | Test-verified | [Protocol tests](ai/api/protocols_test.go) cover Responses nested failures, Chat Completions finish reasons, Anthropic API errors, Mistral error stops and Gemini malformed responses. gi keeps sanitized error categories for host-controlled retries. Provider-specific raw diagnostics remain outside this coverage. |

## Agent Core

| Behavior | Status | Evidence and limits |
| --- | --- | --- |
| [Agent state][agent] and [queues][agent-tests] | Test-verified | [Agent tests](agent-core/agent_test.go) cover steering, follow-up, reset, cancellation, overlapping prompts, independent agents and restoring undelivered input. |
| [Subscriber cancellation][agent-tests] | Test-verified | [Agent tests](agent-core/agent_test.go) cover abort, parent cancellation, completion and isolation across runs. Subscribers receive the run’s `context.Context` in place of Pi's AbortSignal. |
| [Loop][loop] and [turn preparation][loop-tests] | Test-verified | [Loop tests](agent-core/agent_loop_test.go) cover event order, request updates, tool ordering and model failures. [Tool change tests](agent-core/tool_changes_test.go) cover declaration changes between requests. |
| [Tool execution][loop] | Test-verified | [Standalone calls](agent-core/tool_call_test.go) and the [round trip](agent-core/examples/tools/main_test.go) cover validation, rejection, result patches and returning tool results to a model. |
| [Per-request key lookup][loop] | Test-verified | [Loop tests](agent-core/agent_loop_test.go) cover lookup after conversion, a one-request override, fallback and cancellation. [Session tests](agent-core/retry_test.go) cover fresh lookup on retry, provider changes and separate [summary credentials][session]. Go's `LoopConfig.GetAPIKey` accepts a context and returns an error to stop a request. |
| [Proxy streaming][proxy] | Test-verified | [Proxy tests](agent-core/proxy_test.go) cover reconstruction, `SamplingOverrides` merging, failures and cancellation using a local server. Compatibility with a deployed Pi proxy remains unverified. |

## Selected session and tool features

| Behavior | Status | Evidence and limits |
| --- | --- | --- |
| [Session history][history] and [coordination][session] | Test-verified | [History](agent-core/session_manager_test.go), [session](agent-core/agent_session_test.go) and [stats](agent-core/session_stats_test.go) tests cover restoration, branch-local edits, tool pairing, context usage and totals. |
| [Compaction][compact] and [branch summaries][branch] | Test-verified | [Compaction](agent-core/compaction/compaction_test.go), [session](agent-core/agent_session_test.go) and [branch](agent-core/branch_summary_test.go) tests cover retained history, split turns, incremental summaries, cancellation and navigation. Compare [Pi compaction tests][compact-tests]. |
| [Session recovery][session] | Test-verified | [Retry](agent-core/retry_test.go) and [overflow](agent-core/recovery_test.go) tests cover preserving completed tool results, retry limits, one compaction attempt per interrupted turn and queued input before settlement. |
| [Skills][skills] | Test-verified | [Discovery tests](agent-core/skills/skills_test.go) cover loading, warnings, cancellation and symlink cycles. The host selects roots and invokes skills. Compare [Pi skill tests][skills-tests]. |
| [MCP][mcp] | Partial | [Direct tool tests](agent-core/mcp/mcp_test.go) cover stdio, streamable HTTP, stable names, progress, results and cancellation. The host supplies the transport and authentication. The host explicitly calls `RefreshTools` and reapplies authorization. [Pi](https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/coding-agent/src/extensions/mcp/runtime.ts#L502) also refreshes on notifications. Automatic refresh, resource browsing and Code Mode are outside this subset. |
| [Local tools][tools] | Partial | [Tool tests](agent-core/tools/tools_test.go) cover file operations, search, Bash and serialized edits. Search uses Go regexes and globs. [Fuzzy edits](agent-core/tools/tools_test.go) preserve untouched lines and reject ambiguous matches. Read uses Pi’s default image bounds with Go codecs and Catmull-Rom resampling. Shell tests cover full output files for line and byte truncation and a fallback when saving fails. Model-specific resize profiles are absent. |
| PowerShell execution | Test-verified | [Windows tests](agent-core/tools/shell_windows_test.go) cover output, exit status, timeout and child cancellation. Like [Pi](https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/coding-agent/src/utils/shell.ts), gi uses taskkill for best-effort tree termination. |

## Design decisions and distribution limits

- gi passes `context.Context` through model calls and tools. The [loop](agent-core/agent_loop.go) takes an injected stream function and a synchronous event sink. There is no process-wide default stream registration.
- `Agent` runs independently of optional integrations. `Session` (Pi's `AgentSession`) coordinates compaction. The host owns durable conversation storage, tool authorization, UI, CLI and RPC.
- [Agent Core](agent-core/go.mod) depends on `ai v0.2.0`. The [installation example](README.md#installation) uses the published modules. Local development uses `go.work` to resolve both modules from this repository.

[models]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/src/models.ts
[types]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/src/types.ts
[stream-tests]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/test/stream.test.ts
[responses]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/src/api/openai-responses-shared.ts
[budget]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/src/api/simple-options.ts
[anthropic]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/src/api/anthropic-messages.ts
[google]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/src/api/google-shared.ts
[openai]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai/src/api/openai-responses.ts
[agent]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/agent/src/agent.ts
[agent-tests]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/agent/test/agent.test.ts
[loop]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/agent/src/agent-loop.ts
[loop-tests]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/agent/test/agent-loop.test.ts
[proxy]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/agent/src/proxy.ts
[history]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/coding-agent/src/core/session-manager.ts
[session]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/coding-agent/src/core/agent-session.ts
[compact]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/coding-agent/src/core/compaction/compaction.ts
[branch]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/coding-agent/src/core/compaction/branch-summarization.ts
[compact-tests]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/coding-agent/test/compaction.test.ts
[skills]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/coding-agent/src/core/skills.ts
[skills-tests]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/coding-agent/test/skills.test.ts
[mcp]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/coding-agent/src/core/mcp-servers.ts
[tools]: https://github.com/earendil-works/pi/blob/1a801c34731f57d06804f96fa60d439bf7795b07/packages/coding-agent/src/core/tools/index.ts
