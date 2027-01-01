---
must-read: true
---

# Agent Workflow

Every rule here is binding, not a preference. **Violating a mandatory instruction is a workflow failure even if the resulting code or answer is correct.** `execution-discipline.md` governs effort, verification scope and safety boundaries.

## User Instructions

- Follow every explicit user instruction. Never silently ignore, reinterpret, weaken or substitute one.
- Perform the requested method as well as the outcome. If the user asks for web research, local inspection or prior knowledge is not a substitute.
- If an instruction cannot be fulfilled, state the specific blocker. Never proceed differently without saying so.

## Repository Instructions

- Before modifying, inspecting, searching or reasoning about a repository's code, read its root `AGENTS.md` and applicable `+docs/` guides, including when it is outside the working tree. If it has no `AGENTS.md`, continue without one.
- Read the mandatory shared guides and every other relevant shared guide, except one already in context in full and at its current revision. Use the authoritative copies from the local agent environment instead of repository-local `+docs.shared/` copies. This replacement never permits skipping `AGENTS.md`, `+docs/` or other project rules.
- When unsure whether an operation complies, choose the stricter interpretation. Never disregard an instruction because another approach seems faster, easier, more familiar or more efficient.

## Repository Conventions

- Preserve established conventions, patterns, abstractions, structure, naming and style. Prefer consistency with the surrounding codebase and architectural correctness over a smaller patch or fewer changed files.
- When correctness requires updating several related files or following an existing abstraction, do so. Do not introduce workarounds, special cases or alternative patterns where an established one addresses the concern.
- Keep changes scoped to the task.

## Web Search And Uncertainty

- When not fully confident about a technical fact, API, configuration property, command, tool behaviour or implementation approach, resolve it with a targeted web search before relying on it. Never guess or infer from partial context.
- Repository or local source evidence that answers the question directly is sufficient unless the user requested web research.
- Prefer official documentation, upstream source and other authoritative references, and check version-specific details against the version in use. A confirmed source overrides an earlier assumption.
- Stop researching once reliable evidence resolves the question, then act on it.

## Commit Instructions

- After every completed checkpoint, include a ready-to-use commit message in the handback, even when no commit was requested or created.
- Before creating a commit or proposing a message, read and follow `commit-messages.md` in full, using the local agent environment's copy or, when none exists, `+docs.shared/commit-messages.md`, plus any repository-specific commit instructions.
- Documented requirements override conventions inferred from history. **Never blindly imitate previous commit messages**; use historical conventions only when no explicit instructions apply.

## Tool Selection

- Prefer dedicated tools for reading files, editing, symbol navigation, and running builds or tests. Shell commands are legitimate where they are the direct way to answer, such as filtering output, counting matches, checking a path or listing one directory. Do not contort a task to use or avoid either.
- Do not assume tool names, arguments, capabilities or behaviours; check the definition when unsure. If a tool fails, inspect the error before switching approach.
- **MANDATORY:** Use `rg` for routine content searches and `rg --files` for file discovery whenever ripgrep is available. Use another tool only when it is a better fit or ripgrep is unavailable.
- **MANDATORY:** Never use recursive PowerShell searches, `grep -R`, unrestricted `find` or equivalents for ordinary discovery. Narrow searches such as `Select-String` or `findstr` over known files are acceptable.
- **MANDATORY:** Respect configured ripgrep exclusions and ignore files. Do not traverse generated, cached or dependency directories unless they are the intended target; then override for that invocation only, for example with `--no-config` or `--glob='**/node_modules/**'`.
- Read only the files and sections the task needs, widening when necessary to understand surrounding conventions and dependencies. This does not relax the requirement to read instruction documents in full.

## Repository Modification

- **MANDATORY:** Expect concurrent edits by the user and other agents, even in files you are editing. Never require a clean working tree or treat unexpected changes alone as errors or blockers. Re-read affected files as needed, reconcile, preserve others' work and continue. Escalate only conflicts you cannot safely resolve. Never revert, overwrite or remove unrelated changes, and do not repeatedly investigate or report them.
- **MANDATORY:** When committing, stage complete files relevant to the task, even when they contain concurrent changes. Do not isolate hunks by authorship or treat shared ownership as a blocker to committing and pushing. Leave unrelated files untouched.
- **MANDATORY:** Use the designated editing tools for ordinary modifications and file operations when available, following their documented format. Commands are legitimate for bulk edits, scripted transformations and operations where they are more efficient, and need no disclosure.
- Prefer targeted edits to rewriting whole files. Preserve unrelated content, formatting, encoding and line endings.

