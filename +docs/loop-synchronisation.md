# Loop Synchronisation

Loop keeps live configuration files and published configuration in agreement, in both directions. An agent detects what
changed on a machine, the control plane decides what the change means, and every result passes through the ordinary
drafts, proposals, revisions, and deployments. Loop has no configuration store or publication path of its own.

## Annotated Contents

- [Responsibilities](#responsibilities) - **Mandatory:** What the agent decides and what only the control plane decides.
- [Loop settings](#loop-settings) - **Mandatory:** Every setting of a `loop` policy and how policies combine.
- [Baselines and detection](#baselines-and-detection) - **Mandatory:** What counts as a change, and when it is reported.
- [Substitutions and secrets](#substitutions-and-secrets) - **Mandatory:** Restoring `${name}` without searching for
  values.
- [Observations](#observations) - **Mandatory:** What an agent sends and what an acknowledgement means.
- [States of a change](#states-of-a-change) - **Mandatory:** The decisions that people can observe.
- [Turning a change into configuration](#turning-a-change-into-configuration) - **Mandatory:** Destination, scope, and
  three-way comparison.
- [Amending patches](#amending-patches) - **Mandatory:** Keeping inheritance intact, and removing overrides that are no
  longer needed.
- [Several instances](#several-instances) - **Mandatory:** Agreement, divergence, and publishers.
- [Safeguards](#safeguards) - **Mandatory:** Churn, oscillation, and large losses.
- [Binaries](#binaries) - **Mandatory:** Uploads before references, and changes that need a restart.
- [Rulings](#rulings) - **Mandatory:** How decisions return to the agent.
- [Applying published configuration](#applying-published-configuration) - **Mandatory:** Live deployment without a
  restart.
- [Discovery](#discovery) - **Mandatory:** Finding files that Runtime does not manage, and importing them.
- [Automatic adoption](#automatic-adoption) - **Mandatory:** Importing new files without a person, where policy asks for
  it.

## Responsibilities

The agent compares files, restores substitutions, withholds what it must not send, and applies the drift action of the
policy it holds. It continues to do so without a connection, as `disconnected-operation.md` describes. It never decides
that a change is accepted.

The control plane records observations, compares instances, applies the safeguards, and creates drafts. Publication and
deployment pass the one gate in `change-governance.md`. A `direct` policy gives Loop the authority to publish within the
policy's place, so whoever creates or changes such a policy needs `config.publish` there as well as `policy.manage`.
Loop holds no other permission, and the gate evaluates publication policies when the change is published, not when it
was detected.

## Loop settings

A `loop` policy belongs to a scope and may be limited to an environment, a path pattern, or one instance. The most
specific policy decides. For equal scopes, an instance comes before an environment and an environment before a path. An
instance counts as more specific than its application.

A mandatory policy fixes `mode`, `drift`, `toleranceMinutes`, and `followUp` for everything beneath it. The outermost
mandatory one wins. A more specific policy may still choose its other settings, except that it cannot allow a longer
freshness limit or a weaker action for noncompliance. Weakening a mandatory policy fails with `mandatory_policy`. A
mandatory policy added above weaker ones is accepted and prevails over them.

`loss`, `freshnessHours`, and `noncompliance` concern a whole instance, not single files. They come from the most specific
policy without a path wherever one applies, and every mandatory policy limits them, even one for a few paths.

A policy stores complete settings. What the author left out takes the default, not the value of a policy above. Only
[discovery](#discovery) rules add up, so a policy limited to a path cannot have any. `quarantine` and `shutdown` are
refused with `noncompliance_unsupported` if the provider of an instance that the policy covers cannot carry them out.
Placement respects them too, and an instance whose provider lost the capability is flagged, as
`disconnected-operation.md` describes.

| Setting | Meaning | Default |
| --- | --- | --- |
| `mode` | What happens to the record of a change, defined in `change-governance.md` | `observe` |
| `drift` | What happens to the running file, defined in `change-governance.md` | `tolerate` |
| `toleranceMinutes` | How long a tolerated change may stay. Needs a `followUp` | No limit |
| `followUp` | `restore` or `escalate` when that time ends, or when a proposal is rejected | `escalate` |
| `destination` | `environment` writes at the application within the instance's environment. `application` writes for every environment | `environment` |
| `apply` | `manual`, or `live` to deploy published changes at once without a restart | `manual` |
| `settleSeconds` | How long a file must stay the same before its content is used | 3 |
| `volatile` | Key paths that never count as a change, each with a file pattern and a reason | None |
| `churn` | How many published changes of one path within how many minutes slow it down, and by how many minutes | 5 in 60, then 30 |
| `loss` | How many managed files, and which share of them, must disappear to suspend publication. Both must be reached | 5 and 50 % |
| `freshnessHours` | How long an agent may use the policy without confirmation | 24 |
| `noncompliance` | What an agent does once it has lacked current policy or journal space for some minutes | `continue` |
| `representation` | `patch`, or `file` to replace whole files even in formats with semantic patches | `patch` |
| `assets` | Whether changed binaries of managed assets are uploaded and treated like other changes | Off |
| `credentials` | `protect` withholds credentials, `adopt` turns them into secrets, as `sensitive-values.md` defines | `protect` |
| `discovery` | Ordered rules that list, leave out, or adopt unmanaged files by pattern, and say whether text content is collected | Off |

A workspace without a `loop` policy keeps the behaviour it had: drift is listed on the instance and nothing else
happens. The defaults above apply only to settings that an existing policy leaves out.

`disabled` stops Loop for the place. Deployment still backs up drifted files, because that protects data and is not
detection.

## Baselines and detection

The baseline of a file is the content that Runtime last wrote for the active release, which `deployment-integrity.md`
records as an ownership entry. Every promotion and restoration by Runtime moves the baseline, so its own writes never
count as changes. Only managed paths are compared. A path that is never captured, whatever a policy says, is below
`.runtime`, a link, or a special file. A managed asset is captured only with `assets`, as [binaries](#binaries)
describes.

The agent looks at the size and modification time of managed files every few seconds and reads only files where these
changed. It uses content after it has stayed the same for `settleSeconds` and a second reading gives the same digest.
Files that a panel provider holds are compared in the regular audit instead, because every reading is a remote request.

A change is compared by meaning in formats with semantic patches. A file that was only reformatted, or in which only
volatile keys changed, is not a change. Volatile keys are excluded one by one with a reason, never a whole file. A rule
that matches nothing in the file is reported as the diagnostic `volatile_unmatched`.

An application may write its own content back whenever the agent restores a file. If a file changes again within ten
minutes of its restoration, the agent waits before it restores the file again: 30 seconds at first, then twice as long
each time, up to an hour. The diagnostic `restore_contested` names the file meanwhile.

If the stored state of an instance is damaged, the agent reports `state_invalid` and restores nothing until it has
rebuilt the state from the active release. A changed release or policy also discards what was captured and compares
again. A deployment never discards a change that the server holds undecided: the file agrees again only because Runtime
replaced it, so the change stays and is merged with the newer source. A path settles without a decision only when
somebody else returned the file to the published content.

A missing file is recorded as `missing` after a minute, because replacing a file often deletes it first. Loop never
deletes a live file and never publishes a deletion by itself: a missing file leads to a proposal at most.

## Substitutions and secrets

While it renders a template, the agent records where each reference stood in the template, where its value stands in the
rendered file, and whether the value is secret. It records positions, never values. The live file is compared with the
rendered file:

- In a format with semantic patches, only changed keys are sent. An unchanged value that came from a substitution
  therefore never leaves the machine and keeps its reference in the source.
- In any other text, the lines that did not change are taken from the template with their references. Only changed lines
  are taken from the live file. If a value spans several lines, they count as one.

A patch applies to the template and not to the rendered file, so the values it expects are those of the template. Text
in new values, keys, and lines that would be read as a reference is escaped before the change leaves the machine.
Applying the result to the template and substituting the same values therefore gives the live content: equal by value
for a patch, and byte for byte otherwise. A file that is not a template keeps such text as it is, because no patch turns
a file into a template. Whoever stores the change must keep the template flag of the source.

A change in a format with semantic patches is sent as a whole file only if `representation` is `file`. If no patch can
express it otherwise, it is withheld as `unsupported_document`. Reasons are a YAML anchor or custom tag where the change
is, a key that occurs twice, and a template that is valid only once its values are in place, such as JSON with an
unquoted `${port}`. A live file that is not valid in its format is withheld as `malformed`.

A changed key or line that held a secret substitution is withheld with `secret_changed`. Independently of the positions,
the agent refuses to send any content that contains a secret value of the release, with `secret_present`, for example
because the application copied it to another key. It searches the text, what the text means once its escapes are
decoded, and every decoded key and value. Secrets of any length count, so a very short one withholds much that is
harmless. If a secret has several lines, each line of at least eight characters counts by itself.

A value that [detection](sensitive-values.md) recognises is withheld with `credential`. Withheld changes are reported by
path, key, and reason. They stay on the machine and never appear in a draft as they are. Where policy or a person allows
it, credentials reach the vault on the separate path in `sensitive-values.md`, and the draft receives a reference. Such
a change waits with the reason `credential_requested` until the agent has answered, for at most a minute. A person can
decide about each withheld credential, and about a value under `secret_changed`, by
[its key and the digest of the change](sensitive-values.md#decisions-about-one-credential). The file stays in place while
such a decision waits for the agent.

Content that is not text, exceeds 256 KiB, or belongs to an asset is withheld as `binary`, `too_large`, or `asset`. A
baseline or template above 1 MiB is `too_large` as well. A release that was prepared before positions were recorded has
no usable source for its rendered files, so their changes stay on the machine until the next release. The
diagnostic `source_missing` names them.

The digest of a live file is keyed, as `sensitive-values.md` describes, if the file contains a secret value or a
credential, or if the agent could not examine its content. The same applies to the digest of its baseline. Such digests
can be compared with each other on one machine only.

## Observations

`POST /agent/v1/observations` carries, for each instance, the release it was compared with, the placement, the policy
version, how many files are managed and missing, whether the live directory carries Runtime's identity marker, the
changes, and the paths that agree again. A change holds digests, first and latest time, a count, its origin, and either
a semantic patch, restored source content, or a reason for withholding. A missing asset also names its successor if a
[renamed version](#binaries) took its place.

The origin is `session` with the person who edited the file through Runtime, or `unknown`. An agent never guesses an
author.

The server examines received content again with `internal/sensitive` and the detection rules in force, because an agent
may be older than both. A credential that it finds is replaced by a reference before anything is stored. If it cannot be
separated from the rest, the change is stored as `withheld` without its content. A value that the release already
contains as plain text is left alone.

The content of a change is removed 30 days after its decision, and the record of a replaced one after 180 days.

The response acknowledges exactly the paths and digests that were stored. The agent keeps anything else and sends it
again. Repeating an observation changes only its latest time and count. The server ignores observations with an older
placement, and compares one made against an earlier release with that release.

## States of a change

A change is one path of one instance with one digest. Newer content for the path supersedes it. Each transition is
recorded once with its reason, audited, and published as an event.

| State | Meaning |
| --- | --- |
| `observed` | Recorded. Policy asks for nothing more |
| `pending` | Waiting to settle with the other changes of its application |
| `held` | Cannot be used yet. The reason says why, and Loop checks again when something relevant changes |
| `conflict` | Instances disagree, or the source changed the same place |
| `proposed` | Part of an open proposal |
| `published` | Part of a revision |
| `restored` | The agent replaced it with published content |
| `rejected` | A person or a rejected proposal turned it down |
| `kept` | A person chose to leave it in place |
| `withheld` | The agent did not send its content |
| `suppressed` | The path changes too often |
| `superseded` | Replaced by newer content, or the file agrees again |

People decide with `POST /workspaces/{workspaceId}/loop/decisions`, for any number of changes at once: `publish`,
`propose`, `restore`, `keep`, or `retry`. `publish` and `propose` use the caller's own permissions and pass the gate as
the caller. Every decision takes a reason. The content of a change needs `file.read`, and a [protected
path](change-governance.md) hides it as in a file session. Whoever may not read such a file cannot publish or propose it
either. What a policy lets Loop publish by itself is unaffected.

## Turning a change into configuration

Loop writes at the application, never at a group or the workspace, because a live edit of an inherited file says nothing
about other applications. In a format with semantic patches, a change amends the patch at the destination, as
[amending patches](#amending-patches) defines. Other text becomes a file.

The change is merged three ways, between the source of the release it was observed against, the current source, and the
live content. Different keys combine. If both sides changed the same place, the change is a `conflict` and no side wins.
If Loop has already published an earlier edit of the same file on the same instance, and no newer release has replaced it
there, that edit takes the place of the release in the comparison. Somebody can therefore keep editing a file, or take
back a part of an edit, before the next deployment.
A change that the source already contains is `published` with the revision that contains it, and no revision is created.

For a file that is gone, the entry at the destination is removed, which brings an inherited file back. If the destination
has no entry, an exclusion hides the inherited file for this application only.

A change to mandatory configuration of an ancestor is `held` with `mandatory_configuration`. A result that fails
validation is `held` with the violations. Independent changes continue.

The changes of one application and environment that have settled form one draft, authored by Loop with the people in the
origins as further authors. The revision records the origin `loop`, the instances, the base release, and the paths.

Where a policy asks for an approval, Loop proposes that draft. While the proposal is open, its changes and files stay
attached to the proposed draft, including after a direct publication of them was refused for the approval.

### Interrupted work

Writing a draft, publishing or proposing it, and recording the result are separate transactions. A server can stop, or
fail temporarily, between any two of them. What was committed by then is enough for any server to finish the work:

- **Trying to publish proposed content** moves it from the draft under review to an open draft. The content stays
  `proposed`, so the next reconciliation first returns it to the draft of its proposal and then applies whatever was
  decided about that proposal in the meantime. Only an open draft that was published keeps it.
- **A draft names only what it contains.** Before Loop writes a draft again, everything else leaves it. Publishing the
  draft therefore never marks a change or file as published that was not in it.
- **A proposal that already holds exactly the current content** is attached to that content without being written again,
  so its approvals still count.
- **A claim that expired** belonged to a server that stopped, and makes its target due. This also completes a person's
  decision whose draft was written, published, or proposed before the server stopped.
- **What a draft leaves undecided** is stored with the draft, in the same transaction: the keys that hold a credential
  or a contested value, by name only. Once the draft is published or proposed, any server can keep exactly these keys
  open. They stay withheld, and a person can still decide about each of them.
- **A decision about a credential** counts as carried out once its draft was published or proposed. If the proposal was
  rejected before the result was recorded, the decision is not repeated.
- **A draft written for a person's decision** is discarded if it was never used: it is still open, it never had a
  proposal, and its author has not edited it. Otherwise it belongs to its author and stays, while the change is free
  for another decision.
- **When a server starts, and every hour,** targets become due that hold `pending` changes or waiting files although
  nothing would look at them again. Earlier versions could leave such rows behind.

A reconciliation that fails for a reason unrelated to the changes is repeated after a minute, then after twice as long
each time, up to an hour. Each step confirms the claim in its own transaction, so several servers can recover the same
target without publishing or proposing anything twice.

## Amending patches

A live edit says something about the keys that changed and nothing about the rest of the file. Loop therefore stores
only those keys, through the same patches, resolution, validation, and conflict rules as an edit by a person. It has no
environment-specific files of its own, and it never stores a resolved file as an override in order to record an edit.

For each key that changed since the release, Loop compares the wanted value with the value the file would have without
the destination's own operation for that key:

| Wanted value | Operation at the destination |
| --- | --- |
| Equal to the inherited value | None. An existing operation is removed, so the key inherits again |
| Different, including an explicit null | `set` with that value |
| Absent, while the inherited file has the key | `remove` |
| Absent, and nothing is inherited | None. An existing operation is removed |

An absent key and a null value are different throughout. An empty mapping or list is a value of its own.

- **Unrelated operations stay exactly as they are.** This includes one that repeats the inherited value, because
  somebody may have fixed it deliberately. Only an operation for a key that the live edit changed can be found
  redundant.
- **An operation on a parent key is not split.** If the destination sets a whole mapping, the changed key is updated
  within that value. If the live edit replaces a mapping, operations beneath it are removed.
- **Lists keep inheriting where they can.** An added value becomes `append`. A change to one item of a list whose items
  have a unique `id`, `name`, or `key` becomes an operation with a `match` segment. Any other change replaces the list.
  Each form is used only if applying it gives exactly the wanted document.
- **The deciding layer is amended.** If the environment's patch of the same application already decides a key, that
  operation is amended even when the destination is `application`, because a change beneath it would have no effect. If
  a mandatory layer decides the key, the change is `held`.
- **An empty patch is removed** from the draft's scope as an entry, so the file inherits completely again.
- **A file entry at the destination** already replaces the inherited file on purpose. Its content is amended by the same
  operations, keeping comments and order.

Whole files are written in four cases only: the format has no semantic patches, the content is an asset, the destination
already has a file entry, or `representation` is `file`. If a change in a supported format cannot be expressed as
operations, for example because the file uses YAML anchors where the change is, it is `held` with
`unsupported_document`. It never becomes a whole-file override silently.

Published changes to other keys keep reaching the application, since the patch does not mention them. If the source and
the live file changed different keys, both apply. The conflict names the exact keys when they did not.

## Several instances

Instances of one application and environment share their configuration. Loop groups their changes by path:

- Instances that made the same change agree. The change is used once, and each instance is named on it.
- Instances whose file still matches the baseline take no part.
- Instances with different content for one path are a `conflict`. A person chooses one of them or restores all.

No instance is a publisher by position or time. The database allows one open draft of Loop for each application and
environment, so several servers cannot publish the same change twice.

## Safeguards

**Churn.** A path that reaches the churn limit is slowed down, not excluded: Loop publishes only its latest content,
once in each quiet time. Frequent editing by a person is normal work, so changes made in a file session never count. The
target's diagnostics name the keys that change most, so that somebody can review a `volatile` rule. Loop never adds one
itself and never excludes a whole file.

**Oscillation.** A path that repeatedly returns to content that Loop already published, without a person editing it, is
`suppressed` until it has been quiet. Two writers are then fighting over it. Suppression is visible and survives
restarts, and Loop afterwards uses the latest content.

**Loss.** If at least the configured number and share of an instance's managed files are missing, or its identity marker
is gone, Loop suspends the whole application in that environment. Losses add up over an hour, so a slow disappearance
counts too. The comparison uses the last healthy state, which a damaged one never replaces. While suspended, nothing of
the application is published, and the agent restores nothing. A person releases the suspension with a reason, once or
for good, and a verified deployment ends it as well.

An agent whose policy restores files does not put so many back by itself either, because the volume may be damaged or
only partly mounted. If both limits are reached when it looks, it restores nothing for the instance until the server has
judged the report, and therefore not while it is disconnected. Its mandate carries the limits, except while the server
knows of such a loss and has not suspended the application.

**Destruction.** A change that would remove more than half of the keys or lines of a file is `held` with `destructive`
even in `direct` mode, until a person decides.

## Binaries

Loop treats a binary, such as a plugin, as an asset. Content is uploaded to asset storage and verified there before
anything refers to it, so no draft names a file that cannot be deployed. The server asks for the upload of an exact path
and digest. The agent refuses if the file no longer matches, a policy no longer covers it, or it holds a secret value of
the release. An asset that storage already has is not uploaded again, and equal files of several instances are uploaded
once. Instances that hold different versions are a `conflict`, and nothing is uploaded before somebody has chosen one.

Loop requests an upload only for a change that it would publish or propose. In `observe` mode, the request follows from
a person's decision and is made with that person's permissions. The new version belongs to the asset that the
destination already refers to if the application owns that asset, and otherwise to one named after the file. Meanwhile,
the change is `held`, holds back no other file, and continues by itself:

| Reason | Meaning |
| --- | --- |
| `upload_pending` | The file is on its way to asset storage or is being examined there |
| `upload_failed` | The agent refused or lost the file, and the message says why. `retry` requests it again |
| `asset_too_large` | The file exceeds the limit of the installation |
| `credentials_detected` | The stored version holds credentials that somebody has to allow first, as `sensitive-values.md` describes |

An upload that Loop asked for is withdrawn when its change no longer needs it, for example because the policy changed or
the file returned to its published content. An upload that a person asked for is not.

Binaries are never merged. If the source and the live file both changed, the change is a `conflict`. An application may
hold a binary open, so a new version is never written while the application runs, whatever `apply` says. It is reported
as `restart_required` and applied by the next ordinary deployment.

Installing a new version often leaves a new file name, for example `plugin-1.1.jar` instead of `plugin-1.0.jar`. When a
managed asset is missing and an unmanaged file with the same name apart from its version appears in the same folder,
Loop treats both as one replacement and always proposes it, even in `direct` mode. Restoring only the old file would
leave two versions side by side, so the agent leaves both as they are while the policy lets Loop propose the replacement.
If several unmanaged files could be the successor, none is, and the old file counts as missing.

The server accepts a successor only in the same folder, under a path that no file of the release has, and with a name
that detection does not recognise as a credential. Permissions, protected paths, and validation apply to both paths.

## Rulings

The signed policy bundle also carries rulings: for one instance and path with an exact digest, `keep` or `restore`. An
open proposal gives `keep`, unless policy restores during review. A rejected proposal gives the follow-up of the policy.
A suspension gives `keep` for everything. A ruling never applies to content with another digest.

A proposal can be decided while Loop is comparing the changes in it with the source. Loop then leaves these changes and
files alone until the decision has been applied to them. The draft of a rejected proposal is open again, and would
otherwise be proposed a second time.

A ruling or suspension enters the bundle in the transaction that records it, so the agent never sees one that was undone.

`disconnected-operation.md` defines how the agent verifies the bundle and how age limits it.

## Applying published configuration

With `apply` set to `live`, every revision that changes an application's managed files is released and deployed within a
few seconds, whoever published it. The deployment passes the deployment gate, so it waits for an approval where a policy
requires one. It replaces files while the application keeps running and is therefore used only if the new release
differs from the active one in nothing but files and change hooks. An application that reads its files only on start has
to be told to read them again, for which `deployment-rollouts.md` describes change hooks.

Runtime compares the active release with the newest revision when either of them changes, and looks again at targets
that are waiting or blocked. Several revisions published in quick succession, or while a deployment is running, become
one deployment of the newest. Turning `live` on also applies revisions that were published since the last deployment.

The release and the deployment are created by the system under the name `Runtime Loop`, which holds no role. Its only
authority is the policy, which is read again in the transaction that creates them. A deployment always covers all
instances of an application in an environment, so a policy for a single instance cannot turn `live` on. When the policy
no longer applies, or the environment is archived, a deployment that still waits for approval is cancelled.

Every changed file must be covered by `live`. A file also counts as changed when a variable that its template uses has a
new value, including a new version of a secret. A new secret version is picked up by the next revision and never causes
a deployment by itself.

The target shows the outcome in `live`:

| State | Code | Meaning |
| --- | --- | --- |
| `current` | | The active release has everything that the newest revision contains |
| `applying` | | A live deployment is in progress |
| `waiting` | `release_missing` | The application has never been deployed here, which a person has to do once |
| `waiting` | `deployment_running` | Another deployment has to finish first |
| `waiting` | `approval_required` | The live deployment waits for approval |
| `waiting` | `instance_unavailable` | An instance is not placed, not reachable, not ready, busy, or on another release |
| `paused` | `deployment_succeeded`, `deployment_failed`, `deployment_cancelled` | A deployment that was requested when this configuration had already been published takes precedence |
| `blocked` | `restart_required` | The revision changes the workload, a variable it uses, or a binary, which `path` then names, or the application defines an `upgrade` procedure |
| `blocked` | `path_manual` | A changed file, named in `path`, is not covered by `live` |
| `blocked` | `agent_unsupported` | An agent is too old and would restart the application |
| `blocked` | `loop_suspended` | Loop is suspended after a [loss](#safeguards), so only an ordinary deployment applies changes |
| `blocked` | `release_invalid` | The configuration does not resolve |
| `blocked` | Code of the gate | A policy refuses the deployment |

A blocked revision creates neither a release nor a deployment, not even for the files that could have been replaced,
because a release is always applied whole. Entering this state is recorded in the audit log and announced as the event
`target.live_blocked`.

**Decisions of people come first.** Every deployment remembers the newest revision at the time it was requested. Live
application leaves the target alone until a later revision changes what the application would receive. A rollback to an
earlier release therefore stays in place, and a revision that failed, was cancelled, or was rejected is not tried again.
A later revision that changes only other applications does not end the pause. To continue without a new revision, deploy
the newest one.

**Formatting is not preserved.** When a published live edit comes back to the instance it was made on, a file that is
identical to the release byte for byte is not written, so its modification time stays the same. A file with the same
meaning but another formatting is replaced once, after a backup. Ownership and baselines compare digests, and only the
application's own parser could say whether two formattings mean the same to it.

## Discovery

Discovery lists files in the live directory that no release owns. Unlike the other settings, discovery rules add up:
those of the workspace come first, then those of each group, the application, and the instance, and the last rule that
matches a file decides it. A shared rule therefore covers a whole fleet, and one application can leave out its generated
files without repeating the rest. A mandatory policy's exclusions cannot be undone. No rule can include Runtime's own
files, or collect the content of files in which a database stores its data, and of session data. Settings for connecting
to a database are ordinary configuration.

A pattern compares whole paths. `*` stays within one segment, and `**` stands for any number of them, so `*.yml` covers
only the top folder and `**/*.yml` every folder. A rule that adopts files also collects their content.

The agent searches the patterns of the policy when the policy or release changes, once a day, and on request. It never
follows a link, enters only folders that a rule can reach, and gives way to an operation, after which it starts again. A
partial search is marked with the limit that ended it, and never removes files that an earlier one found.

| Limit | Value |
| --- | --- |
| Entries, folders, depth, and time of one search | 200,000, 20,000, 32, and two minutes |
| Files in one inventory | 5,000 |
| Encoded inventory | 3 MiB. Beyond it, files are listed without their text |
| Files read for a digest | 256 MiB each, 2 GiB in total |
| Files kept for an instance | 10,000 |
| Text kept for an instance | 8 MiB |

The agent reports path, size, digest, and kind. If policy collects content, it also sends text of at most 64 KiB, in
which every detected credential is replaced by a reference and named as a finding. If a finding cannot be separated from
the text, or a secret value of the release appears where detection expects none, the content is left out. Binary files,
larger files, logs, databases, and session data are listed with the reason. In a larger file, only the first 64 KiB are
examined for credentials. A folder that holds a game world is listed as one entry, and nothing inside it is examined.

The control plane judges every file again, with the detection policies in force, when it stores the file and when
somebody imports it. It withholds text in which it still finds a credential, since the agent may be older than its own
rules, and refuses an inventory of an earlier placement. Collected content is encrypted together
with its findings and expires seven days after a search last found it. Lists need `instance.read`. The text needs
`file.read` and `config.read` as well, and every reading is audited. The largest folders are listed for each instance,
so that a pattern can be corrected.

Dismissing a file is a decision about its path in the application and environment. It covers every instance, including
those added later, and stays until somebody takes it back.

Importing files creates or extends an ordinary draft, at the application or at any group or workspace above it where the
caller may write, for one environment or all. The result says how many other applications would receive each file.
Nothing is published by discovery. Text that looks like a reference is escaped, unless the caller imports the file as a
template, so a release contains exactly what was found. The agent takes ownership of the file when the deployment writes
it, and backs up the earlier content as for any unowned file.

Each file of a request is decided on its own. Files for the same place must have the same content, or all of them are
refused with `content_differs`. A path that the published configuration already has is refused with `path_managed`. A
file with credentials is refused with `credentials_detected` until its credentials have become secrets.

A binary can be imported as well, as a reference to an asset with the same digest. If there is none that the caller can
refer to, the import requests the content for an asset at the destination, named after the file, as `asset-storage.md`
describes. The result is `needs_upload`, and the file shows in `upload` whether the content is wanted, stored, or
failed. The caller imports the file again once it is stored. A new draft is created only when a file goes into it, and
dismissing the file ends its upload.

A path that a `protected` policy hides from the caller stays listed. Its text can be neither read nor imported, which is
refused with `path_protected`.

## Automatic adoption

A discovery rule with `adopt` imports new matching files without a person. It suits environments where people install
and configure things directly on the machine, such as development servers. The policy must be limited to an environment
or to one instance, so a rule for a whole workspace can never adopt files in production by accident. Whoever creates or
changes it needs `config.publish` there, as for a `direct` policy.

An adopted file goes to the destination of the `loop` policy that covers its path. `direct` publishes it and `proposal`
proposes it, through the same draft as other changes. Every other mode leaves it as a candidate, and so does any other
mode in a further environment that the file would reach through the destination `application`.

A binary, or a file too large to collect as text, is uploaded first, as for an import, and then placed as an asset. The
rule itself asks for that content, so the policy does not need `assets`. The examination of the stored version applies
before the file is published.

The adoption of a discovered file has a state of its own, beside the state of the file:

| State | Meaning |
| --- | --- |
| `waiting` | The file has not settled (`settling`), or its content is on its way to storage (`upload_pending`) |
| `held` | The file stays a candidate for the reason given, until a person decides or the reason no longer applies |
| `proposed` | The file is in Loop's proposal |
| `published` | The file is in a revision |
| `rejected` | A reviewer rejected the proposal. The same content is not proposed again |

A file that changed just before the search counts as settled when no other report has contradicted it for 90 seconds,
because the search looks at each file only once. A file is held if any of these applies:

| Code | Reason |
| --- | --- |
| `credentials_detected` | It holds a credential or a secret value of the release. `credentials: adopt` covers changes to managed files only, so a person imports such a file after creating its secrets |
| `content_withheld` | It is the storage file of a database, a log, session data, or part of a game world |
| `content_unavailable` | The machine could not read it, or its collected text has expired |
| `managed_before` | Somebody removed the path from the configuration, and it must not return |
| `path_managed` | The newest configuration has other content for the path, although no deployment has written it yet |
| `other_version` | It seems to be another version of an asset that the configuration holds under a different file name |
| `content_differs` | Instances of the application hold different content for the path |
| `too_many_files` | One search found more than 50 new files for the instance that policy would adopt, as after a new installation or with a mistaken pattern |
| `policy_mode` | The mode neither publishes nor proposes |
| `suspended` | Publication is suspended for the application after files went missing |

An upload or an examination that fails, and a publication that validation or the approval gate refuses, hold the file
with their own codes. A file with `too_many_files` stays held while its content is the same, even if later searches find
fewer, so that a large batch cannot arrive in portions.

Dismissing a path ends its adoption on every instance, and takes the file out of a proposal that is still open. Once
somebody returns it to the candidates, policy can adopt it again. A file that somebody imports into a draft of their own
belongs to that draft. Before publishing, Loop checks that each file is still the one from which the draft was made, and
prepares the draft again if it is not.
