# Tool Selection

This guide extends the tool and search rules in `agent-workflow.md` and the efficiency rules in `execution-discipline.md` with detailed file access and search technique. Use it for all tool usage during investigation, implementation, documentation and verification.

**Use the most direct tool that answers the question with the least unnecessary work, without compromising correctness.** Correctness and necessary investigation always take precedence over speed. Do not use shell commands to emulate functionality a dedicated tool provides more directly, or invoke expensive or broad tools for questions a simple targeted operation can answer, without a good reason.

## File Access And Discovery

Match the tool to what is already known.

- **Known path:** Read it directly. Never search recursively to rediscover a path given by the user, a guide or an earlier result. If the read fails, investigate that failure before broader discovery.
- **Known directory:** List or search only that directory.
- **Unknown location:** Use a targeted filename search or glob with an appropriate scope. Prefer `git ls-files` or `rg --files` for indexed or filtered discovery where appropriate.
- **Known symbol:** Prefer IDE symbol navigation, a language-aware search or `rg` to enumerating files.
- **Text:** Use `rg -F` when regex interpretation is unnecessary, `rg -n` for line numbers and `rg -l` for filenames only. Narrow with globs, directories and file types instead of filtering a broad search afterwards.

Do not dump entire directories or large files when only a section is relevant.

```text
bad:   rg "FallbackMode" .                               # scans the whole repository
good:  rg -n "FallbackMode" modules/server               # scans only the relevant module
```

## Search Scope And Exclusions

- Prefer `rg` over ordinary recursive `grep`, `find` or PowerShell recursive selectors. Respect repository `.gitignore`, `.ignore` and `.rgignore` files and the configured global ripgrep exclusions.
- Do not bypass exclusions casually with `-u`, `--no-ignore`, `--hidden` or equivalent flags. Override only for a specific intended target, for example `rg --no-config --glob='**/node_modules/**' pattern path`, and do not broaden the override beyond that target.
- Inspect the repository structure first and scope searches to relevant directories, file types or known paths before searching widely.
- Avoid traversing dependencies, generated sources, build outputs, caches, binary assets, logs, database files, backups, world data and other irrelevant or potentially enormous directories.
- If a legitimate directory is missing from the global exclusions, improve the shared configuration deliberately rather than bypassing it each time.

## Structured Data And Large Output

- Use structured parsers for JSON, TOML, YAML, XML, CSV and similar formats instead of fragile pipelines of text-processing commands. For example, use a JSON parser or `ConvertFrom-Json` rather than pattern-matching braces.
- Retrieve only the relevant sections of large files, logs and command outputs. Use summaries, counts, filters, line ranges, quiet modes and bounded output rather than dumping thousands of lines into context.
- When a command produces long output, keep the failure and its surrounding context, or write the full output to a file and read targeted sections.

## Investigation And Verification

- Begin with the smallest scope the evidence supports. Trace known callers and dependencies before exploring unrelated packages.
- Batch related independent lookups, but keep tool-call batches small and coherent so the user can steer between them. Avoid giant commands that produce excessive output.
- Do not repeat reads of unchanged files or rediscover information already established.
- Do not introduce abstractions, infrastructure or broad refactors merely for tooling or testing convenience.
- Run the most relevant targeted tests and compilation checks first, using the background execution rules for builds, tests and linting. Expand to broader suites when changes affect shared behaviour or targeted checks are insufficient.
- Inspect the final diff rather than rereading the repository.
