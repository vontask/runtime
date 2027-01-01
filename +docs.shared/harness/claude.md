# Claude Code Harness

Applies to Claude Code, including Claude used as a T3 Code provider. Extends `execution-discipline.md` and `harness-execution.md`.

## Background Execution

- The `Bash` tool accepts `run_in_background: true`. It returns a task identifier immediately, continues while Claude handles other work, and writes output to a file readable with the `Read` tool. On Windows the `PowerShell` tool follows the same timeout and background rules.
- Use `TaskStop` with the task identifier to cancel background work where the tool is exposed, or the task controls available in the active Claude Code or T3 Code version. Record the task identifier and output file. Stopping a task moves the turn on instead of waiting for it.
- Claude Code delivers background completion to the model as a new turn, so a turn may end while background work runs. T3 Code also wakes Claude threads from background task completion. Inspect the result before dependent work.
- Steering is delivered when the current batch of tool calls finishes, including through T3 Code. Keep batches small and coherent so user instructions and interrupts are processed promptly.

## Goals

`/goal` is a user or host command, and a `claude -p` invocation can start a goal by passing `/goal <condition>` as its prompt. In an existing session the agent has no tool to set `/goal` itself. The goal is a session-scoped prompt-based Stop hook that evaluates after each turn and resumes work until the condition is met. If a goal is already active, align with its condition instead of trying to replace it. Otherwise use the `unattended` progress record and normal session continuation.

## Non-Interactive Runs

- Background Bash and PowerShell commands in `-p` runs have a time limit: 30 minutes by default, up to 2 hours with an explicit timeout, and 10 minutes in a prompt-text `-p` run. Raise limits with `BASH_DEFAULT_TIMEOUT_MS` and `BASH_MAX_TIMEOUT_MS`.
- A `-p` run stays open for main-conversation background work and then takes another turn with the outcome. Its default wait ceiling is 10 minutes, controlled by `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS`; raise it or set `0` for long unattended verification. Background work started by background subagents is also subject to that ceiling.
- Opening a run with `--bare` or setting `CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1` disables background tasks. Do not use either when unattended work relies on background execution.
- `claude -p "/goal <condition>"` runs a goal loop in one invocation. Use `--output-format stream-json --verbose` to observe progress in long runs, and choose permission settings appropriate to unattended work.
