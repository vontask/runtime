# Editorial Standard

Every sentence must earn its place. A polished passage fails if the reader learns nothing useful from it.

Apply this standard whenever you write, generate, change, or review human-readable text in any language. That includes
internal prose and messages inside machine responses. Follow local presentation rules, code style, and design patterns.
Technical conventions govern identifiers, source syntax, protocol values, and machine formats.

## Annotated Contents

- [Editorial review](#editorial-review) - **Mandatory:** Review meaning in context before accepting prose.
- [Information and evidence](#information-and-evidence) - **Mandatory:** Cut repetition and verify claims.
- [Websites and releases](#websites-and-releases) - **Mandatory:** Separate positioning from news.
- [Interfaces and instructions](#interfaces-and-instructions) - **Mandatory:** Put consequences before decisions.
- [Engineering prose](#engineering-prose) - **Mandatory:** Explain contracts and failure modes.
- [Errors and diagnostics](#errors-and-diagnostics) - **Mandatory:** Give each audience safe, useful information.
- [Natural writing](#natural-writing) - **Mandatory:** Remove formulaic phrasing and preserve original humour.
- [Voice and usage](#voice-and-usage) - **Mandatory:** Preserve terminology and use Australian English.
- [Automated checks](#automated-checks) - **Mandatory:** Limit rules to the contexts they can judge.

## Editorial review

Before handing over new or substantially revised prose, **review each substantive passage in place**. A headline or
warning can be a whole passage. Read the surrounding headings, controls, examples, and related messages together.

1. **Meaning.** What does this tell the reader? Why do they need it here? Name the decision, understanding, or
   experience it supports. If you can only describe the space it fills, delete it.
2. **Evidence.** Is it specific enough to use? Check the claim, terminology, and consequences in each relevant state
   against the source of truth. Restore any missing condition or explanation the reader would have to guess.
3. **Deletion.** Is it already said elsewhere? Read without each doubtful sentence. If the passage works better or
   loses nothing, cut it. Remove the whole section when appropriate.
4. **Delivery.** Read the result aloud. Is this the most natural way to say it to this person? Fix awkward rhythm,
   then inspect the final wording in context. Passing lint never completes this review.

Apply the rules forward. Leave good copy alone. Preserve meaning, placeholders, tags, colours, configuration keys, and
required line order during rewrites and formatting changes. Update related references when a name changes.

## Information and evidence

Start with what the reader came to find out. Drop introductions that announce the subject, transitions that merely
mark progress, and conclusions that repeat the last paragraph. Keep a summary that lets someone decide whether to
read on. Repeat a warning at the point of risk if the reader could arrive there directly.

Prefer the precise term an audience uses. A photographer choosing an export format may need “JPEG doesn't support
transparency”. An implementer may need the exact alpha channel representation. Keep terms such as SHA-256, EXIF,
OKLCH, and UUID v4 when the distinction matters. Explain unfamiliar terms through their use. Never sacrifice accuracy,
causality, or a useful exception for brevity.

Name the affected feature, platform, format, and version when known. “Tested on 1.21.4” establishes no minimum
version. Verify storage, transmission, retention, and processing location separately. Local processing alone cannot
establish that nothing leaves a device. Preserving transparency says nothing about retaining every pixel. Never invent
measurements, guarantees, endorsements, ratings, or usage figures.

## Websites and releases

A visitor deciding whether to stay needs to recognise the work and who it serves. Try another organisation's name
in the headline. If it fits almost anywhere, find a distinguishing fact or let the product lead. Give supporting
copy a different job, such as naming a constraint or showing a representative result. Never fill space for visual
balance, search rankings, or a word count. Hide empty sections. Keep metadata and structured descriptions accurate
when read apart from the page.

The examples throughout this guide assume the stated facts are verified. They illustrate editorial decisions.

- **Organisation.** Under the Vontask name, delete “Vontask makes software.” If the next block already identifies
  the product and its purpose, another introduction delays the answer. A directory listing viewed alone might need
  “Vontask develops Runtime, a deployment platform for teams running their own infrastructure.”
- **Positioning.** “Simpler deployments for everyone” gives no way to judge fit. “Deploy applications to servers
  you already run” identifies both the task and the infrastructure. Use it only for a working capability.
- **Product page.** Replace “Built in the open” with “Read the source” as the repository link. Give the licence
  where reuse matters. Omit the order in which products were developed unless it affects a reader's decision.
  Claims of simplicity, openness, innovation, quality, or productivity need evidence a reader can assess.
- **Changelog.** “Improved import reliability” conceals the affected case. “Fixed an import failure when a CSV
  header contained a comma” tells someone whether to try their file again.
- **Announcement.** “We're excited to share our progress” reports the team's feelings. “The preview closes on
  30 November 2026. Export your projects before then” gives participants a deadline and an action. Keep temporary
  news out of permanent positioning. Label plans in roadmaps and list only delivered features as available.

## Interfaces and instructions

Address the reader as “you”. Use “players” for other people or a general rule. Give instructions in the imperative.
Someone choosing a kit mid-fight needs to understand the choice in one reading. A migration procedure may need several
paragraphs. Apply local length and punctuation limits to their own components.

- **Names and actions.** Name the object or lead with the action. Prefer “Download WebP” to “Submit”. Describe only what
  the label leaves open. Delete “Download WebP” from the tooltip when the button already says it. A disabled action
  needs the reason or the present state.
- **Menus and dialogs.** Give the purpose or key status first. “Choose the kit both teams use.” State the cost, limit,
  or affected people before the decision. “You need 3 more players” tells a host how far short they are.
- **Feedback.** Report what changed only when confirmation helps. An empty state names what is missing and how to start.
  An announcement says what happened and how to participate. Omit a second sentence added for rhythm.
- **Warnings and confirmations.** Say when the consequence occurs, what will be lost, who is affected, and whether
  recovery is possible. Replace “Are you sure?” with “Deleting NoDebuff also removes its saved loadouts for everyone.”
  Label the action “Delete kit”.
- **Commands and CLI output.** A description may use third person (“Opens the kit editor.”). Keep syntax in usage help.
  Give one example for unfamiliar input. Report the actual outcome, including partial completion. Keep machine output
  parseable.

In a user guide, “Configure your export preferences” leaves the choice unresolved. “Choose PNG to keep the background
transparent” connects an exact option to the intended result. Put a local limit beside its control and a shared limit
in one compatibility notice.

## Engineering prose

- **README.** Replace “Welcome to the project” with the purpose and the shortest usable starting point.
  “Compare two CSV files by account ID. With Python 3.12 installed, run `python compare.py old.csv new.csv`.”
  A contributor also needs to know where changes belong. “Edit the schema and regenerate the client” prevents an
  edit that regeneration would discard.
- **Architecture.** “The service handles failures gracefully” hides the contract. “If validation fails, the worker
  keeps serving the last valid revision” identifies the owner and the state other components can rely on.
- **Runbook.** “Restart as needed” leaves the operator to guess. “Drain the queue before restarting the worker.
  Resume intake when the health check passes” gives both a precondition and a signal to proceed. Include recovery
  instructions where the procedure can fail.

A comment earns its place when someone could understand the code and still make the wrong change. Delete
`// Increment the counter by one.` above `count++;`. If publication order matters, explain the race instead.
“Subscribers can read the sequence number during publication. Reserving it afterwards lets two callbacks claim
the same number.”

- Document the dependency behaviour or version that requires a workaround and the condition for removing it. Explain
  which operations can race, who owns a resource, or why a lock must be released before a callback. Record the cost of a
  deliberate trade-off. Name the threat or workload behind a security or performance decision. Avoid unsupported claims
  of safety, speed, robustness, or complete coverage.
- Remove decorative headings, syntax narration, paraphrased identifiers, and accounts of the editing process. Correct
  stale explanations with the code. Distinguish hypotheses from established causes. Keep long explanations when
  shortening them would hide a failure mode.
- Documentation comments describe the caller's contract, including units, side effects, ownership, ordering, and
  failures where relevant. Configuration comments explain consequences and interactions. “Zero disables retries”
  resolves a real ambiguity. “Sets the retry count” usually repeats the key.
- Test descriptions name the condition and observable result. Prefer “keeps the last valid configuration when reload
  fails” to “tests reload”. Assertion messages identify the violated expectation and useful context. Leave expected and
  actual values to the framework when it already prints them.
- Commits describe the actual change. Pull requests explain its reason, risks, and verification without repeating the
  diff. Preserve accurate operational history.

## Errors and diagnostics

“Something went wrong” gives a caller no way to recover. Choose the detail each reader can use.

| Reader or consumer | What belongs there |
| --- | --- |
| User or API caller | State the failed action and a safe next step. “The file exceeds 10 MB. Choose a smaller file.” |
| Operator | “Reload failed. Revision 18 remains active.” Give the known outcome so operators can assess the impact. |
| Developer | Identify the broken contract. “Expected a positive retry interval” gives the valid range. |
| Software | Keep codes, types, fields, and statuses stable. Never require clients to parse a sentence. |

A diagnostic log saying “An error occurred” cannot identify the operation. Use “Revision validation failed” with
the failed rule, resource ID, revision, cause, and correlation ID in structured fields. Preserve the original cause
and stack when translating exceptions. Include safe observed values. Never log secrets. Redact sensitive values,
including those embedded in nested causes. Keep internal names and traces out of public responses.

Never blame the reader, pad an error with apologies, or invent a cause. Recommend retrying only when it can help and is
safe. If there is no useful next step, stop after the fact.

## Natural writing

Reject stock expressions and predictable rhetorical structures even when the grammar is sound. “Ready to get started?”
delays an ordinary instruction. “Browse, compare, and enjoy cosmetics” pads one action into three. “Saves the revision,
giving you full control” ends with an unsupported promise. Keep “Browse cosmetics” and “Saves the revision” only
where the controls leave those facts open.

Read adjacent passages for repeated openings, staged questions, manufactured contrasts, symmetrical fragments, and
conclusions added for rhythm. Cut unnecessary self-reference, performative claims of transparency, and narration of the
development
process. Changing synonyms leaves an empty pattern intact. Keep parallel wording for equivalent choices. Judge words
by meaning. “Release the lock” and “Enable alerts” name real operations.

### Personality and humour

Preserve established jokes and oddities. Informal announcements, organisation profiles, repository descriptions,
Easter eggs, and entertainment features can depart from ordinary grammar or relevance when the departure is the joke.
Harmless original humour needs no separate approval. Never explain a joke in the copy or use humour to rescue weak
prose.

“Making containers behave. Mostly.” manufactures deadpan timing with a detachable punchline. Stock jokes about
caffeine, YAML, or emotional damage, forced slang, and deliberate typos rarely supply a premise. Cut them.
“Discord most commonly means a lack of agreement or harmony. However, Vonbot is highly harmonious.” works in an
informal bot profile because the wordplay belongs to that name. Repeating the device across profiles would spoil it.

Keep instructions unambiguous and facts accurate. Treat security, destructive actions, payments, account problems,
and serious failures with care. Keep technical documentation and operational history useful.

## Voice and usage

- Lead with the task, fact, or consequence. Prefer active voice. A passive result such as “Your request was declined”
  works when the actor is unknown or irrelevant. Name the actor when responsibility matters.
- Use familiar, specific verbs. “Remove”, “join”, and “show” usually say more than “manage”, “facilitate”, or “enable”.
  Keep “Enable alerts” when it names a switch. Use contractions where they sound natural. Full forms can suit restrained
  system messages. Keep the tone consistent within a screen.
- Search for the established term. A file stays a file throughout the workflow. Match the exact label, setting, or
  command readers must find. Use sentence case for ordinary headings, labels, and statuses. Preserve proper names and
  acronyms such as Minecraft, PDF, and JSON in generated text too. Supply an inline label when grammar differs. Never
  lowercase a whole display name to fit a sentence.
- Use Australian English for English prose, including colour, behaviour, organise, optimise, and favourite. Keep
  conventional technical spellings from [Code Style](code-style.md#australian-english), exact quotations, and external
  names. Respect the target language in translations.
- Use the Oxford comma. Avoid em dashes. Split thoughts instead of joining them with semicolons or ellipses. Omit
  decorative punctuation. Follow the component's rules for fragments and full stops, [Docs Workflow](docs-workflow.md)
  for guide titles, and [Commit Messages](commit-messages.md) for lowercase commits.
- Write human dates as 30 Nov 2026 or 30 November 2026. Use 30/11/2026 only in tight spaces. Set the pattern and locale
  explicitly, including in templates and notifications. Keep machine timestamps, ISO log fields, filenames, storage
  formats, and parsed command or API inputs intact.

## Automated checks

Use syntax-aware extraction or known prose fields. Separate examples, quotations, code, and machine values from
authored copy. Scope product rules to their audience. Test legitimate uses alongside violations. Explain narrow
exceptions, fix genuine defects, and review ambiguous findings in context.

For an optional check of generated HTML, run `python +docs.shared/check-copy page.html` with Python 3.11 or later.
Supply one or more UTF-8 files. It reports repeated plain-text headings and introductions, and redundant button
titles. Findings are advisory. Nested labels are skipped. It cannot see layout, infer intent, verify a claim, or
recognise a paraphrase.

See [Editorial Research](editorial-research.md) for the evidence and worked readings behind these decisions.
