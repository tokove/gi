# gi

gi is a lightweight, composable Go SDK for running agents inside a host application.

Use Pi as the design baseline. Follow Pi's concepts, names, and behavior, adapting them to idiomatic Go. Preserve observable behavior rather than translating TypeScript line by line.

Keep the SDK small, explicit, and composable. Do not build a framework around it.

## Scope and upstream alignment

- Pi AI: target complete public SDK behavior.
- Pi Agent Core: target complete public SDK behavior.
- Pi Coding Agent: port the embeddable coding SDK described below. Keep reusable agent capabilities in `agent-core/`.
- Leave UI (including TUI), CLI, and RPC to host applications. Defer multi-agent workflows and long-term memory.
- Complete coverage means equivalent supported behavior, not a one-to-one translation of every TypeScript type, file, helper, or dependency.

Before proposing or adding a feature or architectural abstraction, verify its counterpart in Pi's source. Read the relevant implementation, tests, and call sites. Do not rely on documentation, search snippets, or memory alone.

If no counterpart exists, leave it out unless it is required for idiomatic Go, explicitly approved by the user, or documented here as a deliberate difference. Prefer the smallest adaptation that preserves Pi's behavior. Do not use Go idioms to justify additional architecture.

Follow established gi decisions where they deliberately differ from Pi. If upstream changes conflict with those decisions, report the conflict before changing the design. Do not silently follow upstream architectural changes.

If the relevant upstream source is unavailable, say so. Do not invent upstream APIs or behavior. Defer decisions that depend on unverified details.

Prefer a local Pi checkout when available. Track reviewed upstream revisions, coverage, deliberate differences, and outstanding gaps in `PORTING.md` as implementation progresses. Update the relevant entries when behavior changes. Distinguish missing, partial, implemented, and test-verified behavior.

## Conversational style

- Keep answers short, direct, and technical. No fluff or cheerful filler.
- Use clear, simple language. Define unavoidable jargon.
- No emojis in commits, issues, PR comments, or code.
- Answer questions before making edits or running implementation commands.
- When responding to feedback or an analysis, state whether you agree or disagree and explain why.
- Explain non-trivial problems and designs in this order: problem, concrete example or short execution trace, solution. Distinguish necessary changes from optional complexity.
- Prefer concrete behavior and small examples over abstract summaries or unexplained lists of changes.

## Working rules

- Check the working tree before making changes. Preserve existing user changes.
- Read relevant gi source, tests, and call sites before editing. Read files in full before broad changes, investigations, or reviews.
- Before recommending a design or fix, check how sibling implementations handle the same concern. Follow the established pattern unless there is a concrete reason to differ.
- Review the whole proposal before presenting it. Check each package's purpose, dependency direction, public API, and consistency with prior decisions.
- Keep design work separate from implementation. During design discussions and reviews, do not modify files, directories, dependencies, or Git state. Implement only when requested.
- Keep changes focused on the requested task. Do not refactor, rename, or reformat unrelated code.
- Ask before removing functionality or code that appears intentional.
- Do not introduce compatibility layers, deprecated aliases, or migration machinery unless requested. Identify breaking public API changes before making them.
- When multiple reviewers are involved, wait for all reports before presenting one consolidated review.

## Workspace and dependencies

The target workspace has one root `go.work` and three modules, each with its own `go.mod`. Add a module to `go.work` with its first implementation.

- `ai/` (package `ai`) provides an independently usable model SDK.
- `agent-core/` (package `agent`) imports `ai` and owns agent execution.
- `coding-agent/` composes `agent-core` and `ai` for coding tasks. Neither lower-level module may import `coding-agent`.
- Keep tests beside the source and runnable examples in the owning module's `examples/` directory.
- Create directories only with their first concrete use.
- Keep private helpers in the package that uses them. Use the owning module's `internal/` only when private code needs to be shared across packages.
- Keep optional capabilities opt-in. Do not impose their dependencies or initialization on applications that do not use them.
- Keep dependencies acyclic at both module and package levels. Before introducing a package, identify its concrete callers, the types it consumes, and its import direction. A Go package is a dependency boundary, not merely a directory for related files.

Do not introduce shared type packages, interfaces, or duplicate types solely to work around an avoidable import cycle. Reconsider the package boundary first.

Intended source layout:

