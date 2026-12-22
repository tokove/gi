# Changelog

## [Unreleased]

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
