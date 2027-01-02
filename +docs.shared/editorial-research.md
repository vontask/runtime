# Editorial Research

An editor can shorten “Vontask is a software organisation” to “Vontask makes software” without helping a visitor
decide whether to stay. The useful unit of review is the passage in its setting. The heading, the product entry,
and the link can answer different questions, or all three can spend the reader's attention on the same fact.

## Annotated Contents

- [Choosing material](#choosing-material) - **Reference:** How a reader's purpose changes what belongs.
- [Reading software pages](#reading-software-pages) - **Reference:** How real pages distribute detail.
- [Comprehension and cadence](#comprehension-and-cadence) - **Reference:** Limits of length, vocabulary, and grammar measures.

## Choosing material

[GOV.UK's guidance on user needs][needs] starts with what people are trying to do and the problems they encounter.
[Editors Canada's structural standards][editing] give an editor latitude to move material, remove it, supply a missing
connection, or choose another form. Together they suggest a useful test for a proposed section. Imagine someone
arriving directly at it. If they already have the answer in the heading, a paragraph may be unnecessary. If they
cannot choose between two formats, a comparison might earn more space than the original paragraph.

The [Australian Government Style Manual][plain] puts recognisable terms early so people can scan. [Microsoft's
editing examples][microsoft] show the difference between describing an ID requirement and showing the expected
shape of the ID. The example saves the reader a guess. [Google's developer guidance][google] distinguishes an
approachable explanation from the way people speak spontaneously. A familiar technical noun and an exact example
can be friendlier than a conversational preamble, particularly for someone reading in a second language.

## Reading software pages

- [curl][curl] identifies the command-line tool and library together with their shared purpose and the role of URLs.
  A developer can recognise the right tool before encountering the protocol list. The opening leaves adoption figures
  and implementation detail to the rest of the page. A short headline works here because the nouns carry information.
- [SQLite's guide to choosing a database][sqlite] starts with the difference between local application storage and
  a shared database service. It then gives situations in which each fits. The discussion of devices without an
  administrator turns an abstract claim about convenience into a deployment condition. Readers can rule SQLite out.
- [GitHub's guide to ignoring files][git] separates repository rules from personal ones. The note about files already
  under version control sits beside the repository procedure. It explains why the obvious step can fail without
  making every reader learn Git's index model first. Expected silence after a successful command earns a sentence
  here because silence could otherwise look like failure.

## Comprehension and cadence

[Nielsen's web study][scan] compared versions of the same material. Scannable presentation and factual language
helped readers perform tasks. The study concerned particular pages and tasks. It supplies no universal word budget.
[Meister and colleagues][density] studied how unexpected information is distributed. Their evidence for an effect
of uneven density was clearer for acceptability judgements than for reading time. Word counts miss the work involved
in unpacking several unfamiliar conditions at once. Put a prerequisite before the step that depends on it and keep
the causal link when splitting a sentence.

[Kobak and colleagues][vocabulary] found abrupt changes in the frequency of stylistic vocabulary across millions of
biomedical abstracts. That population result cannot identify who wrote a sentence or establish its quality. A reviewer
can instead check what a repeated construction does. Parallel labels help readers compare actions. Six unrelated
descriptions ending with the same promise deserve scrutiny even if they share no conspicuous adjective.

[Reinhart and colleagues][grammar] compared human and generated texts on grammatical and rhetorical features. The
instruction-tuned models used present participial clauses at two to five times the human rate and relied more on
nominalisations, while one of them used the agentless passive about half as often as people did. The results belong
to particular models and say nothing about a single sentence. They do suggest where to look. A clause such as
“ensuring reliable delivery” at the end of a sentence may assert a result that the sentence has not established, and
a passage without any passive may be giving software components actions merely to supply an active verb.

[needs]: https://guidance.publishing.service.gov.uk/writing-to-gov-uk-standards/plan-manage-content/identify-user-needs/
[editing]: https://editors.ca/publications/professional-editorial-standards/structural-editing/
[plain]: https://www.stylemanual.gov.au/style-manual-resources/quick-guides/quick-guide-plain-language
[microsoft]: https://learn.microsoft.com/en-us/style-guide/top-10-tips-style-voice
[google]: https://developers.google.com/style/tone
[curl]: https://curl.se/
[sqlite]: https://sqlite.org/whentouse.html
[git]: https://docs.github.com/en/get-started/git-basics/ignoring-files
[scan]: https://www.nngroup.com/articles/how-users-read-on-the-web/
[density]: https://aclanthology.org/2021.emnlp-main.74/
[vocabulary]: https://arxiv.org/abs/2406.07016
[grammar]: https://arxiv.org/abs/2410.16107
