# gi

gi is a lightweight, composable Go SDK for running agents inside a host application.
Use [Pi](https://github.com/earendil-works/pi) as the design baseline. Aim for complete SDK coverage of Pi AI and Pi Agent Core. Track outstanding gaps against upstream sources as the port progresses. Follow Pi's concepts, names, and behavior, adapting them to idiomatic Go.
Before proposing or adding a feature or abstraction, verify its counterpart in Pi's source. If none exists, leave it out.
Review the whole proposal before presenting it. Check each package's purpose, dependency direction, and consistency with prior decisions. Call out deliberate differences from Pi and anything still unverified.
Keep design work separate from implementation. Leave source files and directories unchanged during design reviews.

## Workspace and dependencies

- Use one repository with a root `go.work` and two modules, each with its own `go.mod`.
- `ai/` (package `ai`) provides an independently usable model SDK.
- `agent-core/` (package `agent`) imports `ai` and owns agent execution. Keep dependencies one-way.
- Keep tests beside the source and examples in the owning module's `examples/` directory. Create directories only with their first concrete use.
- Keep private helpers in the package that uses them. Use the owning module's `internal/` only when private code needs to be shared across packages.
- Move the reusable parts of session management, compaction, MCP, Skills, and built-in tools from [Pi Coding Agent](https://github.com/earendil-works/pi/tree/main/packages/coding-agent/src) into `agent-core`.
- Leave UI (including TUI), CLI, and RPC to host applications. Defer `coding-agent/`, multi-agent workflows, and long-term memory.

Target source layout

```text
gi/
├── go.work
├── ai/
│   ├── go.mod
│   ├── types.go
│   ├── models.go
│   ├── api/
│   └── providers/
└── agent-core/
    ├── go.mod
    ├── types.go
    ├── agent.go
    ├── agent_loop.go
    ├── agent_session.go
    ├── session_manager.go
    ├── compaction/
    ├── mcp/
    ├── skills/
    └── tools/
```

## ai

- Follow [Pi's Models collection](https://github.com/earendil-works/pi/blob/main/packages/ai/src/models.ts). Each `Models` instance owns its provider registry and exposes `SetProvider`, `GetModel`, `Stream`, `Complete`, `StreamSimple`, and `CompleteSimple`. Avoid a separate `Client` and mutable global registries.
- `Model` describes identity, capabilities, limits, provider ID, and API ID. Keep stream functions off the model.
- For a request, `Models` looks up the provider by `Model.Provider`, resolves credentials and request options, then calls the provider. Explicit request options take precedence over defaults.
- Each provider in `providers/` supplies its catalog, endpoint, authentication, and protocol bindings. Bind one protocol directly or select from multiple implementations by `Model.API`. Keep reusable wire protocols in `api/`. Report unknown providers and missing protocol bindings as errors.
- Keep concrete providers and vendor SDKs out of the root package's imports. Let applications supply the providers they need.
- Own model messages, content blocks, tool schemas, tool calls, results, and usage here. Keep model input (`ai.Context`) separate from cancellation and deadlines (`context.Context`).
- Derive `Complete` from `Stream` and `CompleteSimple` from `StreamSimple`. Keep conversation state and tool execution in the caller.

## agent-core

- Follow [Pi Agent Core](https://github.com/earendil-works/pi/tree/main/packages/agent/src). Keep agent state and interaction in `agent.go`, the execution loop in `agent_loop.go`, and shared types in `types.go`.
- `Agent` works independently. It owns current messages, model, tools, and execution state. Reuse `ai` message and content types. Inject the model stream function at the loop boundary, typically using `models.StreamSimple`. Keep agent events distinct from model stream events.
- Follow [Pi's AgentSession](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/src/core/agent-session.ts). An optional `AgentSession` coordinates an `Agent` and a `SessionManager`. It subscribes to agent events, records completed messages on `message_end`, and coordinates compaction. Delegate execution to the same agent loop.
- `SessionManager` owns history entries and derives the active messages used to initialize or refresh the agent after restoring or compacting a session. Start with in-memory history and leave durable persistence to the host.
- Give concurrent sessions independent agents. Prevent overlapping runs on the same session by default.
- Keep MCP integration in `mcp/`, skill discovery and on-demand loading in `skills/`, and opt-in Pi tools in `tools/`. The host chooses which tools to enable. The loop works without these packages.
- Use the loop's functions, events, and hooks directly. Do not add separate runtime, run, turn, toolset, or session store abstractions, or middleware and permission frameworks.
- Propagate cancellation through the loop, model calls, and tools. Validate tool arguments and enforce host permissions before execution. Never blindly retry side effects or log secrets.

## Model context

- Before each model call, apply optional context transforms to the active messages, then convert the result into model input. The loop must work without a session manager.
- Keep the decision to compact in `AgentSession`. Use `compaction/` to select retained messages and summarize older history. Allow applications to customize or disable compaction.
- On compaction, append the summary and first retained entry ID. Preserve original history and keep tool calls paired with their results.
- Rebuild context from active instructions and tools, the latest summary, and retained messages.

## Development and verification

- Follow [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments). Prefer the standard library. Document ownership, concurrency, and cancellation on public APIs.
- Format changed Go files with `gofmt`. Run `go test ./...` and `go vet ./...` from each affected module root. Run `go test -race ./...` for concurrency changes.
- Use deterministic fake models and tools. Keep live integration tests opt-in. Skip Go checks for documentation-only changes.
- After every coding task, include a concise gi vs Pi comparison in the final response. Cover the changed behavior, link the relevant Pi source, and identify matches, intentional Go adaptations, remaining gaps, and unverified behavior. Distinguish source review from behavior confirmed by tests.
- Report verification results and unverified behavior. Obtain explicit authorization before publishing releases or performing destructive repository operations.

## Git commits

- Use Conventional Commits after the initial commit. Write a short imperative subject, e.g. `feat(ai): add model lookup` or `fix(agent-core): cancel pending tool calls`. Use a scope when it clarifies the change.
- Commit each coherent, working change together with its tests and relevant documentation after the applicable checks pass. Commit before starting unrelated work. Avoid partial implementations and unrelated changes in the same commit.
- Stage files deliberately. Review `git diff --cached` and run `git diff --cached --check` before committing. Leave unrelated user changes untouched.
- Keep commits local unless the user requests a push.