```text
gi/
├── go.work
├── ai/
│   ├── go.mod
│   ├── types.go
│   ├── models.go
│   ├── api/
│   └── providers/
├── agent-core/
│   ├── go.mod
│   ├── types.go
│   ├── agent.go
│   ├── agent_loop.go
│   ├── agent_session.go
│   ├── session_manager.go
│   ├── compaction/
│   ├── mcp/
│   ├── skills/
│   └── tools/
└── coding-agent/
    ├── go.mod
    ├── coding_agent.go
    ├── system_prompt.go
    └── project_context.go
```

This layout describes intended responsibilities, not a requirement to create packages in advance. Validate each package boundary against actual dependencies. Keep related code in the owning package when separation would require unnecessary abstractions.

## AI

Follow Pi's Models collection.

- Each `Models` instance owns its provider registry and exposes `SetProvider`, `Model`, `Stream`, `Complete`, `StreamSimple`, and `CompleteSimple`.
- Avoid a separate `Client`, mutable global registries, and init-time registration.
- `Model` describes identity, capabilities, limits, provider ID, and API ID. Keep stream functions off the model.
- For a request, `Models` looks up the provider by `Model.Provider`, resolves credentials and request options, then calls the provider. Explicit request options take precedence over defaults.
- Each provider supplies its catalog, endpoint, authentication, and protocol bindings. Bind one protocol directly or select from multiple implementations by `Model.API`.
- Keep reusable wire protocol implementations in `api/` and concrete providers in `providers/`. Extract shared protocol code only when there is concrete reuse.
- Report unknown providers and missing protocol bindings as errors.
- Own model messages, content blocks, tool schemas, tool calls, results, and usage here.
- Keep model input (`ai.Context`) separate from cancellation and deadlines (`context.Context`).
- Derive `Complete` from `Stream` and `CompleteSimple` from `StreamSimple`. Preserve the same completion, error, and cancellation behavior.
- Keep conversation state and tool execution in the caller.

Dependency direction:

- Concrete providers may import `ai` and reusable API implementations.
- Reusable API implementations may import `ai`, but not concrete providers.
- The `ai` root package must not import concrete providers, reusable API implementations, or vendor SDKs.
- Neither `agent-core` nor `coding-agent` may depend on concrete providers or vendor SDKs. Host examples may select providers explicitly.
- Let applications supply the providers they need. Do not automatically register or initialize all available providers.

## Agent Core

Follow Pi Agent Core. Keep agent state and interaction in `agent.go`, the execution loop in `agent_loop.go`, and shared types in `types.go`.

### Agent and execution loop

- `Agent` works independently. It owns current messages, model, tools, and execution state.
- Reuse `ai` message and content types. Do not duplicate model-level types in `agent`.
- Inject the model stream function at the loop boundary, typically using `models.StreamSimple`.
- Keep agent events distinct from model stream events. Preserve Pi's observable event ordering and state transitions.
- Keep execution in one agent loop. Use its functions, events, and hooks directly.
- The loop must work without session management, compaction, MCP, Skills, or built-in tools.
- Do not add separate runtime, run, turn, toolset, or session store abstractions, middleware, or permission frameworks.

### Sessions

Follow Pi's `AgentSession` (named `Session` in `agent`) and `SessionManager`.

- An optional `Session` coordinates an `Agent` and a `SessionManager`. Delegate execution to the same agent loop.
- `Session` subscribes to agent events, records completed messages on `message_end`, and coordinates compaction.
- `SessionManager` owns history entries and derives the active messages used to initialize or refresh the agent after restoring or compacting a session.
- Start with in-memory history. Leave durable persistence to the host. Do not introduce a storage abstraction in anticipation of future persistence requirements.
- Give concurrent sessions independent agents. Prevent overlapping runs on the same session by default.
- Keep session history distinct from the agent's active messages. Do not maintain competing sources of truth for execution state.

### Optional capabilities

Move reusable session management, compaction, Skills, and built-in tool behavior from Pi Coding Agent into `agent-core`. Do not port the surrounding application infrastructure.

- Skills and MCP are general agent capabilities, not coding-agent features. Keep them usable by any host application; never couple them to a CLI or TUI.
- Keep skill discovery and on-demand loading in `skills/`.
- Keep opt-in Pi tools in `tools/`. The host chooses which tools to enable.
- Keep MCP integration in `mcp/`. Verify its upstream counterpart and scope before implementation. If Pi has no equivalent, obtain explicit approval before introducing it as a gi extension.
- Keep optional integrations outside the core execution loop. Do not make `Agent` responsible for discovering, registering, or initializing them.

### Tool execution and safety

- Validate tool arguments before execution.
- Respect host-provided authorization decisions through the existing tool execution boundary or upstream-equivalent hooks. Leave permission policy to the host.
- Propagate cancellation through the loop, model calls, and tools.
- Never blindly retry operations with side effects.
- Never log credentials, tokens, authorization headers, or other secrets.

