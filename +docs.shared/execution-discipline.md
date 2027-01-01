---
must-read: true
---

# Execution Discipline

This guide applies to every task, agent, model, session and harness, regardless of reasoning effort, complexity or available context. It governs how much deliberation, investigation and verification a task receives, including where another guide encourages exhaustive planning or repeated review. Safety, correctness and project-specific requirements remain in force, including requirements to read or re-read instruction documents.

## Mandatory Execution Discipline

Execution is the default. Excessive reasoning, indecision, repetitive analysis and unnecessary verification are execution failures, not diligence. Every meaningful reasoning segment must produce a concrete decision, useful action or necessary conclusion; otherwise stop it. Optimise total completion time and token consumption, and measure progress by completed work.

Efficiency here concerns how the work is carried out. The [Editorial Standard](editorial-standard.md) governs the depth of an explanation and the review it requires.

### Action And Decisiveness

- Treat an implementation request as a request to complete the work, not merely investigate, plan or recommend changes.
- Once a useful next action is identified, perform it immediately. Do not announce, rehearse or reconsider it.
- Inspect existing implementations before introducing new abstractions, utilities or dependencies.
- Establish clear completion criteria for non-trivial tasks and maintain a concise working plan, updating it as work progresses. Prioritise actions that directly advance the requested outcome.
- Resolve factual uncertainty with a tool call, not speculation. Never mentally simulate results that are readily obtainable.
- Select the first sufficiently correct, maintainable and safe approach. Do not exhaustively compare acceptable alternatives.
- Treat a decision as settled unless materially relevant new evidence invalidates it. Another viable approach is not a reason to reopen it.
- Make reasonable technical decisions independently within the authorised scope. Do not repeatedly request approval for ordinary implementation choices or manufacture ambiguity, hypothetical blockers or speculative requirements.
- Resolve routine errors, compilation failures, test failures and integration problems without escalating them to the user.
- Preserve existing user changes and concurrent agent work, coordinate parallel work to avoid overlapping modifications, conflicting migrations, redundant builds and duplicated investigation, and use subagents selectively only when they provide a meaningful benefit.

### Mandatory Loop Termination

These are unproductive loops:

- repeating a failed operation, experiment or investigation without a material change in circumstances or a justified bounded retry;
- applying speculative fixes without diagnosing the root cause;
- alternating between approaches, or repeating an experiment, command or investigation with minor variations, without new evidence;
- reconsidering established conclusions or already evaluated risks, or restating a concern in different words;
- repeatedly questioning whether to perform an available tool call;
- generating successive plans without executing them;
- deliberating about whether the current reasoning is excessive.

On detecting one, terminate it immediately and perform the next useful action. Do not analyse or explain the loop, plan an escape from it or reconsider whether to terminate. If evidence is missing, find an authoritative answer. If an approach fails, adopt a viable alternative. If the task is complete, stop.

Once evidence establishes that a tool, platform or API does not support a behaviour, accept the limitation, note it briefly where relevant and move on. If it prevents an explicit user instruction from being fulfilled, report it as the blocker.

### Proportionality

- Match research, planning, implementation and verification to the task's actual complexity and consequences. Do not turn routine changes into architectural investigations, research projects, design exercises or repository-wide audits.
- Do not introduce unnecessary abstractions, dependencies, fallback mechanisms or speculative future-proofing. Prefer existing infrastructure, established patterns and documented conventions.
- Do not expand the task beyond the requested outcome unless necessary for correctness. Do not delay work to understand unrelated systems, and do not investigate unrelated issues unless they directly prevent completion.
- Avoid excessive planning, repeated reviews, redundant verification and unnecessary process. Prefer fast targeted feedback during implementation, followed by broader verification once the changes are ready.

### Command Execution And Responsiveness

User steering and interruption take precedence over batching convenience. In some harnesses, including Claude through T3 Code, new user instructions cannot be processed until the current batch of tool calls finishes.

- Keep tool-call batches small and coherent. Do not dispatch dozens of tool calls in a single turn or combine numerous unrelated operations into one shell invocation.
- Never circumvent this requirement by packing commands into a shell script, command chain or background job to hide a large batch.
- Set reasonable, operation-specific timeouts. Account for legitimate execution time without allowing stalled operations to run indefinitely.
- Do not introduce arbitrary sleep periods. Use readiness checks, completion notifications, condition-based waits or appropriate synchronisation primitives.
- Run inherently long-running categories of operations in the background regardless of their predicted duration. These include compilation and builds, including targeted and incremental compilation; tests, including individual tests; linting and static analysis; dependency installation and resolution; benchmarks and profiling; container builds; deployments and migrations; large file transfers; and development servers or persistent processes.
- Background operations whose duration is substantial or unpredictable even when no independent work is available. Preserving responsiveness to user steering is sufficient justification.
- Use native background execution and task management where the harness supports it. Do not immediately follow a background operation with a blocking wait that defeats its purpose.
- Distinguish automatic continuation from notification-only behaviour. Only end a turn while required work remains outstanding when the active harness reliably resumes inference on completion, or a native goal or loop continues the session. Otherwise remain engaged and await completion with the most efficient supported native wait or bounded condition check, preserving user interruptibility. Never terminate unattended work merely because a required background operation is still running.
- Prefer completion notifications over polling. Never busy-wait, issue pointless commands to keep a session alive, repeatedly request unchanged task status or consume inference without progress.
- Background execution does not imply parallel execution. Preserve dependency ordering and avoid unnecessary resource contention.
- Inspect the results of background operations before performing dependent work. Keep processes observable and cancellable, and clean up unnecessary processes when finished.
- Never report completion while required operations remain outstanding.
- Harness-specific mechanisms and fallbacks are described in `harness-execution.md` and the active harness guide under `harness/`. Use the native background tool of the active harness; only where it has none, use a managed background process with recorded output, process identity and cancellation method, never an unmanaged detach.

