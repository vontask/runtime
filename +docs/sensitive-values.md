# Sensitive Values

Configuration often contains credentials that nobody marked as secret. This guide defines how Runtime recognises them,
how it keeps them out of ordinary storage, how Loop adopts them, and how a variable becomes a secret or the reverse.
Encrypted secrets, templates, and variables remain the only mechanism that holds and delivers them.

## Annotated Contents

- [Rules for every path](#rules-for-every-path) - **Mandatory:** Where detection runs and what may leave a machine.
- [Detection](#detection) - **Mandatory:** Layers, confidence, and what a finding contains.
- [Detection policies](#detection-policies) - **Mandatory:** Inherited rules, mappings, and exceptions.
- [Content that people enter](#content-that-people-enter) - **Mandatory:** Drafts, imports, uploads, and variables.
- [Adopting credentials](#adopting-credentials) - **Mandatory:** The policy, the protected path, names, and scope.
- [Decisions about one credential](#decisions-about-one-credential) - **Mandatory:** What a person may decide, and when.
- [Conversion](#conversion) - **Mandatory:** Variables into secrets and back, one at a time or in bulk.
- [Limits](#limits) - **Mandatory:** What detection cannot promise.

## Rules for every path

- One package, `internal/sensitive`, recognises credentials for the agent, the control plane, and the CLI. No feature
  has patterns of its own.
- On a machine, detection runs before content enters a discovery preview, an observation, an upload, a log, or the
  agent's journal. The control plane runs it again on what it receives, because an agent may be older.
- A finding names a path, a key, a kind, and a confidence. It never contains the value, a part of it, its length, or a
  digest from which a short value could be guessed. The digest of a file that holds protected content is keyed with a
  secret of the agent. It identifies equal content on that machine and nothing else.
- A value travels only in a request made for that purpose, over the authenticated connection of the agent, and is
  encrypted by the vault before anything else is stored.
- A doubtful value is protected. Treating an ordinary value as a credential costs a review. The opposite mistake cannot
  be undone, because revisions are immutable.

## Detection

Evidence from several layers is combined for each value:

| Layer | Examples |
| --- | --- |
| Key names, split into words regardless of case and style | `dbPassword`, `smtp_pass`, `client-secret`, `API_KEY` |
| The sections around the key | `pass` or `key` beneath `database`, `redis`, `oauth`, `smtp`, or an integration |
| Addresses | Webhooks, `scheme://user:password@host`, signed URLs, tokens in a query |
| Recognisable formats | Private keys, JWTs, bearer tokens, tokens of common providers, password hashes |
| File names and endings | `.env`, `id_ed25519`, `*.pem`, `credentials.json` |
| Randomness | Supports other evidence. Alone it never gives more than `possible` |

The confidence is `certain` for a recognisable format or an explicit mapping, `likely` for a clear name with a plausible
value, and `possible` for anything weaker. A short or simple password beneath a clear name is `likely`, because weak
passwords are common. References such as `${name}`, empty values, and obvious placeholders are not findings.

Names mislead in both directions, so `password-min-length: 8`, `tokenizer: standard`, and `keyboard: us` are not
findings, while `author: ghp_…` is. A connection address without credentials in it is ordinary, and so are the host,
port, and database name beside a password.

In a format with semantic patches a finding addresses one key, and the rest of the file stays ordinary. In other text it
addresses a range of a line if the end of the value is unambiguous. Otherwise it covers the whole file. Files whose name
marks them as credentials, such as `.env`, are always covered as a whole.

A `possible` finding is replaced by a reference like any other before content leaves a machine. A user name alone is not
a finding.

## Detection policies

A `detection` policy belongs to a scope, optionally to an environment, and holds ordered rules. Like discovery rules,
they add up from the workspace to the instance, and the last one that matches decides. Built-in detection needs no
policy.

A rule has a file pattern, a key (`*` for one level and `**` for any number), a reason, and one treatment:

| Treatment | Meaning |
| --- | --- |
| `secret` | Always a credential, with an optional variable name to use for it |
| `ordinary` | Never a credential. This corrects a false positive |

A mandatory `secret` rule cannot be undone beneath it, because these rules come after all others. An `ordinary` rule
makes protected content readable for everyone who reads configuration. Creating one therefore needs `secret.declassify`
at its place as well as `policy.manage`. It
overrides a `certain` finding only if neither its pattern nor its key contains a wildcard. The dashboard offers it on
the finding itself, and never shows the value to somebody without `secret.reveal`.

`intake` is `protect` by default, as the next section describes. `warn` only lists the findings. The nearest policy that
sets it decides, and a mandatory `protect` cannot be weakened.

## Content that people enter

Files, patches, literal variables, workloads, imported Eggs, and templates are examined before they are stored, and
uploaded assets before they can be published. A `likely` or `certain` finding refuses the request with
`credentials_detected`. The error lists the first 100 findings that still need a decision, and the ID of each stays the
same when the request is repeated. The caller sends it again with `credentials`, which holds one of these decisions for
each finding or, as `all`, for every finding that has none of its own:

- `extract` stores the value as a secret at the scope and environment of the entry and leaves a reference in its place.
  It needs `secret.write` there.
- `allow` needs `secret.declassify` at the destination. It keeps the value as ordinary content. The audit record names
  the path, the key, and the person.

`possible` findings are returned as warnings and never refuse anything. An unchanged value that an earlier decision
allowed is not asked about again. Publishing examines the draft once more, since rules may have changed, and names each
change that needs a decision. `PUT /drafts/{draftId}/changes/{changeId}/credentials` records it without sending the
content again. Findings in a variable or workload have the path `variable` or `workload`, because neither is a file.

**What `extract` writes.** The secret and the variable that refers to it are named after the file and key. If another
definition already has that name, a suffix is added. An existing secret is used again only when it has that name, holds
the same value, and the caller has `secret.reveal`, since the reuse would otherwise confirm a guess. The file becomes a
template, in which text that already looked like a reference is escaped. Where the value cannot be separated, `extract`
covers a text file as a whole or, if `extractable` is false, is refused with `credential_inseparable`. That is the case
for a patch with other text that looks like a reference, unless the patch is declared to be a `template`, because its
meaning would change. An `expect` that contains an extracted value is removed from the patch.

**Templates and Eggs.** An extracted value becomes a secret at the scope of the template, and the definition receives a
required variable of the type `secret` in its place. A default that holds a credential turns its own variable into one
of that type. The preview of an import reports findings as warnings and stores nothing.

**Assets.** An asset is delivered exactly as it was uploaded, so only `allow` exists for it. After verification the
server examines text files of up to 4 MiB, including those in ZIP and TAR archives, but does not open an archive inside
another one. `examination` is `pending` until then and `held` while a finding needs a decision. Drafts can refer to
such a version, but publication fails with `asset_unverified` or `credentials_detected`. `partial` says that something
was too large, damaged, or slow to be examined. In `.jar`, `.war`, and `.ear` files only `certain` findings need a
decision, because their settings are defaults that everybody receives with the program. Later changes to the rules do
not cause another examination.

## Adopting credentials

Connection settings are ordinary configuration with a credential among them and are eligible for discovery and adoption.
What stays excluded by default is state: the files in which a database stores its data, game worlds, sessions, and logs.

The `credentials` setting of a `loop` policy decides what happens to credentials that Loop finds:

- `protect`, the default, withholds each one with the reason `credential`. All other changes of the file continue. A
  person [decides about it](#decisions-about-one-credential).
- `adopt` lets Loop turn them into secrets without a person. Whoever creates or changes such a policy needs
  `secret.write` at its place. The policy must be limited to an environment or one instance, as for `adopt` in
  discovery.

Loop applies `adopt` only to `likely` and `certain` findings that address exactly one key or range. Everything else is
withheld and needs a review. Values are requested by exact path, digest, and key in the signed policy bundle. The agent
sends them to `/agent/v1/secrets` only if its rule allows it, the file still matches, and the request is current.

While a value is awaited, its change is `pending` with the reason `credential_requested`. An agent that has not answered
after one minute delays nothing further: the change continues without the credential, which stays withheld. A later
answer is still used. The server accepts an answer only from the agent that holds the instance in the same placement,
for a change that is still current, and while policy still adopts or a person's decision waits for the value. Repeating
an answer has no effect.

- **Structured files.** The value becomes a secret and a variable that refers to it. The patch or file receives
  `${name}`, and other text that looks like a reference is escaped. The file becomes a template if it was none. A value
  that is not text, such as a number, is replaced in YAML only. An operation whose place in the live file cannot be
  named exactly, for example in a list without identities, is left out and reported as withheld. Inheritance stays: an
  entry that is a patch receives `template: true`, which makes a template of the file and escapes inherited text. Loop
  renders the result before it uses a reference. A value with a backslash or a doubled quotation mark depends on its
  quotation marks, so outside JSON it is held with `credential_unsupported`. Credentials in text without keys stay
  withheld, unless the file is a dedicated one.
- **Dedicated files.** A text file that consists of credentials becomes a template that contains nothing but one
  reference. The secret holds the whole text, up to 64 KiB. Binary key stores are listed and need a person.
- **Names.** The variable is named after the file and key, for example `plugins.essentials.config.database.password`, in
  the form that variables use. The same place always gives the same name. If another definition already has the name,
  eight hexadecimal digits of a hash of path and key are appended. An existing variable is never taken over because its
  name matches.
- **Scope.** Secret and variable are created at the destination of the change: the application, and its environment
  unless the destination covers all. A person who imports to a group or the workspace may create them there. Equal
  values of different applications are never joined.
- **Existing references stay.** If a key already refers to a secret, a changed value becomes a new version of that
  secret, provided that it is held at the destination and nothing else refers to it. If others use the secret, the
  change is held with `secret_shared`, and a person decides between a new version for all of them and a secret for this
  application. A second reference to the same variable also counts as other use. A variable that is fixed to one version
  is held with `secret_pinned`. A value that the newest version already has needs nothing.
- **Nothing takes effect early.** Until the change is published, the value is a staged version: encrypted like any
  other, included in key rotation, invisible to releases, and erased when the change is rejected or superseded.
  Publication turns it into a version in the same transaction as the revision. Until then a new secret has no name that
  others could collide with, appears in no list, and can be used only by its own draft. An approval covers the exact
  staged value, so a newer one needs another approval. Whoever may publish the draft needs no `secret.use` for it.

Instances are compared after the values have been received, inside the vault. Different values for one key are a
`conflict` that names the key and nothing more. In a `proposal` reviewers see that a secret was added or replaced.

## Decisions about one credential

`GET /loop/changes/{loopChangeId}/credentials` lists the credentials of a live change that stayed on the machine, with
the decisions that its state leaves open, the default name and place, and the latest decision about each.
`POST /loop/credentials/decisions` decides up to 200 of them, on any number of changes, and answers each item by itself.

| Decision | Effect | Needs, besides what publishing or proposing needs |
| --- | --- | --- |
| `adopt` | The live value becomes a new secret with a variable, by the rules for adoption above. Name and place can be chosen | `secret.write` at the chosen place |
| `map` | The configuration refers to an existing secret that reaches the application | `secret.use` for that secret |
| `rotate` | The live value becomes the next version of the secret to which the key already refers | `secret.write` at the secret, and the right to change the variable |
| `except` | A detection rule states that exactly this path and key are `ordinary` | `policy.manage` and `secret.declassify` at the chosen place |

A place is the application or a scope above it, with the environment of the change or with none.

**One content.** Each item repeats the digest of the change that the person saw. A decision is refused with
`content_changed` once the file differs, and with `change_closed` once the change is settled or superseded. Repeating a
decision returns its stored result while that still holds and does nothing twice. `adopt`, `map`, and `rotate` are
refused while Loop is suspended.

**Waiting.** `adopt` and `rotate` are stored as `waiting` and put a request for exactly this value into the policy
bundle of the instance, which marks it as `decided`. That entitles the agent to answer although its rule protects
credentials. All other conditions stay the same. Once the value has arrived, Runtime carries out the decision as its
author and repeats every check: the digest, the placement of the instance, the author's account or token, and each
permission. A decision that fails then, or has no answer after 15 minutes, becomes `refused` with a code. An author
cannot finish through a decision what they may no longer do directly.

**The rest of the file.** Other edits in the same file become part of the same revision or proposal. Credentials that
nobody has decided about stay on the machine, and the change remains open for them. If another key conflicts with the
source, that conflict has to be settled first. Decisions of one request for the same application and environment become
one revision. Instances with different credentials in one file are refused with `instances_diverge`.

**Mapping reveals nothing.** The value of the chosen secret replaces the live one with the next deployment. The agent is
not asked for the live value, and the secret is not opened. Runtime says that the two may differ and never whether they
do, because the answer would confirm a guess. A secret that does not exist, is out of reach, or may not be used by the
caller gives the same `not_found`.

**Shared secrets.** A rotation reaches every variable that refers to the secret without a fixed version. The list names
those uses, counts the ones that the caller may not read, and returns a `confirmation` that depends on all of them. The
decision fails with `confirmation_required` unless it repeats the current one, and the check runs again when the value
has arrived. Whether the live value equals the present version is not reported.

**Exceptions.** The rule joins the detection policy of the chosen place, or a new one. It follows the rules for any
policy edit, including administrative approvals, and can also be proposed. An exception is refused with
`mandatory_policy` or `exception_overridden` if a rule above it would still mark the key, and with `policy_full` if the
policy holds no further rule. Nothing else suppresses a finding, so whoever removes the rule protects the value again.

A credential whose key cannot be told apart from the rest of the file has the code `credential_inseparable` and can only
be excepted, or handled in configuration. The agent delivers only what its own detection finds at the requested key.
These decisions exist for live changes of managed files. A discovered file with credentials still needs the secret and
the reference to be created by hand.

Audit records of `loop.credential_decided` and `loop.credential_refused` name the path, the key, the decision, the
secret or policy, and the reason. Neither they nor errors, events, and lists say anything about a value.

## Conversion

`POST /workspaces/{workspaceId}/variables/conversions` converts any number of variables in one direction. It works on
the published configuration and gives one revision, or adds to a draft if the caller names one. Permissions, publication
policies, proposals, and audit apply as for any other change.

| Direction | Needs | Confirmation |
| --- | --- | --- |
| To `secret` | `config.write`, and `secret.write` at each place | None |
| To `plaintext` | `config.write` at each entry and `secret.declassify` where each secret is held | Always |

`POST …/variables/conversions/preview` lists names, scopes, environments, affected applications, files, and blockers,
never values. For `plaintext` it returns a `confirmation` that covers exactly this selection, the secret versions, and
the base revision, for this caller and for ten minutes. One confirmation covers the whole selection and works once. A
conversion fails with `confirmation_required` if it has none, or if the one it has was used, has expired, or belongs to
somebody else, without saying which. If anything it covers has changed, it fails with `confirmation_stale`. No setting,
flag, or token skips it. `--yes` in the CLI confirms one invocation, for which the CLI still requests a preview.

A direct conversion also needs `config.publish`. The permissions above apply again to whoever publishes a draft or
proposal that converts variables, not only to whoever added the conversion.

- The entry keeps its name, scope, environment, selectors, and mandatory flag. References and the resolved files stay
  the same, so a conversion alone changes no byte of an application's configuration.
- A new secret is named after the variable and held at the entry's scope and environment. If a secret with that name was
  left there by an earlier conversion, and no published variable or open draft uses it, it receives a new version. A
  name held by any other secret is the blocker `secret_exists`.
- An inherited variable is converted where it is defined. The preview says which applications inherit it. Overrides are
  entries of their own and stay as they are unless they are selected too.
- Everything succeeds in one transaction or nothing does. A failure names each entry that caused it in
  `details.entries`, with a code of its own.
- A secret used by a setting, or anywhere else that cannot take one, blocks conversion with the existing violation.
- From a secret, conversion covers the variables that refer to it. The secret itself remains, because releases need its
  versions, and is marked as unused. Only the version in use becomes plaintext.
- While a draft or proposal waits, it records the intention with the exact secret version. The value is read when the
  revision is published, so a rejected proposal discloses nothing. If the secret is rotated in the meantime, publication
  fails with `conversion_stale`, because nobody agreed to expose the newer value.
- A conversion in a draft cannot be combined with another change to the same variable. Editing the variable in the draft
  replaces the conversion.

**History.** Conversion protects a value from now on. Earlier revisions, drafts, and releases still contain the
plaintext, and everyone with `config.read` can read them. The result counts these places and recommends a new value.
Rotating the credential is the only remedy, since revisions are immutable. In the other direction the plaintext becomes
a permanent part of the history, which the confirmation says.

Audit records of `variable.protected` and `variable.exposed` hold names, places, secret versions, and the revision.

## Limits

Detection is a safeguard with known gaps. It cannot recognise a credential in an unusual format beneath an unremarkable
name, in a language that the word lists do not cover, or in binary, compressed, or encoded content. Documentation and
screens must say so and must never describe content without findings as free of secrets.

Direct access checks govern what Runtime returns. Masking and redaction reduce accidental disclosure. Anyone who can
run arbitrary code in an application can read credentials available to that process, including inherited ones. Changing
the startup command or uploading a program the application runs can give the same access. External identity providers
and credential brokers can supply credentials directly to applications. Runtime cannot redact values it never receives.