## Coding Agent

Follow Pi's coding SDK entry point, project context loading, and system prompt construction.

- Assemble a coding session using the existing `agent.Agent` and `agent.Session`. Reuse their execution loop, events, history, and compaction.
- Keep coding instructions and project context loading (including `AGENTS.md`) in `coding-agent/`. Build the prompt from the working directory, project instructions, current model, enabled tools, and available skills.
- Reuse tools, Skills, and MCP from `agent-core/`. Respect the host's choice of tools, authorization hooks, and optional integrations. Keep tool guidance consistent with the tools available to the model.

## Model context and compaction

- Before each model call, apply optional context transforms to the active messages, then convert the result into model input. The loop must work without a session manager.
- Keep the decision to compact in `Session`. Do not make compaction an implicit responsibility of `Agent` or `ai`.
- Keep message selection and summarization separate from session coordination. Use `compaction/` when the dependency direction permits it.
- Allow applications to customize or disable compaction.
- On compaction, append the summary and first retained entry ID. Preserve original history and keep tool calls paired with their results.
- Rebuild context from active instructions and tools, the latest summary, and retained messages.
- Verify context reconstruction against Pi's implementation, including restoration, repeated compaction, and tool-call boundaries.

## Go code quality

Follow Go Code Review Comments and established Go conventions. Prefer the standard library.

### Public API

- Keep the public API small. Export only what callers need.
- Prefer concrete types and functions. Introduce interfaces only when a real consumer requires a behavioral boundary. Define them in the consuming package where practical.
- Avoid speculative configuration, unused extension points, and wrappers that add no behavior.
- Use Pi's vocabulary where it fits Go conventions. Do not invent synonyms for established concepts.
- Omit `Get` on simple read methods and pure functions; use descriptive verbs (such as `ResolveAuth` or `FetchModels`) when an operation performs network I/O or mutates state, and keep `Get*` on struct callback fields (such as `LoopConfig.GetAPIKey`).
- Use `*Config` for component construction (`agent.Config`, `agent.LoopConfig`, `agent.SessionConfig`, `compaction.Config`) and `*Options` for single-call parameters (`StreamOptions`, `RefreshOptions`, `RunToolCallOptions`).
- Give exported enum constants a consistent prefix (`StopReason*`, `Event*`, `Queue*`, `Tool*`, `Entry*`) while keeping wire and event string values compatible with Pi.
- Document exported identifiers and their guarantees. Document ownership, mutability, concurrency, cancellation, and lifecycle where relevant.
- Accept `context.Context` as the first parameter of operations that support cancellation. Do not store request contexts in long-lived structs.
- Avoid boolean parameters that select substantially different behavior. Prefer clearly named operations when the distinction is part of the API.

### Implementation

- Organize files by concept, not arbitrary size limits. Avoid one-helper files and unrelated collections of utilities.
- Keep functions focused. Inline trivial single-use helpers when doing so improves readability.
- Explain non-obvious decisions, constraints, costs, and concurrency requirements in comments. Do not narrate the code.
- Keep receiver names consistent across a type's methods, and do not shadow Go predeclared identifiers (`copy`, `max`, `min`, `real`, `new`, `len`, `cap`, `clear`).
- Preserve external JSON, HTTP, MCP, tool schema, and cache field names explicitly via struct tags or map keys when Go field names differ.
- Avoid `any`, reflection, and type assertions unless the data is genuinely dynamic or the boundary requires them.
- Prefer explicit types and discriminators for messages, events, and results. Do not infer variants from incidental field presence.
- Validate external input at trust boundaries. Do not repeatedly validate invariants already guaranteed by the type system or established internal contracts.
- Do not compare values by serializing them. Use direct comparison or appropriate field-wise comparison.
- Avoid unnecessary copying, allocations, and repeated work on streaming and execution paths. Do not introduce caches or synchronization without a concrete need.
- Return errors with enough context to identify the failed operation. Preserve underlying errors with `%w` where callers need to inspect them.
- Do not panic for recoverable errors or terminate the host process from SDK code.
- Make goroutine ownership and termination explicit. Ensure cancellation, errors, and early consumer exit cannot leave blocked producers or leaked goroutines.

### Dependencies and generated code

