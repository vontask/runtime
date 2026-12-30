# Tool Selection

This guide extends the tool and search rules in `agent-workflow.md` and the efficiency rules in `execution-discipline.md` with detailed file access and search technique. Use it for all tool usage during investigation, implementation, documentation and verification.

**Use the most direct tool that answers the question with the least unnecessary work, without compromising correctness.** Correctness and necessary investigation always take precedence over speed. Do not use shell commands to emulate functionality a dedicated tool provides more directly, or invoke expensive or broad tools for questions a simple targeted operation can answer, without a good reason.

## File Access And Discovery

Match the tool to what is already known.

- **Known path:** Read it directly. Never search recursively to rediscover a path given by the user, a guide or an earlier result. If the read fails, investigate that failure before broader discovery.
- **Known directory:** List or search only that directory.
- **Unknown location:** Use a targeted filename search or glob with an appropriate scope.
- **Known symbol:** Prefer IDE symbol navigation, a language-aware search or `rg` to enumerating files.
- **Text:** Use `rg -F` when regex interpretation is unnecessary, `rg -n` for line numbers and `rg -l` for filenames only. Narrow with globs, directories and file types instead of filtering a broad search afterwards.

Do not dump entire directories or large files when only a section is relevant.

```text
bad:   rg "FallbackMode" .                               # scans the whole repository
good:  rg -n "FallbackMode" modules/server               # scans only the relevant module
```

## Investigation And Verification

- Begin with the smallest scope the evidence supports. Trace known callers and dependencies before exploring unrelated packages.
- Batch related independent lookups, but avoid giant commands that produce excessive output.
- Do not introduce abstractions, infrastructure or broad refactors merely for tooling or testing convenience.
- Run the most relevant targeted tests and compilation checks first. Expand to broader suites when changes affect shared behaviour or targeted checks are insufficient.
- Inspect the final diff rather than rereading the repository.
