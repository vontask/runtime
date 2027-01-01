# Harness Execution

This guide extends the command execution, responsiveness and background rules in `execution-discipline.md` with harness-specific mechanisms and fallbacks. The requirements in `execution-discipline.md` apply regardless of what a particular harness supports; a missing convenience feature never relaxes them.

Supported harnesses are OpenCode, Claude Code, Codex and T3 Code, including these harnesses used through T3 Code providers. Capabilities below were checked against official documentation in January 2027. Confirm the active version's tool schema when behaviour differs, and follow the active harness's native mechanism rather than imitating another harness.

## Universal Rules

- Use the harness's native background execution facility for the long-running operation categories listed in `execution-discipline.md`, even when the predicted duration is short.
- Keep foreground tool batches small and coherent so the user can steer between them. Never pack many independent operations into one shell invocation or script.
- Give each background operation an identifiable purpose, output location and cancellation path. Keep it observable until it completes or is stopped.
- Continue useful work after starting a background operation, or end the turn and wait for the completion notification. Do not immediately poll or block on it in a way that defeats backgrounding.
- Inspect the completion result and exit status before dependent work or reporting completion. Clean up processes and temporary files that are no longer needed.
- Only when the active harness exposes no native background mechanism, start a managed process with recorded process identity, output file and explicit cancellation command. Do not use unmanaged shell detachment such as `&`, `nohup`, `Start-Job` or hidden window launches that lose output or cancellation.

## OpenCode

- The `shell` tool accepts `background: true`. The call returns immediately and the session is notified when the process finishes. Background calls have no timeout unless one is supplied, so pass an operation-specific timeout where the tool supports it.
- Large output is shortened inline and retained in a managed file. Read the relevant section of that file instead of rerunning the command.
- For a managed background process started outside the tool, record its process identifier and stop it explicitly when finished.
- Steering: in T3 Code, configure follow-up behaviour as Queue or Steer and use **Send now** to steer. OpenCode 2.2.5 or later supports `/goal` in T3 Code for continuing across turns until a completion condition is met.

## Claude Code

- The `Bash` tool accepts `run_in_background: true`. It returns a task identifier immediately, writes output to a file that can be read with the `Read` tool, and continues while Claude handles other work. The `PowerShell` tool follows the same timeout and background rules on Windows.
- List and stop background work with `/tasks` or `TaskStop`; `Ctrl+B` moves a running foreground command to the background. Stopping a task moves the turn on instead of waiting for it.
- Queued user messages are delivered when the current tool calls finish. `Ctrl+Enter` sends queued messages immediately and backgrounds work that can move to the background; `Esc` interrupts the turn. This is why tool-call batches must stay small.
- In non-interactive `-p` runs, background Bash and PowerShell commands have a time limit: 30 minutes by default, up to 2 hours with an explicit timeout, and 10 minutes in a prompt-text `-p` run. Raise the limits with `BASH_DEFAULT_TIMEOUT_MS` and `BASH_MAX_TIMEOUT_MS`. At exit, `-p` waits for main-conversation background work under a 10-minute default ceiling controlled by `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS`; raise it for long unattended verification.
- `--bare` and `CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1` disable background tasks and `Ctrl+B`. Do not use them for unattended work that relies on background execution.
- Claude Code provides `/goal` for continuing until a completion condition is met. For unattended work through T3 Code, remember that steering is processed only after the current batch of tool calls completes.

## Codex

- Codex uses resumable unified execution. Long-running shell commands continue as background terminals that can be inspected and cancelled without blocking the current turn.
- Use `/ps` to inspect background terminals and their recent output and `/stop` to stop background terminals started by the session. Prefer these native controls over shell-level backgrounding.
- In interactive sessions, `Enter` while Codex is working injects new instructions into the current turn, and `Tab` queues a follow-up for the next turn. For unattended continuation, `/goal` keeps a persistent target attached to the chat.
- `codex exec` provides non-interactive runs for scripts and automation, with `--json` for JSON Lines events, `--output-last-message` for the final message, and explicit sandbox and approval settings. Use `--sandbox workspace-write` for unattended local work and avoid bypassing approvals and sandbox unless the environment is already isolated.
- Under T3 Code, use the provider's Queue or Steer follow-up behaviour and `/goal` where supported.

## T3 Code

- T3 Code drives provider agents (OpenCode, Claude, Codex and others) and displays their activity. Background execution of an agent's shell commands is provided by the provider's native tool, not by the T3 integrated terminal. Use the provider mechanisms above.
- Follow-up behaviour is configured under **Settings → Chat → Follow-up behaviour** as Queue or Steer. **Send now** steers immediately where the provider supports it. Some providers, including Claude through T3 Code, process steering only after the current tool-call batch finishes.
- `/goal` is available with Codex, Claude and OpenCode 2.2.5 or later. A goal keeps the agent working across turns until the stated criteria are met.
- For multi-session unattended work, the `overnight-development` workflow runs fresh sessions with persistent state outside the project, session timeouts, model fallbacks and pause/resume handling. Use it rather than inventing a custom orchestration loop when the task matches its model.

## Fallback Pattern

When no native background tool exists:

1. Start the operation as a managed process with output redirected to a dedicated log file and a recorded process identifier.
2. Record how to inspect progress and how to stop it, in the task plan or progress note.
3. Continue independent work or wait on a condition signal; do not busy-poll.
4. Read the log and exit status when it finishes, stop it if cancelled, and remove the log only when it is no longer needed.
