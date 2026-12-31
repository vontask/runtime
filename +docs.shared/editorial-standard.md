# Editorial Standard

Every sentence must earn its place. A polished passage fails if the reader learns nothing useful from it.

Apply this standard whenever you write, generate, change, or review human-readable text in any language. That includes
internal prose and messages inside machine responses. Follow local presentation rules, code style, and design patterns.
Technical conventions govern identifiers, source syntax, protocol values, and machine formats.

## Annotated Contents

- [Editorial review](#editorial-review) - **Mandatory:** Review meaning in context and report cuts and sources.
- [Information and evidence](#information-and-evidence) - **Mandatory:** Cut repetition and verify claims.
- [Websites and releases](#websites-and-releases) - **Mandatory:** Separate positioning from news.
- [Interfaces and instructions](#interfaces-and-instructions) - **Mandatory:** Put consequences before decisions.
- [Engineering prose](#engineering-prose) - **Mandatory:** Explain contracts and failure modes.
- [Errors and diagnostics](#errors-and-diagnostics) - **Mandatory:** Give each audience safe, useful information.
- [Generated cadence](#generated-cadence) - **Mandatory:** Recognise empty patterns and repair the underlying idea.
- [Personality and humour](#personality-and-humour) - **Mandatory:** Preserve original jokes and cut formula comedy.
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
4. **Delivery.** Read the result aloud. Will this sound natural and make sense on first reading? Fix awkward rhythm,
   then inspect the final wording in context. Passing lint never completes this review.

For substantial prose work, the handback must say in one or two lines what you deleted and which claims you checked
against which sources. If nothing warranted deletion or a claim remains unverified, say so plainly.

Apply these rules to new and changed work, leaving good copy alone. Preserve meaning, placeholders, tags, colours,
configuration keys, and
required line order during rewrites and formatting changes. Update related references when a name changes.

## Information and evidence

Start with what the reader came to find out. Drop introductions that announce the subject, transitions that merely
mark progress, and conclusions that repeat the last paragraph. Keep a summary that lets someone decide whether to
read on. Repeat a warning at the point of risk if the reader could arrive there directly.

### What earns space

Read properties, labels, actions, and descriptions together. Keep accessible names even when they match visible text.
The examples in this guide assume verified facts. Check them against the product before reusing any wording.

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

The JPEG example suits someone choosing an export format. An implementer may need the precise representation of
an alpha channel. Keep SHA-256, EXIF, OKLCH, and UUID v4 where the distinction matters, and explain unfamiliar terms
through their use. “Compare the file's checksum with the published value to check that your download arrived intact.”
Never sacrifice accuracy, causality, or a useful exception for brevity.

Name the affected feature, platform, format, and version when known. “Tested on 1.21.4” establishes no minimum
version. Avoid repeated privacy assurances and blanket quality claims.
Verify storage, transmission, retention, and processing location separately. Local processing alone cannot
establish that nothing leaves a device. Preserving transparency says nothing about retaining every pixel. List only
working features and label plans explicitly. Never invent
measurements, guarantees, endorsements, ratings, or usage figures.

## Websites and releases

A visitor deciding whether to stay needs to recognise the work and who it serves. Try another organisation's name
in the headline. If it fits almost anywhere, find a distinguishing fact or let the product lead. Give supporting
copy a different job, such as naming a constraint or showing a representative result. Never fill space for visual
balance, search rankings, or a word count. Hide empty sections instead of inventing FAQs or benefits. Keep metadata and
structured descriptions accurate when read apart from the page.

### Editing a homepage

Under the Vontask name, “Vontask makes software.” tells a visitor little. Expanding it can make the problem worse.

> Vontask is a software organisation. Runtime is its first public product, and it's being built in the open.

- **“Vontask is a software organisation.”** The category may help in a directory. Here the product entry already
  establishes it, while a visitor still has no idea what the software does.
- **“Runtime is its first public product”** identifies Runtime, but the order of publication matters to the team
  more than to someone deciding whether to use it. Keep the name where the visitor can follow it.
- **“and it's being built in the open.”** A reader cannot tell whether they can inspect the code, reuse it, or
  contribute. Each requires different evidence.

Start with the visitor's question. If the product entry already says who Runtime serves and where it runs, delete the
introductory paragraph. Otherwise, put the missing distinction beside the product name. A standalone listing might
say “Vontask develops Runtime, a deployment platform for teams running their own infrastructure.” Check availability
before promising an action. If readers need to inspect the code, link to the repository. For reuse, give the licence.
For contributions, point to the contribution guide if one exists.

### Positioning and news

Claims of simplicity, openness, innovation, quality, or productivity need evidence a reader can assess. Keep temporary
announcements separate from permanent positioning, and distinguish roadmap proposals from delivered features.

- **Changelog.** “Improved import reliability” conceals the affected case. “Fixed an import failure when a CSV
  header contained a comma” tells someone whether to try their file again.
- **Announcement.** “We're excited to share our progress” reports the team's feelings. “The preview closes on
  30 November 2026. Export your projects before then” gives participants a deadline and an action.

## Interfaces and instructions

Address the reader as “you” and use “players” for other people or a general rule. Give instructions in the imperative.
Someone choosing a kit mid-fight needs to understand the choice in one reading, while a migration procedure may need
several paragraphs. Keep task descriptions, steps, advice, compatibility limits, and warnings distinct, and apply
local length and punctuation limits to their own components.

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
  Explain boundaries, constraints, and the alternatives that matter to a maintainer.
- **Runbook.** “Restart as needed” leaves the operator to guess. “Drain the queue before restarting the worker.
  Resume intake when the health check passes” gives both a precondition and a signal to proceed. Include recovery
  instructions where the procedure can fail.

Keep exact commands and the implementation detail people need to act. A comment earns its place when someone could
understand the code and still make the wrong change. There is no quota.

| Reject | Prefer when the constraint is real |
| --- | --- |
| `// Increment the counter by one.` above `count++;` | `// Reserve the next sequence number before publishing.` |
| `// This ensures that the application can seamlessly recover from any unexpected issues that may arise.` | `// Resume interrupted promotions before starting the application.` |
| `// We need to check whether the instance is currently active.` | `// Stopped instances may retain an active deployment.` |

Delete the counter comment if the increment needs no explanation. When publication order matters, explain the race.
“Subscribers can read the sequence number during publication. Reserving it afterwards lets two callbacks claim the same
number.”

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

A diagnostic log saying “An error occurred” cannot identify the operation. Prefer structured fields to long interpolated
sentences.
Use “Revision validation failed” with the failed rule, resource ID, revision, cause, and correlation ID in structured
fields. Preserve the original cause
and stack when translating exceptions. Include safe observed values. Never log secrets. Redact sensitive values,
including those embedded in nested causes. Keep internal names and traces out of public responses.

Never blame the reader, pad an error with apologies, or invent a cause. Recommend retrying only when it can help and is
safe. If there is no useful next step, stop after the fact.

## Generated cadence

Reject formulaic phrasing in comments as well as public copy, even when the facts are correct. Look for what the
pattern conceals. Sometimes the edit is a more precise sentence. Often the reader already has the answer.

| Pattern | Reject | Edit | Why it fails |
| --- | --- | --- | --- |
| Staged opening | Looking for a fight? Pick a kit to get started. | Choose a kit to queue for. | A staged question delays the choice. |
| Personification | Your options follow you to every server. | These settings apply on every server. | The metaphor suggests movement instead of shared scope. |
| Vague container | Everything about your party in one place. | Your party's members, settings, and games. | The reader cannot tell what the page contains. |
| Abstract behaviour | Adjust how your event behaves. | Change the event's rules. | The object of the change is missing. |
| Indirect question | Who can see your profile, and how. | Choose who can see your profile. | A question fragment leaves the action unclear. |
| Forced triad | Browse, compare, and enjoy cosmetics. | Browse cosmetics. | Two extra verbs inflate a single action. |
| Manufactured contrast | Not just a kit, but your kit. | Delete. | The contrast implies a distinction it never supplies. |
| Generic reassurance | You can always change this later. | Delete unless reversibility matters. | The reader needs to know which changes are reversible and until when. |
| Empty closer | Saves the revision, giving you full control. | Saves the revision. | The promise adds nothing to the result. |
| Announcing existence | Atlas is a software product. | Delete beside the product description. | A category alone gives no reason to investigate. |
| Performative openness | Built in the open. | Read the source. | The slogan leaves the terms of access unclear. |
| Narrated development history | We started by building the importer. | Import CSV files. | The order of development obscures what is available. |
| Negation as definition | Atlas isn't a spreadsheet. | Atlas compares CSV files by account ID. | Ruling out one category leaves the purpose unknown. |
| Interchangeable claim | Simpler deployments for everyone. | Deploy applications to servers you already run. | Any competitor could make the promise. |
| Staccato over-compression | The upload stops. The file stays. You can resume. | If the upload stops, you can resume it from the last saved chunk. | Equal beats flatten the condition and omit the recovery point. |

In the upload example, the conditional connects the interruption to the remedy. Verify the recovery point first.
Equivalent choices benefit from parallel labels, but if six unrelated descriptions begin with “View”, find the
specific actions or cut the redundant lines. Rotating synonyms leaves the pattern intact.

Cut “Here you can”, “Whether you're”, “Please note”, and “The result?” when they stage an ordinary fact. Watch for
symmetrical pairs, unnecessary “which” clauses, and participial endings such as “highlighting the importance of”.
Cut false urgency, slogans, inflated milestones, needless self-reference, and commentary on the development process.
Forced slang, deliberate typos, and extra exclamation marks cannot supply personality.

Question vague praise such as “robust”, “seamless”, “powerful”, or “effortless”, and cut “just”, “simply”, “quickly”,
“currently”, or “successfully”
when they add nothing. If “leverage”, “delve”, “empower”, or “elevate” hides the action, name it. Judge meaning in
context. Unlocking a slot and releasing a lock are real operations.

## Personality and humour

Preserve established jokes and unusual wording. Repository descriptions, organisation profiles, informal announcements,
Easter eggs, and entertainment features can depart from ordinary grammar, tone, and even relevance when the departure is
the joke. Humour is optional, and a harmless original joke needs no separate approval.

Keep instructions unambiguous and facts accurate. Treat security, destructive actions, payments, account problems,
serious failures, and other consequential interactions seriously. Keep technical documentation and operational history
useful. Never explain a joke or use one to rescue weak copy.

### Deliberate absurdity

These descriptions illustrate the range. Preserve their individuality rather than treating them as templates.

> Are you running out of time, or is time running out of you? These philosophical thoughts are all very runtimonious, sir.

> A few tools and stuff, type shi

> By humans (and AI), not spiders.

> Discord most commonly means a lack of agreement or harmony. However, Vonbot is highly harmonious.

> There's nothing like the lightheartedness of the windward sunroof, nor is there anything like the darkness of the brazen shrine. But yet, through the adversities and extremities of nature, life, and death, we divide, conquer, and use Vontask's software because it's super cool.

The Vonbot line works because the wordplay belongs to its name. Understatement, unlikely analogies, invented words, and
disproportionate formality can work. Repeating philosophical rambles or unrelated references turns them into another
formula.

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

Drop duct tape, prayers, sheer determination, coffee dependency, and stock contrasts about therapy or emotional damage.
Avoid giving components criminal tendencies or emotional problems. Skip mock drama about production, technical debt,
YAML, Docker, or JavaScript. Remove “(yes, really)”, “(we don't talk about that)”, forced memes, and boasts about being
clever or chaotic.

Could hundreds of unrelated repositories use the line unchanged? Does it rely on a familiar assistant rhythm? Is it
trying conspicuously hard to be witty? Is there an original premise beneath the delivery? Would deletion improve it? Cut
generic or forced humour. Plain writing is enough.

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
titles. The checker skips nested labels and reports findings for review because it cannot see layout, infer intent,
verify a claim, or recognise a paraphrase.

See [Editorial Research](editorial-research.md) for the evidence and worked readings behind these decisions.
