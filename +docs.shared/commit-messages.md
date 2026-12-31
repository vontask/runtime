# Commit Messages

Follow the [Editorial Standard](editorial-standard.md) for all human-readable text, including internal prose.

This guide defines the mandatory commit message conventions for participating repositories.

Use it whenever writing a commit message or proposing one in a checkpoint handback. It governs both actual Git commits and the commit message recommended to the user when work is handed back, including when no commit is created.

---

# Annotated Contents

- [Commit Behaviour](#commit-behaviour) - **Mandatory:** Commit only on explicit request; every checkpoint handback includes a ready-to-use message.
- [Revisions](#revisions) - **Mandatory:** Check whether earlier work is committed to choose between a full and a revision-only message.
- [Prefixes](#prefixes) - **Mandatory:** No manual repository or conventional-commit prefixes.
- [Discord Notification Suppression](#discord-notification-suppression) - **Mandatory:** The exact `[dc skip]` directive.
- [CI Suppression](#ci-suppression) - **Mandatory:** The exact `[ci skip]` directive; both directives for automated documentation synchronisation commits.
- [Message Structure](#message-structure) - **Mandatory:** Required subject; optional brief and extended descriptions.
- [Subject Line](#subject-line) - **Mandatory:** An imperative verb and a specific description of the change.
- [Body](#body) - **Mandatory:** Proportional detail without fabrication.
- [Style And Quality](#style-and-quality) - **Mandatory:** Lowercase styling and repository terminology.
- [Examples](#examples) - **Reference:** Worked examples including an automated synchronisation commit.

# Commit Behaviour

Never create a commit automatically. Create a commit only when the user explicitly requests one.

After completing a checkpoint, always include a ready-to-use commit message in the handback, even when no commit was requested. This applies to every task, not only work that ends in a commit and not only when the user asks for a commit or a commit message. The user must be able to copy the proposed message directly without inventing, rewriting, or completing it.

The proposed message must obey every convention in this guide. When it uses an extended description, the user decides whether to include that description; the subject line is always the minimum viable form.

---

# Revisions

When the user asks for changes to work that was already handed back in the current session, do not propose a commit message covering only that revision.

Before proposing the message, quickly check the repository's commit history and working tree to determine whether the earlier work has already been committed:

- **Earlier work is not committed yet:** provide an updated full commit message covering all of the changes the user is about to commit, not only the revision just made.
- **Earlier work is already committed:** provide a commit message covering only the new revision.

Do not assume earlier work was committed merely because a commit message was proposed or shown previously. Base the message on the state the quick check actually shows.

---

# Prefixes

Do not include repository-specific prefixes manually in a commit message, including prefixes such as `[multi]`, `[tide]`, `[opal]`, `[frame]`, or similar.

If the repository applies such prefixes automatically through a pre-commit hook or other tooling, let that tooling add them. Restating or guessing them produces a duplicated or incorrect prefix.

Do not use conventional commit prefixes such as `feat:`, `fix:`, `chore:`, or `refactor:` unless the user explicitly requests them.

---

# Discord Notification Suppression

Fat Pigeon publishes commit notifications to Discord. A commit can suppress its own Discord notification by including the exact directive:

```text
[dc skip]
```

The directive may appear in the commit subject or anywhere in the commit body. Use the exact spelling shown above.

This directive affects Discord commit notifications only. It does not suppress, skip, or alter CI execution, GitHub Actions, branch protection, or any other automation. Do not conflate Discord notification suppression with skipping CI.

---

# CI Suppression

GitHub Actions skips workflow runs for a commit whose message includes the exact directive:

```text
[ci skip]
```

The directive may appear in the commit subject or anywhere in the commit body. Use the exact spelling shown above.

This directive affects CI execution only. It does not suppress Discord commit notifications; use `[dc skip]` for that. When a commit needs both, include both directives.

Automated documentation synchronisation commits **MUST** include `[dc skip]` and `[ci skip]` in the actual Git commit message, not merely in a pull request title or description. Both directives must be part of the commit that Git records.

---

# Message Structure

A commit message follows this structure:

```text
<required subject line>

<optional brief description>

<optional extended description>
```

1. **Subject line** — required. A concise, meaningful summary that communicates the change independently of the body.
2. **Brief description** — optional. Use when the change benefits from additional context. Summarise what changed and, where useful, why, in enough detail for someone reading the history to understand the decision.
3. **Extended description** — optional. Use for larger implementations or changes that benefit from a breakdown. Write bullet points using `-` as the marker.

The brief description and extended description can be used independently or together where appropriate. Do not force unnecessary sections into a simple change.

---

# Subject Line

The subject line is required. It is reasonably brief and sufficiently descriptive to stand on its own, so that the change remains understandable even when the optional body is omitted.

The subject line must always start with a verb, so the first word is never an article, noun, or other non-verb. Use an imperative verb, such as `fix`, `add`, `remove`, `make`, `normalise`, or `update`.

Keep the articles and prepositions a colleague would use when describing the change. For example,
`stop reporting a failed transfer after a successful connection` explains when the report was misleading.
The imperative convention applies to the subject. The body can explain how the failure arose in ordinary prose.

Avoid vague subjects that communicate little:

```text
fix issues
update code
improve system
```

Describe the actual change rather than exaggerating its importance.

---

# Body

Include a body when the reason for a change or its consequences would be difficult to infer from the subject.

The brief description summarises what changed and, where useful, why. The extended description breaks a larger change into bullet points.

Do not repeat the subject line in the body.

Explain meaningful behavioural changes, architectural decisions, or important fixes rather than listing every modified class or file.

Keep the level of detail proportional to the change. A one-line fix does not need a body; a large implementation benefits from a short breakdown.

Do not fabricate implementation details or claim verification that was not performed.

---

# Style And Quality

Use lowercase styling throughout the commit message, including the subject line and any body text.

Automated commits, such as documentation synchronisation commits, may use the capitalised subject form.

Use established technical terms when they convey the change precisely.

Avoid descriptions that sound impressive but communicate little.

Use the repository's own terminology for systems and features, such as the module names and feature names used elsewhere in the repository, rather than inventing new vocabulary.

---

# Examples

A small fix:

```text
remove the reboot plan after a successful reboot

a completed reboot left its plan in place, so the node could be rebooted again before it was fully restored.
```

A moderate change:

```text
add bukkit to velocity command forwarding

commands issued on a bukkit node are now forwarded and resolved on the target velocity node instead of relying on local state.
```

A larger implementation:

```text
add native distributed tebex integration

- poll each store for pending commands from an elected node
- fulfil and acknowledge payments per store
- expose in-game diagnostics for store state and pending work
```

An automated documentation synchronisation commit:

```text
Synchronise shared instructions [dc skip] [ci skip]

synchronise instructions from plantev/instructions at the current upstream revision.
```