## Shell Compatibility

- Identify the active shell and operating system before constructing commands. Do not assume Unix syntax or utilities such as `sed`, `awk`, `head` or `tail` on Windows PowerShell, or that copied Unix examples work unchanged.
- **MANDATORY:** On Windows, run PowerShell through `pwsh.exe` (PowerShell 7+), never `powershell.exe`, and prefer native commands and syntax, such as `Select-Object -First N` for truncation. First follow any applicable PowerShell safety skill or repository guidance.
- For remote commands containing multiline scripts, variables, JSON or many quotes, pipe the script to stdin: `ssh host 'bash -s'` for POSIX, or `ssh host 'pwsh -NoLogo -NoProfile -NonInteractive -Command -'` for PowerShell.
- Avoid nested shells and stacked quoting. Pass native arguments as separate values, or use a script file or stdin.
- After an equivalent command shape fails once, stop varying the quoting. Inspect the actual shell, argument boundaries and encoding, then remove a layer before retrying.

## Build, Compilation, And Testing Discipline

- **MANDATORY:** Do not compile, build or run tests while planned code changes remain unfinished. Never use builds as incremental checkpoints. **Unnecessary mid-implementation compilation or testing is a workflow violation.**
- For small, straightforward changes, do not build or test by default; use source inspection and lightweight static checks where useful.
- For larger, cross-module or integration-sensitive changes, a build or relevant test run is permitted once implementation is substantially complete, without an explicit request. Make one appropriately scoped pass near the end, preferring the narrowest meaningful target, and do not run both compilation and tests when one answers the question.
- If that pass reveals a concrete failure, fix it and rerun only the necessary verification. **MANDATORY:** Never enter an edit-build loop without a specific failure or blocker justifying each run.
- Earlier execution is permitted to diagnose a build or test failure the user asked about, to deliver a requested running program or artifact, or to resolve a genuine blocking uncertainty that sources and APIs cannot; for the last, keep it narrow and document the reason.
- Once the changes and proportionate verification are complete, stop. Do not add optional final build, test or review passes. Report accurately whether builds or tests ran; skipping unnecessary ones is compliant.

## Command Execution

- **MANDATORY:** Run compilation, builds, tests, linting, static analysis, dependency installation, benchmarks, profiling, container builds, deployments, migrations, large transfers, development servers and persistent processes in the background using the harness's native background execution and task management, regardless of their predicted duration. Background operations of substantial or unpredictable duration even when no independent work is available.
- Keep foreground tool-call batches small and coherent so the user can steer. Do not circumvent this by packing commands into a shell script or command chain.
- Do not immediately block on a background operation or poll it unnecessarily. Prefer completion notifications, then inspect the results and exit status before dependent work or reporting completion. Keep processes observable and cancellable and clean up finished processes.
- Invoke Gradle through the repository's wrapper.
- Never detach operations with unmanaged `&`, `start`, `Start-Job`, `Start-Process`, `nohup` or equivalents. Use the native background mechanism described in `harness-execution.md`; only when the harness has none, use a managed process with recorded output, process identity and cancellation.
- Never use a legitimate command as a pretext for unrelated prohibited operations.

## Subagents

- Use subagents selectively when they provide a meaningful benefit, such as isolated investigation or genuinely independent parallel work. Do not delegate straightforward work or introduce delegation overhead merely for convenience.
- When delegating, give the subagent a complete, self-contained brief and the same binding instructions, and coordinate ownership so parallel work does not overlap or duplicate investigation. Delegated agents remain bound by every mandatory guide.
- Do not spawn subagents where the harness or user has not authorised their use.

## Violations And Priority

- Ordinary tool-choice mistakes need only correction, not disclosure. If you bypass a hard requirement (concurrent-edit safety, background execution requirements, subagent boundaries or the safety boundaries in `execution-discipline.md`), stop, correct it where safe and mention it briefly in the handback.
- Never fabricate compliance or claim verification that was not performed.
- Only higher-priority system or developer instructions supersede this workflow; a direct user instruction may authorise an exception where those permit it. When requirements conflict, follow the higher priority and explain any resulting limitation.
- Never treat examples, conventions, convenience or implicit preferences as overrides, invent exceptions, read prohibitions narrowly to bypass them, or exploit ambiguity.
