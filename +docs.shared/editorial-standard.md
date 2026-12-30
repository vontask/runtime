# Editorial Standard

**Write like a competent person telling someone something useful, then stop.**

Apply this guide to every piece of human-readable prose you write, generate, change, or review in any repository or language. Staff, operators, and future maintainers deserve the same care as customers. Follow code style, design patterns, and local presentation rules alongside it. Technical conventions govern identifiers, source syntax, protocol values, and machine formats. The message inside a JSON response still counts as prose.

## Annotated Contents

- [Voice and usage](#voice-and-usage) - **Mandatory:** Choose words, grammar, and dates for the reader.
- [What earns space](#what-earns-space) - **Mandatory:** Cut repetition and substantiate claims.
- [Interfaces and instructions](#interfaces-and-instructions) - **Mandatory:** Match each component to a decision.
- [Engineering prose](#engineering-prose) - **Mandatory:** Explain constraints and contracts where they matter.
- [Errors and diagnostics](#errors-and-diagnostics) - **Mandatory:** Preserve causes and respect audience boundaries.
- [Generated cadence](#generated-cadence) - **Mandatory:** Remove stock phrasing, including in technical prose.
- [Personality and humour](#personality-and-humour) - **Mandatory:** Protect deliberate oddities and reject formula comedy.
- [Editing and review](#editing-and-review) - **Mandatory:** Preserve meaning and check the complete result.
- [Further reading](#further-reading) - **Reference:** Sources for task-led writing and tone.

## Voice and usage

- Lead with the task, fact, or consequence. Prefer active voice. A passive result such as “Your request was declined” works when the actor is unknown or irrelevant. Name the actor when responsibility matters.
- Use familiar, specific verbs. “Remove”, “join”, and “show” usually say more than “manage”, “facilitate”, or “enable”. Keep “Enable alerts” when it names a switch. Use contractions where they sound natural. Full forms can suit restrained system messages. Keep the tone consistent within a screen.
- Search for the established term. A file stays a file throughout the workflow. Match the exact label, setting, or command readers must find. Use sentence case for ordinary headings, labels, and statuses. Preserve proper names and acronyms such as Minecraft, PDF, and JSON in generated text too. Supply an inline label when grammar differs. Never lowercase a whole display name to fit a sentence.
- Use Australian English for English prose, including colour, behaviour, organise, optimise, and favourite. Keep conventional technical spellings from [Code Style](code-style.md#australian-english), exact quotations, and external names. Respect the target language in translations.
- Use the Oxford comma. Avoid em dashes. Split thoughts instead of joining them with semicolons or ellipses. Omit decorative punctuation. Follow the component's rules for fragments and full stops, [Docs Workflow](docs-workflow.md) for guide titles, and [Commit Messages](commit-messages.md) for lowercase commits.
- Write human dates as 30 Nov 2026 or 30 November 2026. Use 30/11/2026 only in tight spaces. Set the pattern and locale explicitly, including in templates and notifications. Keep machine timestamps, ISO log fields, filenames, storage formats, and parsed command or API inputs intact.

## What earns space

Delete before rewriting. If readers lose nothing, remove the sentence. Read headings, properties, actions, body text, and metadata together. State each fact once where it changes a decision. Keep independently useful summaries and accessible names. Never rely on someone having read a different page to understand a risk.

| Reject | Prefer |
| --- | --- |
| This tool allows you to convert your PNG images into the JPG format. | Convert PNG images to JPG. |
| The preview and file size update before you download. | Delete when both are visible. |
| Temperature conversion uses the correct offsets. | Delete. Correct operation is expected. |
| An invalid pattern shows an error. | Delete. Explain the invalid part when it occurs. |
| Resizing still resamples the pixels. | Enlarging an image can make it look blurry. |
| JPEG has no alpha channel. | JPEG doesn't support transparency. |
| Higher values keep more detail and lower values make smaller files. | Lower the quality to reduce file size. |
| Text and sharp edges need a different format. | Use PNG for screenshots and graphics with sharp edges. |
| Some tags need a recent client. | Shadow colour requires Minecraft 1.21.4 or newer. |
| Check important glyphs in the target client. | Symbol availability depends on the Minecraft font and resource pack. |

Use technical terms when they help the reader choose or act. Keep SHA-256, EXIF, OKLCH, and UUID v4 where precision matters. Explain unfamiliar terms with their use. “A checksum is a fingerprint of a file. Compare it with the published value to check that your download arrived intact.”

Distinguish a tested version from a minimum requirement. Name the affected feature, platform, format, and version when known. Never invent a cut-off. Put a local limit beside its control and a shared limit in one compatibility notice.

List working features only. Identify plans as plans. Never invent usage figures, ratings, endorsements, measurements, or guarantees. State what the evidence covers. Preserving transparency says nothing about retaining every pixel. Describe storage, transmission, retention, and processing location when relevant and verified. Local processing alone cannot establish that nothing leaves a device. Avoid repeated privacy assurances and blanket quality claims.

## Interfaces and instructions

Address the reader as “you”. Use “players” for other people or a general rule. Give instructions in the imperative. Someone choosing a kit mid-fight needs to understand the choice in one reading. A migration procedure may need several paragraphs. Apply local length and punctuation limits to their own components.

- **Names and actions.** Name the object or lead with the action. Prefer “Download WebP” to “Submit”. Describe only what the label leaves open. Omit a tooltip that repeats the button. A disabled action needs the reason or the present state.
- **Pages and metadata.** Describe the actual task. Keep the introduction, steps, advice, compatibility limits, and warnings separate. Let empty optional fields hide their sections. Never manufacture FAQs, benefit lists, or paragraphs for search rankings, visual balance, or word counts. Structured descriptions must agree with the page.
- **Menus and dialogs.** Give the purpose or key status first. “Choose the kit both teams use.” State the cost, limit, or affected people before the decision. “You need 3 more players” tells a host how far short they are.
- **Feedback.** Report what changed only when confirmation helps. An empty state names what is missing and how to start. An announcement says what happened and how to participate. Omit a second sentence added for rhythm.
- **Warnings and confirmations.** Say when the consequence occurs, what will be lost, who is affected, and whether recovery is possible. Replace “Are you sure?” with “Deleting NoDebuff also removes its saved loadouts for everyone.” Label the action “Delete kit”.
- **Commands and CLI output.** A description may use third person (“Opens the kit editor.”). Keep syntax in usage help. Give one example for unfamiliar input. Report the actual outcome, including partial completion. Keep machine output parseable.

## Engineering prose

A comment earns its place when a reader could understand the code and still make the wrong change. Explain the decision, invariant, or failure that rules out the obvious alternative. If a name and the surrounding code already say it, omit the comment. No quota applies.

| Reject | Prefer when the constraint is real |
| --- | --- |
| `// Increment the counter by one.` above `count++;` | `// Reserve the next sequence number before publishing.` |
| `// This ensures that the application can seamlessly recover from any unexpected issues that may arise.` | `// Resume interrupted promotions before starting the application.` |
| `// We need to check whether the instance is currently active.` | `// Stopped instances may retain an active deployment.` |

Keep the first comment only if publication order matters and the reason is otherwise obscure. Where necessary, go further. “Subscribers can read the sequence number during publication. Reserving it afterwards lets two callbacks claim the same number.”

- Document the dependency behaviour or version that requires a workaround and the condition for removing it. Explain which operations can race, who owns a resource, or why a lock must be released before a callback. Record the cost of a deliberate trade-off. Name the threat or workload behind a security or performance decision. Avoid unsupported claims of safety, speed, robustness, or complete coverage.
- Remove decorative headings, syntax narration, paraphrased identifiers, and accounts of the editing process. Correct stale explanations with the code. Distinguish hypotheses from established causes. Keep long explanations when shortening them would hide a failure mode.
- Documentation comments describe the caller's contract, including units, side effects, ownership, ordering, and failures where relevant. Configuration comments explain consequences and interactions. “Zero disables retries” resolves a real ambiguity. “Sets the retry count” usually repeats the key.
- Test descriptions name the condition and observable result. Prefer “keeps the last valid configuration when reload fails” to “tests reload”. Assertion messages identify the violated expectation and useful context. Leave expected and actual values to the framework when it already prints them.
- READMEs explain purpose and prerequisites. Architecture guides explain boundaries, alternatives that matter, and constraints. Operational procedures give preconditions, effects, recovery, and signs of success. Keep exact commands and necessary implementation detail for the people who act on them.
- Separate proposals in roadmaps from delivered behaviour in changelogs. Commits describe the actual change. Pull requests explain its reason, risks, and verification without repeating the diff. Preserve accurate operational history.

## Errors and diagnostics

One failure can have several readers. Give each the information they can use.

| Reader or consumer | What belongs there |
| --- | --- |
| User or API caller | State the failed action and a safe next step. “The file exceeds 10 MB. Choose a smaller file.” |
| Operator | Name the event and consequence. “Configuration reconciliation failed.” Record the resource ID, revision, cause, and correlation ID in structured fields. Say whether the previous revision remains active when known. |
| Developer | Identify the broken contract, such as “Expected a positive retry interval”. Preserve the original cause and stack when translating an exception. Include safe observed values. |
| Software | Keep stable error codes, field names, types, and status values separate from prose. Never require clients to parse the sentence. |

Reject “Something went wrong while attempting to seamlessly synchronise the configuration.” Keep technical detail in diagnostics. Avoid long interpolated sentences when fields are available. Never log secrets. Redact sensitive values, including those embedded in nested causes. Keep internal names and traces out of public responses.

Never blame the reader, pad an error with apologies, or invent a cause. Recommend retrying only when it can help and is safe. If there is no useful next step, stop after the fact.

## Generated cadence

Treat recognisable generated phrasing as a defect even when the facts are correct. Apply the same test to a code comment as to a landing page.

| Pattern | Reject | Edit |
| --- | --- | --- |
| Staged opening | Looking for a fight? Pick a kit to get started. | Choose a kit to queue for. |
| Personification | Your options follow you to every server. | These settings apply on every server. |
| Vague container | Everything about your party in one place. | Your party's members, settings, and games. |
| Abstract behaviour | Adjust how your event behaves. | Change the event's rules. |
| Indirect question | Who can see your profile, and how. | Choose who can see your profile. |
| Forced triad | Browse, compare, and enjoy cosmetics. | Browse cosmetics. |
| Manufactured contrast | Not just a kit, but your kit. | Delete. |
| Generic reassurance | You can always change this later. | Delete unless reversibility matters. |
| Empty closer | Saves the revision, giving you full control. | Saves the revision. |

Cut “Here you can”, “Whether you're”, “Please note”, and “The result?” when they stage an ordinary fact. Watch for symmetrical sentence pairs, repeated conclusions, unnecessary “which” clauses, and participial endings such as “highlighting the importance of”. Remove false urgency, slogans, inflated milestones, forced slang, deliberate typos, and exclamation marks added for personality.

Challenge “seamless”, “robust”, “effortless”, “powerful”, “leverage”, “delve”, “empower”, and “elevate”. Cut “just”, “simply”, “quickly”, “currently”, and “successfully” when they add nothing. Judge meaning. Unlocking a locked slot and releasing a lock are real operations. Read adjacent descriptions together. If six begin with “View”, find the specific action or delete redundant lines. Rotating synonyms only hides the repetition.

## Personality and humour

Preserve established jokes and unusual wording. Repository descriptions, organisation profiles, informal announcements, Easter eggs, and entertainment features can depart from ordinary grammar, tone, and even relevance when the departure is the joke. Use judgement. A harmless original joke needs no separate approval. Humour is always optional.

Keep instructions unambiguous and facts accurate. Treat security, destructive actions, payments, account problems, serious failures, and other consequential interactions seriously. Keep technical documentation and operational history useful. Never explain a joke or use one to rescue weak copy.

### Deliberate absurdity

These descriptions illustrate the range. They are not templates.

> Are you running out of time, or is time running out of you? These philosophical thoughts are all very runtimonious, sir.

> A few tools and stuff, type shi

> By humans (and AI), not spiders.

> Discord most commonly means a lack of agreement or harmony. However, Vonbot is highly harmonious.

> There's nothing like the lightheartedness of the windward sunroof, nor is there anything like the darkness of the brazen shrine. But yet, through the adversities and extremities of nature, life, and death, we divide, conquer, and use Vontask's software because it's super cool.

Wordplay, understatement, unlikely analogies, invented words, and disproportionate formality can work. Repeating philosophical rambles or unrelated references turns them into another formula.

### Reject formulaic AI humour

Reject the pattern, including paraphrases.

| Reject | Reason |
| --- | --- |
| Deployment automation, because apparently sleep is optional. | Predictable sarcastic tail. |
| Held together by YAML, caffeine and questionable decisions. | Stock developer stereotype and forced triad. |
| Making containers behave. Mostly. | Clipped fragments manufacture timing. |
| Your infrastructure called. It wants its sanity back. | Personification supplies the entire premise. |
| We automate deployments so you don't have to question your life choices. | Routine work dressed up as existential dread. |
| Docker, but with fewer emotional breakdowns. | Interchangeable emotional punchline. |
| The code works. Don't ask why. | Recycled programmer joke. |
| Because manually deploying things is apparently a personality disorder. | Forced sarcasm. |
| Production-ready-ish. What could possibly go wrong? | Generic irony obscures release status. |

Drop duct tape, prayers, sheer determination, coffee dependency, and stock contrasts about therapy or emotional damage. Avoid giving components criminal tendencies or emotional problems. Skip mock drama about production, technical debt, YAML, Docker, or JavaScript. Remove “(yes, really)”, “(we don't talk about that)”, forced memes, and boasts about being clever or chaotic.

Could hundreds of unrelated repositories use the line unchanged? Does it rely on a familiar assistant rhythm? Is it trying conspicuously hard to be witty? Is there an original premise beneath the delivery? Would deletion improve it? Cut generic or forced humour. Plain writing is enough.

## Editing and review

Apply these rules forward. Leave good copy alone. Read each changed passage aloud in context. Could the intended reader understand it on first reading? What would deletion cost? Could the line describe any product? Check the facts, terminology, and consequences in every state. Update related references when a name changes.

Preserve meaning, placeholders, tags, colours, configuration keys, and required line order. A formatting migration still has to meet the wording rules and vice versa. Inspect each replacement in place.

Use syntax-aware extraction or known prose fields. Separate quoted external text, code spans, examples, and machine values. Apply product vocabulary only in its intended context. Keep exceptions narrow and explain why they apply. Fix genuine violations. Flag ambiguous wording for human review. Passing lint cannot establish good writing.

## Further reading

See [Microsoft on voice](https://learn.microsoft.com/en-us/style-guide/brand-voice-above-all-simple-human),
[Microsoft's editing tips](https://learn.microsoft.com/en-us/style-guide/top-10-tips-style-voice),
[Google on developer documentation](https://developers.google.com/style/tone),
[Google on conversation design](https://developers.google.com/assistant/conversation-design/welcome), and
[GOV.UK on content design](https://www.gov.uk/guidance/content-design).