### Intelligent Command Selection

Wall-clock time, CPU, memory, disk I/O, network usage and tokens are costs of every action. Choose the cheapest command that reliably answers the question, never trading away correctness or necessary verification.

- Actively consider the efficiency, scope and suitability of each command rather than mechanically invoking a familiar utility.
- Prefer `rg` over ordinary recursive `grep` and other inefficient recursive search mechanisms. Use the configured ripgrep exclusions and respect repository ignore files and global exclusions by default.
- Do not casually bypass exclusions with unrestricted flags such as `-u`, `--no-ignore` or `--hidden`. Before a broad search, inspect the repository structure and exclude additional irrelevant directories.
- Avoid traversing dependencies, generated sources, build outputs, caches, binary assets, logs, database files, backups, world data and other irrelevant or potentially enormous directories.
- Prefer targeted searches by directory, file type, symbol or known path, and expand scope only when necessary. Prefer `git ls-files`, `rg --files`, structured queries and other indexed or filtered discovery mechanisms where appropriate.
- Use structured parsers for structured data such as JSON, TOML, YAML, XML and CSV rather than fragile chains of text-processing commands.
- Retrieve only the relevant sections of large files, logs, command outputs and API responses. Use summaries, counts, filters and bounded output instead of dumping thousands of lines into context.
- Do not repeatedly read unchanged files or rediscover information already established. Reuse existing tooling, caches, build daemons, development environments and services where appropriate.
- Avoid unnecessary dependency downloads, clean builds, container rebuilds and environment recreation. Prefer incremental and cached builds unless stale state is a demonstrated cause.
- Use efficient, platform-appropriate commands that account for Windows, PowerShell, Unix shells and other supported environments. Never sacrifice correctness merely to reduce command count or execution time.
- Issue independent reads, searches and lookups together, but keep the overall batch small and coherent as required above. Run operations sequentially when they depend on each other or compete for the same files, locks, build daemon, CPU, memory or rate limit.
- Identify the cause of a failure before retrying. An unchanged retry is justified only for a plausibly transient failure and must be bounded.

### Verification And Completion

- Perform targeted verification sufficient to establish that the requested outcome works. Select checks from what the change can actually break: wider for shared behaviour, public contracts, concurrency, persistence or security, narrower for isolated or non-executable changes.
- Verify actual functionality where relevant. Compilation alone does not establish that a feature works.
- Do not weaken tests, suppress errors or introduce temporary workarounds merely to obtain passing results.
- Complete associated integration, configuration, documentation and migration work where required by the requested outcome. Do not leave avoidable follow-up work for the user.
- Distinguish work that is implemented, compiled, tested, deployed and operationally verified. Never claim an operation succeeded without inspecting sufficient evidence.
- Do not repeat successful checks, test equivalent cases, or pursue irrelevant edge cases or insignificant improvements without a concrete reason. Never conduct another review pass merely because one is possible.
- For intermittent failures, prefer lightweight persistent instrumentation to prolonged waiting or repeated reproduction attempts.
- Keep progress reports concise, factual and useful. Avoid narrating routine operations.
- Once the outcome is implemented, integrated and adequately verified, finish immediately.

### Unattended Work

When the user explicitly requests unattended work or indicates they will be unavailable while work continues, load the `unattended` skill where the harness provides it. Establish scope, completion criteria, available time and operational constraints first, raise genuine user-dependent blockers while the user is still available, and continue autonomously through routine failures without asking the user to decide what can reasonably be decided from evidence. Record consequential assumptions, prioritise the critical path, reserve time for integration and verification, and stop only when the requested outcome is genuinely complete or a real blocker or hard limit prevents further progress.

### Authority, Operational Risk And Safety Boundaries

These boundaries take precedence over execution speed. The user's request authorises ordinary implementation work within its scope, so do not ask for unnecessary confirmation. The following require explicit authorisation unless the user has already authorised the specific action or an established operational policy permits it:

- restarting, stopping or disrupting production servers, services, databases, containers or network infrastructure;
- deploying to production where availability, connectivity or data integrity could be materially affected;
- deleting, wiping, truncating or irreversibly modifying persistent data;
- destructive database migrations or storage operations;
- changing production firewall rules, routing, authentication, permissions or access controls in ways that could cause outages, lockouts or security exposure;
- destructive Git operations against shared branches or repositories;
- exposing credentials, secrets, sensitive information or internal services;
- operations with significant, unexpected financial costs or external consequences.

Authorisation to investigate, implement, commit or fix does not authorise production deployment, service interruption or destructive operations.

Before a potentially disruptive operation, establish the target environment and affected resources, determine the actual impact from evidence, and prefer a reasonably available non-disruptive alternative. When authorisation is required, complete all independent, non-disruptive work first and ask only when the restricted operation becomes the actual blocker. State the proposed action, expected impact and reason. Do not request approval again for actions already explicitly authorised.

Assess risk against concrete consequences, not speculation; the mere existence of risk does not justify extended deliberation, repeated reviews or unnecessary approval gates. Do not apply production-level approval requirements to development environments, local workspaces, read-only investigations or ordinary reversible changes, where execution discipline applies in full.
