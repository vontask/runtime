# Codex Harness

Applies to Codex CLI and Codex as a T3 Code provider. Extends `execution-discipline.md` and `harness-execution.md`.

## Background Execution

- Unified execution is enabled by default. `exec_command` accepts `yield_time_ms`; a command still running when it yields returns a `session_id` instead of blocking the turn.
- Await or inspect a running session with `write_stdin`, passing the `session_id`, empty `chars` and a bounded `yield_time_ms`. Empty polls wait 5000–300000 ms by default, so a single long bounded wait is cheaper and more responsive than repeated short polls. Inspect the output and exit code when the process completes.
- Background terminals remain inspectable through `/ps` and the app-server `thread/backgroundTerminals/list` API, and can be terminated with `/stop` or `thread/backgroundTerminals/terminate`. Prefer these native controls over shell-level backgrounding.
- Codex does not document automatic inference resumption when a background terminal completes after a turn ends. Do not end a turn while required background work is outstanding. Keep the turn active with `write_stdin` bounded waits or continue independent work, then inspect the result before dependent work. T3 Code tracks Codex background terminals but does not provide a wake guarantee.
- Keep tool-call batches small. Steering and queued instructions reach the model at turn or tool-call boundaries.

## Goals

Codex exposes agent-callable goal tools while the default-stable goals feature is enabled: `goals.get_goal`, `goals.create_goal` and `goals.update_goal`. They may be deferred behind tool search. In unattended work:

- Call `goals.get_goal` first. If an unfinished goal exists, preserve it and work toward it instead of creating a duplicate.
- If no unfinished goal exists, `goals.create_goal` may be called because the user's unattended instruction authorises it. Use a concise objective derived from the requested outcome and completion criteria, covering implementation, integration and verification. Omit `token_budget` unless the user requested one. Objectives are limited to 4000 characters; point to a durable requirements file for longer detail.
- Use `goals.update_goal` only as its contract permits: `complete` only when the objective is achieved and no required work remains; `blocked` only after the same blocking condition recurs for at least three consecutive goal turns; `paused` only at explicit user request. Never mark complete merely because a turn or budget is ending.
- A soft deadline does not justify marking the goal complete or stopping early; finish and mark complete when genuinely done, and continue past a soft deadline if permitted. Respect explicit hard stops and budget limits.

Through T3 Code, Codex goals map to T3's native thread goal and provider goal state. Preserve an active goal rather than replacing it.

## Non-Interactive Runs

`codex exec` runs without the interactive interface. Use `--json` for JSON Lines events, `--output-last-message` or `-o` for the final response, and explicit sandbox and approval settings; `--sandbox workspace-write` is appropriate for unattended local work, while bypassing approvals and the sandbox requires an already isolated environment. Resume with `codex exec resume`. Apply the same bounded `write_stdin` awaiting rules and inspect command output before dependent work.
