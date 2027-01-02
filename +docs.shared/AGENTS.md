# Shared Instructions

This file is the canonical index of shared development instructions. It is synchronised into each participating repository as `+docs.shared/AGENTS.md`. Resolve every relative guide filename against the directory containing this file.

Read every guide relevant to the work before performing any task. Choose guides by **what the task does**, not by which project or module contains the code: a task that changes player-facing text must read the relevant message guidance even when the code lives in another module.

## Annotated Contents

- [Mandatory Guides — CRITICAL](#mandatory-guides--critical) - **Mandatory:** Which guides apply to every task, and how instruction documents must be read.
- [Instruction Sources And Precedence](#instruction-sources-and-precedence) - **Mandatory:** Local environment copies, repository-local copies and repository-specific guides.
- [Context Freshness And Re-Reading — CRITICAL](#context-freshness-and-re-reading--critical) - **Mandatory:** Checks before each significant implementation batch.
- [Task Routing — CRITICAL](#task-routing--critical) - **Mandatory:** Select extensions by task, source language and script or declaration format.
- [Language Detection](#language-detection) - **Mandatory:** Match mixed sources, scripts and declarations to their own language.

## Mandatory Guides — CRITICAL

A guide is mandatory when its Markdown file starts with YAML front matter containing the top-level boolean `must-read: true`. Mandatory guides apply to every task and are never repository-scoped. The managed section of each repository's root `AGENTS.md` lists them from that metadata, and a local agent environment may deliver their complete contents natively.

Before implementation, identify and read all applicable instruction documents in full. Read the actual files, not previews, excerpts or summaries. If a tool truncates its output, retrieve the remaining content using bounded reads until the end of the document is reached. Do not begin implementation until this prerequisite is satisfied. If a required document cannot be read completely, report the blocker. These requirements also apply to delegated agents.

A guide already present in full and at its current revision in your context, for example delivered by your harness's native instructions, does not need to be retrieved again. A partial, summarised or outdated copy does not count, and neither does a mere reference to a guide or an available but unopened skill.

## Instruction Sources And Precedence

- **Shared guides:** Copies from the local agent environment, including the shared agents repository, are authoritative because they synchronise directly from the canonical source. Always prefer them to a repository's `+docs.shared/` copies, which may be outdated. Read `+docs.shared/` only when no local environment copy is available.
- **Repository guides:** The repository's root `AGENTS.md`, `+docs/` guides and other project rules supplement the shared guides, remain binding and must never be skipped. Follow both sets. Where a repository guide is stricter or more specific, it wins; `+docs.shared/` copies have no such precedence. Repository-specific test, message, screen and system guides stay in the repository; read them when the task matches their subject.

## Context Freshness And Re-Reading — CRITICAL

Long tasks erode context. A guide read early in a session is not reliably present later, and a pattern written earlier is not compliant merely because it compiled.

Before each significant implementation batch, and before writing a new type or function, renaming members, moving files, or adding a command, menu, message, listener, task, profile or lifecycle hook:

1. Re-open the exact guides that govern the batch when they are no longer in context.
2. Re-check the specific rule against the code you are about to write.
3. Re-read any investigation record or design note that constrains the batch.
4. Correct any earlier batch in the same task that departed from a guide.

Ignoring these constraints can invalidate the whole feature. Treat that risk as more important than finishing quickly.

## Task Routing — CRITICAL

The mandatory `execution-discipline.md`, `agent-workflow.md`, `code-style.md`, `design-patterns.md` and `code-performance.md` govern every task below, alongside any repository-specific requirements on the same subjects. Also read:

* **PROSE:** Read `editorial-standard.md` before writing, generating, changing, or reviewing any human-readable text in any language, including comments, logs, errors, tests, documentation, and commit messages. Apply local presentation guides too.
  Complete the [editorial review](editorial-standard.md#editorial-review) for new or substantially revised prose.
  [Editorial Research](editorial-research.md) discusses the supporting evidence.
  [Editorial Cases](editorial-cases.md) illustrates how to review a complete product page.
* **INTERFACES:** `interface-design.md`, in full, before designing, building, restyling or reviewing anything a person operates or reads on a screen, in any language or framework. This covers layout, navigation, components, styling, themes, interaction behaviour and visual states in applications, dashboards, websites and documentation sites. Also read `editorial-standard.md` for interface text, and the repository's own design or branding guide, which decides the product's visual direction.
* **COMMITS:** `commit-messages.md`, in full, before creating a commit or writing or proposing any commit message. Every completed checkpoint handback must include a ready-to-use commit message, even when no commit was requested or created, so this applies to every task.
* **UNATTENDED:** When the user requests unattended work or indicates they will be unavailable while work continues, load the `unattended` skill where the harness provides it in addition to `execution-discipline.md` and `harness-execution.md`.
* **TOOLS:** `tool-selection.md` for selecting and using tools during investigation, implementation, documentation or verification.
* **HARNESS EXECUTION:** `harness-execution.md` for background completion and continuation rules, with per-harness guides in `harness/opencode.md`, `harness/claude.md` and `harness/codex.md`. Provisioning loads the active harness guide automatically; consult the routing guide or the active guide when not already loaded.
* **DOCUMENTATION:** `docs-workflow.md` for creating or modifying documentation, or changing a documented system.
* **PERFORMANCE:** `performance-investigation.md` for performance investigation, benchmarking or performance claims.
* **JAVA CODE:** `code-style.md` and `java/code-style.md` for writing, modifying, refactoring or reviewing Java.
* **JAVA DESIGN:** `design-patterns.md` and `java/design-patterns.md` for designing, restructuring or refactoring Java classes, services, APIs or architecture, including a code task that introduces or restructures classes, packages or public APIs.
* **KOTLIN CODE:** `code-style.md` and `kotlin/code-style.md` for Kotlin implementation, refactoring and review.
* **KOTLIN DESIGN:** `design-patterns.md` and `kotlin/design-patterns.md` for Kotlin design, feature choices, ownership and API boundaries.
* **GO CODE:** `code-style.md` and `go/code-style.md` for Go implementation, refactoring and review.
* **GO DESIGN:** `design-patterns.md` and `go/design-patterns.md` for packages, contracts, construction, ownership and concurrency.
* **TYPESCRIPT CODE:** `code-style.md` and `typescript/code-style.md` for TypeScript implementation, declarations, refactoring and review, including React and TSX.
* **TYPESCRIPT DESIGN:** `design-patterns.md` and `typescript/design-patterns.md` for backend, frontend, component, hook and library design.
* **PYTHON CODE:** `code-style.md` and `python/code-style.md` for Python implementation, refactoring and review, including automation and commands.
* **PYTHON DESIGN:** `design-patterns.md` and `python/design-patterns.md` for applications, libraries, scripts, command boundaries and resource ownership.

### Language Detection

Select by the source being written or reviewed, including tests, examples, generated output and embedded code. Design work uses the same routes before a file exists. Load both routes when implementation creates or changes types, features, dependencies, lifecycle or public contracts.

| Language | Source indicators |
|---|---|
| Java | `.java` |
| Kotlin | `.kt` and `.kts`, including Gradle Kotlin DSL scripts |
| Go | `.go` including `_test.go`. Use Go design for module and workspace boundaries in `go.mod` and `go.work`. |
| TypeScript | `.ts`, `.tsx`, `.mts`, `.cts` and declarations `.d.ts`, `.d.mts` and `.d.cts`, including typed script blocks |
| Python | `.py`, `.pyi`, `.pyw`, Python notebook cells and extensionless scripts identified by interpreter or entry point |

Use the actual language for ambiguous extensions and mixed files. A manifest or dominant project language never selects extensions for unrelated code. Read each applicable extension in full and apply it only to its language. General and repository rules remain binding except for explicit language overrides.

