# Harness Execution

This guide routes harness-specific execution details. The binding requirements remain in `execution-discipline.md`; a harness limitation never relaxes them.

Provisioning in the agents environment loads only the active harness guide automatically: OpenCode loads `harness/opencode.md`, Claude Code imports `harness/claude.md`, and Codex embeds `harness/codex.md`. Read the matching guide if it is not already loaded, and do not load guides for other harnesses. T3 Code provider details are covered in each provider guide.

- [OpenCode](harness/opencode.md)
- [Claude Code](harness/claude.md)
- [Codex](harness/codex.md)

## Background Completion And Continuation

Do not end a turn with required work outstanding unless the active harness reliably resumes inference when background work finishes, or a native goal or loop continues the session. Verified behaviour in January 2027:

- Claude Code delivers background task completion to the model as a new turn, including in T3 Code.
- OpenCode notifies the session on completion and produces a continuation turn; T3 Code explicitly wakes the thread for OpenCode background results.
- Codex background terminals retain output and inspectable state through `/ps` and the app-server background terminal APIs. Do not rely on automatic inference resumption when a turn ends. Keep the turn active and await with `write_stdin` using bounded `yield_time_ms` values instead.

Where automatic continuation is unavailable, await completion with the native wait or bounded condition check named in the active harness guide. Follow `execution-discipline.md` for responsiveness and against busy-waiting, no-op commands, arbitrary sleeps and unnecessary inference.
