# OpenCode Harness

Applies to OpenCode, including OpenCode used as a T3 Code provider. Extends `execution-discipline.md` and `harness-execution.md`.

## Background Execution

- The `shell` tool accepts `background: true`. Use it for every operation category that `execution-discipline.md` requires to run in the background. Pass an operation-specific `timeout` in milliseconds when needed; background calls otherwise have no timeout.
- The tool returns immediately with a process or session identity where available. Large output is shortened inline and retained in a managed file. When the process finishes, read the relevant section of that file instead of rerunning the command.
- Cancellation uses the returned identity or the task controls available in the active OpenCode or T3 Code version. Record how to inspect and stop any process started outside the tool, and clean up finished processes.
- Completion notifies the session, and OpenCode produces a continuation turn with the result. T3 Code also explicitly wakes threads for OpenCode background results. Inspect the result before dependent work. If a specific version does not resume a fully ended turn, keep the turn active and await with a bounded native wait or condition check rather than ending unattended work prematurely.
- Steering arrives at provider-supported tool-call boundaries. Keep tool-call batches small and coherent.

## Goals

OpenCode 2.2.5 and later has a native `/goal` command, including through T3 Code. Treat it as a user or host command; do not assume the agent can invoke `/goal` on itself. If an active goal already exists, work toward it. Otherwise use the `unattended` progress record and continue in-turn, and do not claim a goal was created unless a native API confirmed it.

## Non-Interactive Runs

`opencode run` executes a prompt without the interactive interface. Verify that the invocation waits for or surfaces background completions before exiting; if it does not, await required background work before the process ends so results are not lost. Keep `--auto` and session selection appropriate to the task and authorization.
