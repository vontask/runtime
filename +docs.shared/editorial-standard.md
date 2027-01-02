# Editorial Standard

An engineer reading about a failed deployment will probably want to know which version is running. A colleague
investigating the same incident tomorrow may need to understand why the previous version was restored. Both deserve
a clear explanation, even if one fits in a notification and the other takes a page of the operations manual.

This standard applies whenever you write, generate, change, or review human-readable text in any language, including
internal prose and messages embedded in machine responses. Local presentation rules still apply. Identifiers,
source syntax, protocol values, and machine formats follow the relevant code and design conventions.

## Annotated Contents

- [Writing for colleagues](#writing-for-colleagues) - **Mandatory:** Choose familiar terms, introduce new ones, and vary voice in context.
- [Connections and rhythm](#connections-and-rhythm) - **Mandatory:** Make the reasoning clear, and avoid habitual constructions and figurative verbs.
- [Websites and releases](#websites-and-releases) - **Mandatory:** Distinguish product decisions from implementation.
- [Evidence](#evidence) - **Mandatory:** Establish the scope and limits of each claim.
- [Interfaces and instructions](#interfaces-and-instructions) - **Mandatory:** Preserve accessibility and explain risk.
- [Engineering prose](#engineering-prose) - **Mandatory:** Document the contracts that readers rely on.
- [Errors and diagnostics](#errors-and-diagnostics) - **Mandatory:** Report failures safely to each audience.
- [Personality and humour](#personality-and-humour) - **Mandatory:** Preserve original humour and recognise stock jokes.
- [Usage](#usage) - **Mandatory:** Follow Australian conventions and the vocabulary of the product.
- [Editorial review](#editorial-review) - **Mandatory:** Read the whole piece aloud and report edits and evidence.
- [Automated checks](#automated-checks) - **Mandatory:** Limit automated findings to observable patterns.

## Writing for colleagues

Write in the professional register you would use with a colleague who works in the field but has never read this
product’s source code. Such a reader knows what a container, a port, and a DNS record are. They cannot be expected
to know what the product calls a scope, or which of two settings takes precedence.

### Technical accessibility

Use the established term wherever it describes the thing accurately. If a product’s “workload descriptor” is a
configuration file, call it one. A specialised term earns its place by adding precision or by naming a concept
that has no familiar equivalent, as atomic publication and configuration inheritance do. Names taken from packages,
database tables, and protocol messages rarely qualify, however natural they seem to the people who wrote them.

Explain a product-specific concept where the reader first needs it, beginning with what it is or does for them.
Consider other common readings. Someone encountering “Runtime agents” for the first time could reasonably expect
AI agents, and the product name alone tells them nothing about the background service that installs releases on a
managed host. Once established, use the term consistently. Rotating through synonyms suggests differences that do
not exist.

> **Unexplained:** Edits to the base scope propagate on the next reconcile.
>
> **Explained:** Changes to the shared configuration reach every server in the group the next time each one is deployed.
>
> **Patronising:** Think of shared configuration as a recipe that all your servers cook from.

The second version keeps the technical content and states a consequence the reader can act on. Simplifying further
would remove information. Leave general technical knowledge unexplained and omit analogies that are vaguer than the
thing itself. In an interface, where there may be no room to define a term, the label has to be understood by someone
who arrived through a link or a search. Choose a more familiar label before adding a tooltip to rescue an obscure one.

### What the sentence is about

In formal technical prose, prefer the passive when the subject of interest is a capability, operation, resource,
constraint, or result. “Drafts are published atomically” keeps the guarantee in view. Naming the component that
publishes them adds little unless its identity affects the reader’s decision.

Use the active voice where it reads more naturally or makes the point more effectively. “Runtime supports Docker”
answers a compatibility question directly. Where responsibility matters, say who can act and under what conditions.
Keep instructions in the imperative. Never convert sentences mechanically in either direction.

Check that the subject can perform the action attributed to it. “Each file lists its sources” suggests that
provenance is embedded in the file. If the sources are displayed alongside the contents in the dashboard, say so.
Someone downloading a copy may need to know whether that information goes with it.

## Connections and rhythm

> The upload stops. The file stays. You can resume.

How much of the file will have to be sent again? Where uploads are saved in chunks, the recovery point may be
what matters most. “If the upload is interrupted, you can resume from the last saved chunk.”
A succession of short statements can obscure the reasoning just as easily as a long sentence full of qualifications.

When clauses are repeatedly joined with “and”, look for a condition, qualification, or consequence that would
explain their relationship. In “Each release has a digest, and building it again gives the same one”, the inputs
are left unspecified. “Rebuilding for the same target from the same revision produces the same manifest digest”
states the condition. Splitting the original into two sentences would still leave the reader guessing.

Ordinary conjunctions work well for related observations. “One instance is ready, and the other two are still
starting” gives a coherent account of a rollout. Parallel labels likewise make equivalent options easy to compare.

### Cadence

A construction that is unremarkable once becomes conspicuous by the fourth use. The most common case in technical
writing is a run of sentences that each give a component a verb and an object.

> The server stores the configuration. The agent downloads it. The agent checks the signature. The dashboard shows
> the result.

Every statement is accurate, yet the passage reads as an API inventory, and its only connection is the order of the
sentences. Rewriting begins with the relationship between the facts.

> Configuration is stored on the server and downloaded by the agent, which checks the signature before applying
> anything. If the check fails, the dashboard shows the reason and the previous configuration stays in place.

Conditions, reasons, and exceptions produce varied sentences because they need different grammar. Let a sentence
open with the circumstance when that is what the reader must recognise, and leave a plain statement alone when it
is the clearest way to say something. Forced transitions, rhetorical questions, personification, and sentence-length
targets merely exchange one mechanical rhythm for another.

Look for repetition at the scale where a reader meets it. Five feature descriptions may each be sound and still share
one shape, such as a capability followed by “so you can” and a benefit. Explanations can fall into the same habit by
stating a rule, restating it with “this means”, and closing on what it avoids. Keep the version that carries
information and let the others take the form their content suggests.

### Figurative verbs and conversational phrasing

Generated technical prose returns to a small set of verbs. Configuration “lives in” a directory, a product “offers”
a feature, a tool “ships with” defaults, and a service “exposes” settings or “owns” a task. Used out of habit, they
lend objects a life or an intention and leave the actual relationship vague. State that relationship directly: what
a file contains, where a value is stored, what is included, or who is responsible.

> **Habitual:** Source modules and toolchain configuration all live here.
>
> **Direct:** This repository contains the source modules and toolchain configuration.

| Habitual | Possible edit |
| --- | --- |
| Configuration lives in `config/`. | Configuration files are stored in `config/`. |
| Runtime offers scheduled backups. | Backups can be scheduled for each instance. |
| The image ships with Java 25. | The image includes Java 25. |
| The settings page exposes the retention period. | The retention period can be changed in the settings. |
| The agent owns container restarts. | Containers are restarted by the agent. |

The same words are correct where they carry their established meaning. A container exposes a port, a process owns
a file lock, a company owns a trademark, an order ships on Monday, and a provider may offer a service under contract.
Keep the word when it is the accepted term or the most precise one. Otherwise, rebuild the sentence around the fact
it reports. Exchanging “lives in” for “resides in” or “offers” for “provides” throughout leaves the habit in place.

Conversational phrasing becomes forced when it imitates speech without adding information. Openings such as “Think
of it as” and “That’s where drafts come in”, and remarks such as “it just works” or “under the hood”, delay or replace
the explanation. “Under the hood, Runtime talks to Docker” can read “Runtime manages containers through the Docker
API”. An objective sentence can still be natural, so prefer ordinary words to stiff or bureaucratic ones.

### Time and availability

Documentation is assumed to describe the product as it is. “Runtime supports Docker today” says no more than “Runtime
supports Docker”, and the extra word raises a question about tomorrow. Omit the qualification unless the
timing itself matters to the reader.

Where it does matter, choose the expression from the facts. “Yet” fits only when the work is planned, because it
invites the reader to wait. “Currently” acknowledges that a limit may change without promising that it will. For a
deliberate or permanent boundary, state the boundary alone. “Today” suits events that belong to the day, as in
“Three backups failed today”.

| Habitual | Situation | Possible edit |
| --- | --- | --- |
| Importing from Helm is not supported today. | The importer is on the published roadmap. | Helm charts cannot be imported yet. |
| This is not possible today. | No decision has been made. | This is not currently possible. |
| There is no Windows agent today. | Windows is outside the project’s scope. | The agent runs on Linux only. |
| Today, each host runs one agent. | Nothing depends on the timing. | Each host runs one agent. |

### Recognisable patterns

The following edits assume the facts in the last column are true. Each pattern is a reason to examine what the
reader is being told. None is a ban on a word, a voice, or a punctuation mark, and a single instance that does its
job can stay.

| Pattern | Original | Possible edit |
| --- | --- | --- |
| Staged opening | Ready to deploy? | Before deploying, check which instances will restart. |
| Vague container | Everything in one place. | The dashboard shows which release is running on each host. |
| Forced triad | Browse, compare, and enjoy themes. | You can preview a theme before applying it. |
| Manufactured contrast | More than a backup. | Each backup includes the configuration needed to restore the site. |
| Generic reassurance | You can always change it later. | You can edit the draft until you submit it for review. |
| Empty closer | Export the log for full control. | Export the log to verify it offline. |
| Performative openness | Built in the open. | The source is available on GitHub under the AGPLv3. |
| Staccato over-compression | Reload failed. Settings kept. | If reload fails, the previous settings remain active. |
| Mechanical agency | The agent follows the rules you set. | Updates are installed only within the maintenance window. |
| Appended significance | Logs are signed, ensuring complete integrity. | A signed log reveals later edits to its entries. |
| Reflexive contrast | Settings are inherited, not copied. | A change to the shared file reaches every server that uses it. |
| Inflated verb | The dashboard serves as a central hub for backups. | Backups are listed in the dashboard. |
| Explanatory scaffolding | Here’s how it works. The key thing to know is that restores overwrite files. | Restoring a backup overwrites the current files. |

## Websites and releases

Establish the product’s purpose and capabilities before describing its architecture. Distinguish what is required
from optional integrations and implementation details. Before presenting a step in one supported workflow
as a prerequisite, check whether it is required across all the workflows the claim covers.

Match the depth to the decision at hand. A requirement for inbound access to every host could rule out a platform
at first glance. The order in which files are renamed during recovery belongs in the deployment guide. Where a
mechanism distinguishes the product, explain its practical effect and link to the reference.

Cover fewer points and explain each properly. An example of overriding one timeout while inheriting future changes
to the rest of a file may be enough for a landing page. Compressing every precedence rule into a few fragments
would cost the reader the very distinctions that make the reference useful.

Read the heading, introduction, illustration, caption, and feature list together. Give each a distinct purpose.
If the illustration demonstrates inheritance, a caption might identify the one setting that changed. Omit a
feature entry that merely repeats the example. Keep text alternatives equivalent and make sure metadata and
social previews make sense away from the page.

Avoid claims that could describe any competitor, invented contrasts, and sections written to fill a layout or meet
a search target. Check that each link exists and its label describes the destination. A source link tells readers
where to inspect the code. Permission to reuse it depends on the licence.

Keep temporary news separate from enduring product descriptions. A changelog entry such as “Fixed an import failure
when a CSV header contained a comma” helps someone decide whether to try their file again. In a closure announcement,
participants need the deadline and instructions for exporting their projects before access ends.

## Evidence

Verify the scope of product capabilities against the implementation. Check examples against the relevant contract
or observed result before reuse.
Distinguish working features from plans and estimates from measurements. A successful test on Minecraft 1.21.4
establishes compatibility with that version, but it cannot establish the minimum supported version. Include the
affected feature, platform, format, and version wherever they determine whether the advice applies.

Privacy claims require separate evidence about processing location, transmission, storage, and retention. A local
conversion could still be followed by an upload. Likewise, preserving transparency says nothing about whether
every pixel survives conversion. Never invent guarantees, measurements, endorsements, ratings, or usage figures.

## Interfaces and instructions

This section concerns the words in an interface. [Interface Design](interface-design.md) covers layout, behaviour,
and visual states.

“Choose PNG to keep the background transparent” connects a specific choice to its purpose. For someone
implementing an encoder, details of the alpha channel may be essential.
Keep terms such as SHA-256, EXIF, OKLCH, and UUID v4 when the distinction matters.

Address the reader as “you”, reserving “players” for other participants or a general rule in a game. A host deciding
whether to start a match needs to know how many more players are required. A player choosing a kit mid-fight may
have time to read only its name. Observe local limits on length and punctuation for each component.

A button labelled “Download WebP” rarely needs a tooltip repeating the label. When the button is disabled, the
reason may be the most useful information on the screen. Preserve accessible names even when they match visible
text. An informative image needs an equivalent text alternative, while its caption can explain the significance
of the example or identify sample data. Check that colour, position, and motion are never the only clues.

Before a consequential decision, explain the cost, timing, limits, people affected, and prospects for recovery
as applicable. A confirmation for “Delete kit” might warn that deleting NoDebuff also removes everyone's saved
loadouts for that kit. Someone arriving directly at the confirmation still needs that warning, even if it appeared
earlier. A limit that applies to one control belongs beside it. Several controls may share a compatibility notice.

Feedback should resolve uncertainty about the outcome. An empty state can explain how to create the first entry,
while an announcement may need participation instructions. In command help, descriptions can use third person.
Keep syntax in usage help and illustrate unfamiliar input. Report partial completion accurately and preserve
parseable output for scripts.

## Engineering prose

A README should give newcomers enough context to recognise the project and try it, including prerequisites and
exact commands. Contributors also need to know where changes belong. If a client is generated from a schema,
explain that edits to the client will be lost on regeneration and show how to regenerate it from the edited schema.

In an architecture guide, “If validation fails, the worker continues serving the last valid revision” describes a
contract another component can rely on. An operator restarting the worker may also need to drain a queue beforehand,
know which health check permits intake to resume, and have a recovery procedure if that check fails.

Even a maintainer who understands the code might move a counter increment past a callback without noticing
that the order matters. A comment can explain the race that would introduce.

> Subscribers can read the sequence number during publication. If we reserve it afterwards, two callbacks can
> claim the same number.

Where a race is possible, explain the competing operations, ownership, and any constraint on locking or callbacks.
For a workaround, document the dependency behaviour or version involved and the condition for removing it. Give
the workload or threat behind a performance or security decision, including the cost of the trade-off. Distinguish
suspected causes from established ones. Correct stale explanations with the code, leaving out syntax narration,
decorative headings, and accounts of the editing process.

Documentation comments describe the caller's contract, including units, side effects, ordering, ownership, and
failures where relevant. Configuration comments are particularly useful where a value such as zero might disable
retries or remove the limit altogether. A test description should identify the condition and observable result,
as in “keeps the last valid configuration when reload fails”. Assertion messages can then supply context beyond
the expected and actual values already printed by the framework.

Commit messages must describe the change accurately. A pull request can explain the reasons, risks, and verification
that would be difficult to infer from the diff. Preserve accurate operational history.

## Errors and diagnostics

A caller who sees “Something went wrong” has no basis for deciding whether to try again. Where a file exceeds the
10 MB limit, for example, the message can give the limit and suggest choosing a smaller file. An operator needs
the effect of a failure on the running system, as in “Revision 18 remains active because the new configuration
failed validation.” A developer investigating an invalid retry interval needs the permitted range.

Report the failed action and any safe next step without blame, apologies, or speculation. Recommend a retry only
when it is safe and could help. Where there is no useful remedy, an accurate account of the outcome is enough.
Keep response codes, types, fields, and statuses stable so clients never have to parse prose.

In diagnostic logs, use structured fields for the operation, failed rule, resource ID, revision, cause, correlation
ID, and safe observed values as appropriate. Preserve the original cause and stack when translating exceptions,
keeping internal names and traces out of public responses. Never log secrets. Redact sensitive values even when
they occur deep in a chain of exceptions.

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

A joke about surviving production on coffee and duct tape could appear in hundreds of unrelated repositories.
Changing the props to prayers or sheer determination leaves the premise intact. The same applies to mock drama about
technical debt, components with emotional problems, and asides such as “(yes, really)”. Where the only joke is the
familiar delivery, the passage will usually read better without it.

## Usage

Use Australian English, including colour, behaviour, organise, optimise, and favourite. Preserve exact quotations,
external names, and the conventional technical spellings in [Code Style](code-style.md#australian-english).
Translations should follow the conventions of the target language.

Match the exact label, setting, or command the reader must find. Ordinary headings, labels, and statuses use
sentence case, with proper names and acronyms such as Minecraft, PDF, and JSON intact even in generated text.
Where the grammar requires a different form, supply an inline label instead of lowercasing a display name.
Contractions suit some contexts better than others. Keep the tone consistent within a screen.

Use the Oxford comma and avoid em dashes and decorative punctuation. Follow the component's conventions for
fragments and full stops, [Docs Workflow](docs-workflow.md) for guide titles, and
[Commit Messages](commit-messages.md) for lowercase commits.

Human dates take the form 30 Nov 2026 or 30 November 2026, with 30/11/2026 reserved for tight spaces. Set the
pattern and locale explicitly in templates and notifications as well as in the interface. Preserve machine
timestamps, ISO log fields, filenames, storage formats, and parsed command or API inputs.

## Editorial review

Before handing over new or substantially revised prose, review each substantive passage in context, including
headings, controls, examples, related messages, and alternative text. Consider what someone arriving here already
knows and what they would still have to guess. Check the terminology, claims, and consequences in each relevant
state against their sources. Where an explanation falls short, the right edit may be a fuller example, a different
order, or a connection the reader has been left to infer. Remove repetition that serves no purpose.

Read the **whole piece aloud as continuous prose**, including the transitions between components. Would a competent
infrastructure engineer or technical writer have written it this way for a colleague? For other audiences, apply
the same test with a writer and reader familiar with that setting. Revise anything that sounds like a catalogue of
API calls, a succession of slogans, or a simplified account that loses the technical point. Then look at how the
sentences and paragraphs begin and end, where habits are easiest to see, and check whether each figurative verb
says something a literal one would not. Check the revised passage with its neighbours, since an edit made in
several places can become a new habit. Passing lint cannot complete this review.

Apply the standard to new and changed work, leaving good copy alone. Preserve meaning, placeholders, tags, colours,
configuration keys, and required line order, and update related references when a name changes.

For substantial prose work, include a brief account of what you deleted and which claims you checked against which
sources in the handback. Say explicitly if nothing warranted deletion or if any claim remains unverified.

## Automated checks

The optional command `python +docs.shared/check-copy page.html` accepts one or more UTF-8 HTML files on Python
3.11 or later. It reports plain paragraphs repeating their headings and button titles repeating their labels. Within
one plain paragraph, it also reports three consecutive sentences that open with the same two words, or in which the
only comma precedes “and”. The checker estimates sentence boundaries from punctuation and skips nested labels. Even
a genuine match may be deliberate, so the report is advisory. Words such as “today” are left to the reviewer because
their legitimate uses cannot be told apart by pattern.

Use syntax-aware extraction or known prose fields, distinguishing authored copy from examples, quotations, code,
and machine values. Scope product checks to their intended audience and test legitimate uses alongside violations.
Explain narrow exceptions and correct genuine defects. Layout, emphasis, factual accuracy, and the relationship
between ideas still require human judgement.

[Editorial Cases](editorial-cases.md) illustrates how to review a homepage and product page together.
[Editorial Research](editorial-research.md) discusses the evidence behind reviewing a passage in its setting.
