# Docs Workflow

This guide defines the mandatory documentation workflow for Oceanias repositories.

Use it whenever creating documentation or modifying a documented system. Keep documentation concise, durable, and focused on information that materially helps someone understand, modify, debug, or extend the system.

## Annotated Contents

- [Example Compliance — Hard Invariant](#example-compliance--hard-invariant) - **Mandatory:** Examples must comply with every applicable rule and change with the rules.
- [Permanent Documentation — Mandatory Exclusions](#permanent-documentation--mandatory-exclusions) - **Mandatory:** Never include current-state reports, development history or testing material.
- [Documentation Location](#documentation-location) - **Mandatory:** `+docs` placement, extensive-system folders and `+overview.md`.
- [File Naming](#file-naming) - **Mandatory:** Two-word hyphenated filenames and matching title headings.
- [Documentation Content](#documentation-content) - **Mandatory:** What to document and what to leave to the code and configuration schema.
- [System Boundaries](#system-boundaries) - **Mandatory:** One system per guide; consumers document their own behaviour.
- [Annotated Tables Of Contents](#annotated-tables-of-contents) - **Mandatory:** When and how to write the index, the importance labels and how to read with it.
- [Updating Existing Documentation](#updating-existing-documentation) - **Mandatory:** Read the whole document first and reconcile companion guides.
- [Change Workflow](#change-workflow) - **Mandatory:** Search, update, clean and create guides when a system changes.
- [Context Efficiency](#context-efficiency) - **Mandatory:** State each requirement once and keep universal guides small.
- [Guide Front Matter](#guide-front-matter) - **Mandatory:** `must-read: true` metadata and its consequences.
- [Shared Instructions](#shared-instructions) - **Mandatory:** Edit shared instructions only in `plantev/instructions`.

## Example Compliance — Hard Invariant

Documentation examples must comply with every applicable documented rule, convention, API, and architectural pattern, including rules defined in other relevant guides.

Any change to documentation rules, conventions, APIs, or architectural patterns must update every affected example in the same change.

A documentation change is incomplete if it leaves behind an outdated, contradictory, or noncompliant example. Correct the example rather than weakening the rule it violates.

## Permanent Documentation — Mandatory Exclusions

**NEVER put a current-state report, development history, or testing material in permanent system documentation.** This applies to every filename, heading, paragraph, example, table, checklist, footnote, and appendix. Renaming a section or moving the same material into prose still violates this rule.

**Always exclude** the following material from permanent guides and overviews.

* “Current state”, “as of this revision”, implementation status, milestone summaries, completed work, pending tasks, handoffs, and next steps.
* Test plans, test commands, test class references, manual or live testing instructions, verification checklists, results, coverage reports, and statements about what remains unverified.
* Build results, generated output counts, repository surveys, commit hashes, deployment progress, and claims about which projects or servers happen to use a feature today.
* Before-and-after comparisons, change summaries, superseded designs, and explanations of what a particular patch added or fixed.

Keep progress and verification evidence in the task handback, pull request, or a dedicated investigation record. Put reusable testing procedures in a dedicated testing guide. Do not append any of this material to a system guide, even when the task explicitly requires testing or a verification report.

**Write the durable rule directly.** For example, write “A placeholder falls back to a positional name when its source cannot be identified.” Delete “No positional placeholders remain in the six projects.” Write “A failed reload preserves the last valid configuration.” Delete “Live reload testing is still pending.”

Do not preserve superseded information merely to explain that it changed. In particular, avoid wording such as:

* "Previously, the system..."
* "This was changed from..."
* "The old implementation..."
* "Unlike the previous behaviour..."
* "This now..."
* "As of this change..."

Document supported compatibility and migration contracts directly. Include a format version, accepted legacy input, or required operator action when readers need it to use the system safely. This exception never permits rollout status, implementation history, or verification notes.

## Documentation Location

Oceanias repositories differ in size and structure. Follow the repository's established documentation structure rather than forcing a layout onto it.

The following conventions apply where the repository has not established a more specific structure:

* General repository-wide guides belong in the root `+docs` directory.
* Keep the shared instruction directory `+docs.shared/` reserved for centrally maintained instructions. Do not place repository-authored documentation there.
* System-specific documentation belongs in the `+docs` directory of the top-level subproject that owns the system:

```text
<top-level-subproject>/+docs/
```

Do not place a subproject's `+docs` directory deeper than that top-level subproject, including when the subproject contains additional projects or modules. Document every system owned by that subproject in its top-level `+docs` directory.

Create the relevant `+docs` directory when system documentation is required and the directory does not yet exist.

### Extensive Systems

When the documentation for a single system outgrows one coherent guide, create a dedicated system folder under the owning subproject's `+docs` directory:

```text
<top-level-subproject>/+docs/<system>/
```

The system folder name is the system's short, stable name, ordinarily one word.

Every system folder must contain an entry-point document named exactly:

```text
+overview.md
```

The overview is the only document a parent index or `AGENTS.md` links to. It must index every focused guide in the folder, explain the system's ownership and boundaries, and be self-contained enough that a maintainer can choose the right focused guide from it alone. Do not enumerate the focused guides in the parent index; the overview owns that index.

The `+overview.md` name is a deliberate exception to the ordinary filename rules. Its top-level heading must be:

```markdown
# Overview
```

Focused guides inside a system folder use two-word filenames by default, matching the normal documentation convention:

```text
tide/+docs/server/server-topology.md
tide/+docs/server/server-scope.md
```

A system whose subjects genuinely need more expressive names may use three-word filenames instead, but the folder must choose one word count and apply it consistently to every focused guide. Do not mix two-word and three-word filenames inside one system folder.

A system folder holds only that system's guides and its overview. Do not nest further folders or use the folder for generic notes. Create the folder only when splitting the system genuinely improves discoverability and each guide has a coherent subject; keep a single two-word guide while one document remains coherent.

Repository-specific instructions and documentation are owned by the consuming repository. Shared instructions in `+docs.shared/` are owned by `plantev/instructions` and must never be edited directly in a consuming repository.

The canonical instructions repository is the exception to the `+docs` layout: its distributable shared guides live under `content/` and are synchronised into `+docs.shared/` downstream.

## File Naming

Every documentation Markdown filename outside a second-level system folder must contain exactly two words joined by one hyphen:

```text
code-style.md
war-system.md
```

Focused guides inside a second-level system folder use the folder's chosen word count as defined under Extensive Systems. They must still use hyphens and must not mix word counts within the folder.

There is no additional required naming pattern. Preserve an existing repository naming family where one is clearly established.

`AGENTS.md`, `README.md`, and a system folder's `+overview.md` are conventional entry-point names and are exempt from this pattern.

The top-level heading, which follows any front matter, must exactly match the filename converted to title case, except for `+overview.md`. For example, `code-style.md` must begin with:

```markdown
# Code Style
```

and `server-topology.md` must begin with:

```markdown
# Server Topology
```

A `+overview.md` must begin with `# Overview`.

## Documentation Content

Document a system's current design, behaviour, architecture, important constraints, and other durable context needed to maintain it effectively. A feature does not need documentation merely because it was added or touches a documented system, and a small feature's event flow, conditions or implementation must not be documented just to show that documentation was updated. If the code and configuration make the feature clear, leave it there. First decide whether there is a lasting, non-obvious contract that a maintainer actually needs to know.

Write documentation as though the current implementation has always been the implementation being described. Explain what the system **is and does**, not what was added, removed, renamed, replaced, or changed while developing it.

Do not duplicate implementation details that are already obvious from reading the code. Exclude incidental or low-value details such as sounds, trivial presentation choices, obvious method-level behaviour, and similarly insignificant implementation facts.

Do not document volatile implementation identifiers. Method names, field names, local helper classes, listener names, package layout, exact call sequences, and internal data field names change too readily and make documentation expensive to maintain. Describe responsibilities, ownership, boundaries, and invariants instead. Mention a name only when the name itself is a lasting contract, such as a persisted key, wire-format field, protocol value, public command, or configuration key required to explain a safety constraint.

Do not list volatile configuration options, defaults, or individual key names in system documentation. Those details belong in the configuration schema and change too frequently for a durable guide. Document the configuration's role, ownership, lifecycle, and non-obvious operational constraints instead; mention a specific option only when it is essential to explain a lasting contract or safety requirement.

Prefer concise explanations of decisions, relationships, invariants, lifecycle, extension points, and non-obvious behaviour over exhaustive descriptions.

Use Australian English for repository-authored prose, including spellings such as `behaviour`, `finalise`, and `normalise`. Keep conventional serialization vocabulary in American English: `serialize`, `deserialize`, `serializer`, `deserializer`, and `serializable`. Preserve exact names and spellings when referring to source declarations, external APIs, protocols, configuration keys, or quoted text.

## System Boundaries

Each guide documents one system and the contracts it owns. Do not describe a consumer's behaviour, configuration, policy, or presentation merely because that consumer calls into the system.

When another system uses this system one-directionally, document only the boundary the consumer depends on: accepted input, returned results, lifecycle, and invariants. Put the consumer's own integration, decisions, and behaviour in that consumer's guide.

Describe both sides of a relationship only when each system genuinely owns part of the shared behaviour. In that case, keep each guide focused on its own obligations and reference the other system by its contract rather than duplicating its internals.

Remove material that belongs to another system. If a section has drifted into a consumer, a neighbouring module, or an unrelated feature, move it to the guide that owns that subject. Do not leave unrelated subject matter inside a system guide merely because it was historically grouped there.

## Annotated Tables Of Contents

Every substantial documentation guide must begin with an annotated table of contents that lets a reader choose the sections they need without reading the whole document first. Add one to each guide with multiple sections where selective retrieval helps, ordinarily three or more indexed sections and roughly forty lines or more. Do not add one to trivial documents such as short notes, single-section guides, stubs, or brief entry-point overviews where it provides no meaningful benefit. New guides follow this convention; bring existing substantial guides into line when editing them.

A guide marked `must-read: true` omits Annotated Contents. Harnesses load such a guide whole at the start of every task, so an index would only add context.

Place the index near the beginning, after the title and any introduction and before the first substantive section. Use the heading `Annotated Contents` at the same heading level as the document's main sections. Keep the index a compact, flat list with no unnecessary nesting. Use only the labels `Mandatory`, `Contextual` and `Reference`. Describe the actual subject and any significant constraint rather than paraphrasing the heading. A Mandatory entry names the obligation, for example:

```markdown
- [Annotated Tables Of Contents](#annotated-tables-of-contents) - **Mandatory:** every substantial guide must begin with an annotated table of contents.
```

Keep entries concise and omit sections whose inclusion would only repeat another entry.

### Importance Classification

Classify every indexed section from the document's actual authority. Do not invent requirements, elevate recommendations into obligations or weaken existing rules.

* **Mandatory:** binding requirements, prohibitions, strict conventions, required workflows and architectural constraints. Wording such as "must", "never", "always", "required" and equivalent expressions of obligation establishes a mandatory section. A section containing both mandatory requirements and softer guidance is mandatory; identify the relevant constraints in its description.
* **Contextual:** recommendations, preferred patterns, conditional guidance and conventions that permit deliberate exceptions.
* **Reference:** explanations, examples, API references, architectural descriptions and other primarily informational material.

Where a section does not state its importance explicitly, infer it from its wording, purpose and surrounding context, including document-wide statements that establish whether the document's rules are mandatory. Do not rely on keywords alone.

Keep the annotated contents synchronised with the document. When changing a heading, adding, removing or moving a section, or changing a section's requirements or purpose, update the index in the same change so its links, descriptions and classifications remain accurate and every indexed section is covered.

### Reading And Editing

Read a document's annotated contents before deciding which sections to retrieve, and use it to locate relevant sections without relying on targeted keyword searches. After selecting a section, read it fully. Before implementing work governed by a guide, read every applicable mandatory section in full; never treat an index description or an isolated search match as a substitute for the complete requirement.

When editing a document, read the document in full before changing it. Targeted searches and the annotated contents are for consuming documentation, not for editing it.

## Updating Existing Documentation

Before modifying an existing document, read the complete document to understand its purpose, structure, terminology, existing requirements and relationships between sections. Only trivial corrections, such as fixing a typo or a broken link, are exempt from this full read.

Integrate changes cohesively rather than inserting guidance into an isolated section. Check for contradictions, duplicated requirements, outdated statements, inconsistent terminology and implications for other sections. Update every affected section together and keep the annotated contents accurate.

Review relevant companion documents when a change affects shared or cross-document conventions. Search other shared guides and companion documents for contradictory or overlapping advice about the changed rule, not only guides directly linked from the edited section. Reconcile every conflicting statement in the same change so the instructions do not give two different answers. Update affected guides in the same change so documentation remains coherent as a whole rather than accumulating individually reasonable changes that are collectively inconsistent.

## Change Workflow

Whenever modifying a system, quickly search its relevant existing documentation before finishing. When editing an existing guide, apply Updating Existing Documentation before changing it. Update every guide that the change makes inaccurate, materially incomplete, misleading or outdated about its own subject, and no other guide.

Before finishing, check every edited section for status reports, testing material, and development history. **Remove them.** Rewrite stale rules in place. If a sentence only tells readers what happened during the task or what someone observed in a particular checkout, delete it. Do not append unrelated feature details to a guide because the feature happens to consume that system.

Documentation must not leave obsolete behaviour alongside its replacement unless the obsolete behaviour remains relevant to a current compatibility or migration requirement.

Never retrofit a feature into an existing guide that does not genuinely cover it. If the feature warrants lasting documentation and no guide fits, create a focused new guide instead; do not hesitate to do so merely to avoid a new file. If the feature does not warrant a guide, create neither a new guide nor an unrelated addition to an existing one.

When introducing a substantial new system with non-obvious architecture or contracts, create appropriate system documentation if none exists.

Whenever adding a repository-specific documentation guide, update the repository's root `AGENTS.md` to reference the guide so agents can discover and apply it when relevant. Add repository-specific references outside the managed shared-instruction section; do not edit the managed section directly.

## Context Efficiency

Shared guides are loaded into agent context, so every sentence has a cost. State each requirement once, in the guide that owns it, and reference it from other guides instead of restating it. Reserve `must-read: true` for content that applies to every task, and place specialised guidance in conditional guides that are loaded only when the task needs them. Omit filler, repeated examples and justification that does not help apply a rule. Keep one example per non-obvious rule, and keep examples that show exact layout, names or directive strings. Never trade a requirement, exception, precedence order, numeric limit or modality such as must, never or mandatory for brevity.

## Guide Front Matter

A guide may start at byte 0 with YAML front matter, placed before the title heading and delimited by `---` lines. Front matter is distributed unchanged and holds only machine-read metadata.

The top-level boolean `must-read: true` marks a guide as mandatory for every task. Reserve it for guides that genuinely apply to every task, and never scope a mandatory guide to a repository group. Any other value, or the absence of front matter, leaves a guide task-specific. A mandatory guide omits Annotated Contents, as the section above requires. The managed root section lists mandatory guides from this metadata, so mark or unmark a guide here rather than editing a list.

## Shared Instructions

Changes to shared instructions must be made in `plantev/instructions`. They are synchronised into each consuming repository as ordinary tracked files under `+docs.shared/`.

Do not edit files under `+docs.shared/` in a consuming repository. A downstream divergence check compares those files, and the managed section of the root `AGENTS.md`, against the upstream revision recorded in `+docs.shared/.sync-manifest.json`.