- Check the installed dependency's source or documentation for external API signatures. Do not guess.
- Add dependencies only when they provide concrete value over the standard library or existing code.
- Treat changes to `go.mod`, `go.sum`, `go.work`, and `go.work.sum` as reviewed code. Keep dependency changes scoped to the task.
- Do not upgrade unrelated dependencies or remove functionality to work around dependency errors.
- Do not introduce permanent local `replace` directives to hide unresolved module dependencies.
- Keep generated files reproducible. Update their source definitions and regenerate them rather than editing generated output directly.
- Do not run unrelated generators or include unrelated generated changes.

## Testing and verification

Use deterministic fake models and tools. Keep live integration tests explicitly opt-in. Default tests must not require real credentials, paid tokens, or external model APIs.

Test observable behavior, not just type signatures or successful execution. For ported behavior, derive expectations from Pi's implementation and tests.

Cover relevant cases, including:

- Stream event ordering, final message reconstruction, usage, and completion behavior.
- Provider selection, protocol bindings, credentials, and request option precedence.
- Agent event ordering and execution state transitions.
- Tool argument validation, execution, failures, and result pairing.
- Cancellation, error propagation, resource cleanup, and early stream termination.
- Independent agents, concurrent sessions, and overlapping runs.
- Session restoration, compaction, and context reconstruction.
- Coding sessions with project instructions, changes to enabled tools or models, and a complete tool call and result round trip.

Add a regression test for bug fixes when practical. If a test reproduces a GitHub issue, reference the issue number beside the test.

Keep tests independent. Restore modified environment variables and global state. Use `t.TempDir`, `t.Setenv`, and `t.Cleanup` where appropriate. Do not depend on test execution order or fixed sleeps for synchronization.

### Commands

After Go code changes and before committing:

1. Format changed Go files with `gofmt`.
2. Run affected tests during development. If you create or modify a test, run it.
3. Run the following from each affected module root:

```sh
go test ./...
go vet ./...
```

Run the race detector for concurrency changes:

```sh
go test -race ./...
```

When changing module behavior or public APIs, verify the owning module and all affected downstream modules.

When changing module dependencies, verify independent module consumption outside the workspace where the required module versions are available:

```sh
GOWORK=off go test ./...
GOWORK=off go vet ./...
```

Report unpublished cross-module dependencies or unavailable prerequisites rather than hiding them with local replacements.

Read the full check output. Fix failures introduced by the change. Do not suppress failing checks, weaken tests, or bypass verification hooks. Report unrelated failures separately.

Before reporting completion, re-read the changed files and review the final diff for correctness, consistency, unnecessary complexity, and unintended changes.

Skip Go checks for documentation-only changes.

## Reporting

After implementation changes, briefly report what changed, which checks ran, and anything not verified.

For changes affecting ported behavior, include a concise gi vs Pi comparison:

- Link the relevant Pi source, preferably at the reviewed revision.
- Identify matching behavior and deliberate Go adaptations.
- Identify remaining gaps and unverified behavior.
- Distinguish conclusions from source review from behavior confirmed by tests.
- Do not claim complete parity based on matching names, signatures, or source inspection alone. Keep reports proportional to the task.

## Changelog

Keep `CHANGELOG.md` at the repository root. New entries go under `## [Unreleased]` in Added / Changed / Fixed / Removed sections. Released sections are immutable. Do not create changelog entries for work that does not target `main`.

## Git and commits

Multiple users or agents may be working in the same repository. Never disturb changes outside the current task.

- Inspect `git status` and existing staged changes before editing or committing.
- Use Conventional Commits after the initial commit. Write a short imperative subject, e.g. `feat(ai): add model lookup` or `fix(agent-core): cancel pending tool calls`. Use a scope when it clarifies the change.
- Commit each coherent, working implementation change together with its tests and relevant documentation after the applicable checks pass. Commit before starting unrelated work.
- Do not commit design reviews, incomplete implementations, or unrelated changes.
- Stage only the intended files or hunks changed in the current task. Use explicit paths. Never use `git add .` or `git add -A`.
- Review `git diff --cached` and run `git diff --cached --check` before committing.
- Never include pre-existing user changes in a commit. If unrelated staged changes prevent a clean commit, stop and ask.
- Do not use `git reset --hard`, `git checkout .`, `git clean -fd`, `git stash`, or destructive restore operations to manage other people's changes.
- Never bypass checks with `git commit --no-verify`.
- If a merge or rebase conflict involves files outside the current task, stop and ask.
- Keep commits local unless the user requests a push. Never force-push.
- Obtain explicit authorization before publishing releases, rewriting history, or performing destructive repository operations.

## User override

If a user request conflicts with an established project decision or a rule in this document, identify the conflict and ask for explicit confirmation before overriding it. Do not silently reinterpret the request or change the project's architecture.
