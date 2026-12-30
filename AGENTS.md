<!-- INSTRUCTIONS-SHARED:START -->

## Shared Instructions — CRITICAL

### Mandatory Guides

These guides apply to every task, whatever it does:

- [`+docs.shared/agent-workflow.md`](+docs.shared/agent-workflow.md)
- [`+docs.shared/code-performance.md`](+docs.shared/code-performance.md)
- [`+docs.shared/code-style.md`](+docs.shared/code-style.md)
- [`+docs.shared/design-patterns.md`](+docs.shared/design-patterns.md)
- [`+docs.shared/execution-discipline.md`](+docs.shared/execution-discipline.md)

Before implementation, identify and read all applicable instruction documents in full. Read the actual files, not previews, excerpts or summaries. If a tool truncates its output, retrieve the remaining content using bounded reads until the end of the document is reached. Do not begin implementation until this prerequisite is satisfied. If a required document cannot be read completely, report the blocker. These requirements also apply to delegated agents.

A mandatory guide already present in full and at its current revision in your context, for example delivered by your harness's native instructions, does not need to be retrieved again. A partial, summarised or outdated copy does not count.

### Task-Specific Guides

Read `+docs.shared/editorial-standard.md` for all human-readable text, including
internal engineering prose, in every language.

All other guides stay discoverable through the table of contents of
`+docs.shared/AGENTS.md` and its guide-selection rules. Load each one only when
it applies to the task.

### Precedence

Always prefer the authoritative shared guides available in your local agent
environment over repository-local `+docs.shared/` copies, which may be
outdated; this replacement applies only to `+docs.shared/`. If the local agent
environment does not provide equivalent shared instructions, read the
mandatory guides above and `+docs.shared/AGENTS.md` from `+docs.shared/`.

Repository-specific instructions remain binding. Read the repository's own
`AGENTS.md`, applicable `+docs/` guides, and other project-specific,
additional or overriding requirements; do not skip them.

<!-- INSTRUCTIONS-SHARED:END -->
