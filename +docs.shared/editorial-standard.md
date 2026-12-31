# Editorial Standard

An engineer reading about a failed deployment will probably want to know which version is running. A colleague
investigating the same incident tomorrow may need to understand why the previous version was restored. Both deserve
a clear explanation, even if one fits in a notification and the other takes a page of the operations manual.

This standard applies whenever you write, generate, change, or review human-readable text in any language, including
internal prose and messages embedded in machine responses. Local presentation rules still apply. Identifiers,
source syntax, protocol values, and machine formats follow the relevant code and design conventions.

## Annotated Contents

- [Writing for colleagues](#writing-for-colleagues) - **Mandatory:** Choose terminology, voice, and order in context.
- [Connections and rhythm](#connections-and-rhythm) - **Mandatory:** Make the reasoning clear across a passage.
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

Write in the professional register that developers, infrastructure engineers, operators, and administrators
use with colleagues. Plain language needn't be elementary. When atomic publication, immutable revisions, or
reproducible releases describe the guarantee precisely, use those terms. “All or nothing” leaves the reader
to guess which operations succeed or fail together.

Use established terms such as configuration inheritance, precedence, outbound connections, deployment recovery,
resource allocation, and audit integrity where they are precise. “The most specific one applies” leaves
readers to infer how specificity is determined. An engineer familiar with inheritance may still need to know
what this product calls a scope.

Consider a group of applications that share a configuration file. If one application needs a different timeout,
can its maintainer override that value and still inherit future changes to the rest of the file? An explanation
of how that works gives the reader a reason to care about patches. Once the relationship is clear, a diagram can
show where the override belongs. In a reference for people already writing patches, the supported operations may
be exactly the right place to begin.

Introduce unfamiliar concepts as the explanation requires them, with enough context to understand each dependency.
A useful example may do more than a definition, particularly when a familiar term has a narrower meaning here.
There is no prescribed opening or sequence of problem, solution, and benefit. Once a term is established, keep it.

### What the sentence is about

There is no default preference for active voice. Making the actor the subject merely to avoid the passive
can distract from the point of the sentence. In a discussion of publication, “Drafts are published atomically”
keeps the guarantee in view. Passive voice is often preferable when the subject is an operation, resource, result,
or constraint, even when everyone knows who performs the work. Mechanically converting active sentences to the
passive is equally misguided. “Runtime supports Docker” reads naturally in a discussion of compatibility.

Artificial agency is a fault when the wording credits a file, journal, policy, record, or setting with an operation
it doesn't perform. “The server accepts connections” describes real behaviour. In “a journal lets the agent finish”
and “a policy stops people approving their own work”, the phrasing obscures how recovery works or whose approval
counts. Where responsibility matters, explain who can act and under what conditions.

“Each file lists its sources” suggests that provenance is embedded in the file. If the dashboard displays it
alongside the contents, say so. Someone downloading a copy may need to know whether that information goes with it.

## Connections and rhythm

> The upload stops. The file stays. You can resume.

How much of the file will have to be sent again? Where uploads are saved in chunks, the recovery point may be
what matters most. “If the upload is interrupted, you can resume from the last saved chunk.”
A succession of short statements can obscure the reasoning just as easily as a long sentence full of qualifications.

Avoid unmotivated coordination. In “Each release has a digest, and building it again gives the same one”, the word
“again” leaves the inputs unspecified. In a reproducibility guide, the point is that rebuilding for the same target
from the same revision produces the same manifest digest. On a page about reviewing changes, readers may be more
interested in which applications will be affected.

When several sentences in a row hinge on “, and”, consider why each pair of clauses belongs together. Sometimes
the second fact depends on the first, qualifies it, or explains its consequence. Express that relationship where
it exists. If the subjects need separate explanations, give each room or move the less relevant detail elsewhere.
Replacing the comma with a full stop still leaves the reader to work out the connection.

Ordinary conjunctions work well for related observations. “One instance is ready, and the other two are still
starting” gives a coherent account of a rollout. Parallel labels likewise make equivalent options easy to compare.
When every sentence gives a component a verb and an object, even accurate prose can sound like an API inventory.
Vary the structure as the reasoning develops. Forced transitions, rhetorical questions, personification, and
sentence-length targets merely exchange one mechanical rhythm for another.

### Recognisable patterns

The following edits assume the facts in the last column are true. The pattern is a reason to examine what the
reader is being told, never a ban on particular words or punctuation.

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

## Websites and releases

Someone comparing deployment platforms may rule one out immediately if it requires inbound access to every host.
That network requirement belongs on a product page even though it is technical. The order in which files are
renamed during recovery usually belongs in the deployment guide. When the mechanism itself distinguishes the
product, explain what difference it makes and link to the details an operator will need.

Read the introduction with the product entry and its links. Under the Vontask name, “Vontask makes software”
leaves the visitor guessing what kind. A standalone listing might say “Vontask develops Runtime, a self-hosted
platform for managing application configuration and deployments.” Where the listing already explains this, the
introduction could instead show how a team would use the product, or the listing could stand on its own.

“Built in the open” leaves several different questions unanswered. A link labelled “Runtime source on GitHub”
establishes where to inspect the code. Permission to reuse it depends on the licence, while a prospective contributor
may be looking for the contribution guide. Check that each destination exists and that its label describes it.
Metadata and social previews must also make sense away from the page.

Claims such as “simpler deployments for everyone” could describe almost any competitor. A concrete example of what
happens during a failed rollout gives readers something to assess. Avoid manufacturing a contrast, a third benefit,
a closing promise, or a list of frequently asked questions to fill a layout or meet a search target. When a section
is thin, consider what a visitor still needs to understand before deciding whether the section belongs.

Keep temporary news separate from enduring product descriptions. A changelog entry such as “Fixed an import failure
when a CSV header contained a comma” helps someone decide whether to try their file again. In a closure announcement,
participants need the deadline and instructions for exporting their projects before access ends.

## Evidence

Check each claim against the relevant implementation, contract, or observed result before reusing an example.
Distinguish working features from plans and estimates from measurements. A successful test on Minecraft 1.21.4
establishes compatibility with that version, but it cannot establish the minimum supported version. Include the
affected feature, platform, format, and version wherever they determine whether the advice applies.

Privacy claims require separate evidence about processing location, transmission, storage, and retention. A local
conversion could still be followed by an upload. Likewise, preserving transparency says nothing about whether
every pixel survives conversion. Never invent guarantees, measurements, endorsements, ratings, or usage figures.

## Interfaces and instructions

Use the imperative for instructions to the reader. “Choose PNG to keep the background transparent” connects a
specific choice to its purpose. For someone implementing an encoder, details of the alpha channel may be essential.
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
the same test with a writer and reader familiar with that setting. Revise anything that sounds like a catalogue
of API calls, a succession of slogans, or a simplified account that loses the technical point. Check the revised
passage with its neighbours. Passing lint cannot complete this review.

Apply the standard to new and changed work, leaving good copy alone. Preserve meaning, placeholders, tags, colours,
configuration keys, and required line order, and update related references when a name changes.

For substantial prose work, include a brief account of what you deleted and which claims you checked against which
sources in the handback. Say explicitly if nothing warranted deletion or if any claim remains unverified.

## Automated checks

The optional command `python +docs.shared/check-copy page.html` accepts one or more UTF-8 HTML files on Python
3.11 or later. It reports plain paragraphs repeating their headings, button titles repeating their labels, and
three consecutive sentences in one plain paragraph where the only comma in each precedes “and”. The checker
estimates sentence boundaries from punctuation and skips nested labels. Even a genuine match may be deliberate,
so the report is advisory.

Use syntax-aware extraction or known prose fields, distinguishing authored copy from examples, quotations, code,
and machine values. Scope product checks to their intended audience and test legitimate uses alongside violations.
Explain narrow exceptions and correct genuine defects. Layout, emphasis, factual accuracy, and the relationship
between ideas still require human judgement.

[Editorial Cases](editorial-cases.md) follows a product page from its introduction through its licence notice.
[Editorial Research](editorial-research.md) discusses the evidence behind reviewing a passage in its setting.
