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
- [Several instances](#several-instances) - **Mandatory:** Agreement, divergence, and publishers.
- [Safeguards](#safeguards) - **Mandatory:** Churn, oscillation, and large losses.
- [Rulings](#rulings) - **Mandatory:** How decisions return to the agent.
- [Applying published configuration](#applying-published-configuration) - **Mandatory:** Live deployment without a
  restart.
- [Discovery](#discovery) - **Mandatory:** Finding files that Runtime does not manage, and adopting them.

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
freshness limit or a weaker action for noncompliance. Weakening a mandatory policy fails with `mandatory_policy`.

| Setting | Meaning | Default |
| --- | --- | --- |
| `mode` | What happens to the record of a change, defined in `change-governance.md` | `observe` |
| `drift` | What happens to the running file, defined in `change-governance.md` | `tolerate` |
| `toleranceMinutes` | How long a tolerated change may stay. Needs a `followUp` | No limit |
| `followUp` | `restore` or `escalate` when that time ends, or when a proposal is rejected | `escalate` |
| `destination` | `environment` writes at the application within the instance's environment. `application` writes for every environment | `environment` |
| `apply` | `manual`, or `live` to deploy published changes at once without a restart | `manual` |
| `settleSeconds` | How long a file must stay the same before its content is used | 10 |
| `volatile` | Key paths that never count as a change, each with a file pattern and a reason | None |
| `churn` | How many published changes of one path within how many minutes suppress it, and for how long it must be quiet | 5 in 60, quiet for 30 |
| `loss` | How many managed files, and which share of them, must disappear to suspend publication. Both must be reached | 5 and 50 % |
| `freshnessHours` | How long an agent may use the policy without confirmation | 24 |
| `noncompliance` | What an agent does once it has lacked current policy or journal space for some minutes | `continue` |
| `discovery` | Patterns to search for unmanaged files, patterns to leave out, and whether text content is collected | Off |

A workspace without a `loop` policy keeps the behaviour it had: drift is listed on the instance and nothing else happens.
The defaults above apply only to settings that an existing policy leaves out.

`disabled` stops Loop for the place. Deployment still backs up drifted files, because that protects data and is not
detection.

## Baselines and detection

The baseline of a file is the content that Runtime last wrote for the active release, which `deployment-integrity.md`
records as an ownership entry. Every promotion and restoration by Runtime moves the baseline, so its own writes never
count as changes. Only managed paths are compared. A path that is never captured, whatever a policy says, is below
`.runtime`, a link, a special file, or an asset.

The agent looks at the size and modification time of managed files every few seconds and reads only files where these
changed. It uses content after it has stayed the same for `settleSeconds` and a second reading gives the same digest.
Files that a panel provider holds are compared in the regular audit instead, because every reading is a remote request.

A change is compared by meaning in formats with semantic patches. A file that was only reformatted, or in which only
volatile keys changed, is not a change. Volatile keys are excluded one by one with a reason, never a whole file. A rule
that matches nothing in the file is reported as a diagnostic.

If the stored state of an instance is damaged, the agent reports `state_invalid` and restores nothing until it has
rebuilt the state from the active release. A changed release or policy also discards what was captured and compares
again.

A missing file is recorded as `missing`. Loop never deletes a live file and never publishes a deletion by itself: a
missing file leads to a proposal at most.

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

A structured file is compared by lines as well if no patch can express the change, for example because the template is
valid only once its values are in place, or because a YAML anchor changed. In the second case, volatile keys cannot be
left out. A live file that no longer parses although its baseline does is withheld as `malformed`.

A changed key or line that held a secret substitution is withheld with `secret_changed`. Independently of the positions,
the agent refuses to send any content that contains a secret value of the release, with `secret_present`, for example
because the application copied it to another key. It searches the text, what the text means once its escapes are
decoded, and every decoded key and value. Secrets of any length count, so a very short one withholds much that is
harmless. If a secret has several lines, each line of at least eight characters counts by itself. Withheld changes are
reported by path, key, and reason. They stay on the machine, can only be restored or tolerated, and never appear in a
draft.

Content that is not text, exceeds 256 KiB, or belongs to an asset is withheld as `binary`, `too_large`, or `asset`. A
baseline or template above 1 MiB is `too_large` as well. A release that was prepared before positions were recorded has
no usable source for its rendered files, so their changes stay on the machine until the next release.

## Observations

`POST /agent/v1/observations` carries, for each instance, the release it was compared with, the placement, the policy
version, how many files are managed and missing, whether the live directory carries Runtime's identity marker, the changes,
and the paths that agree again. A change holds digests, first and latest time, a count, its origin, and either a semantic
patch, restored source content, or a reason for withholding.

The origin is `session` with the person who edited the file through Runtime, or `unknown`. An agent never guesses an
author.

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
the caller. Every decision takes a reason.

## Turning a change into configuration

Loop writes at the application, never at a group or the workspace, because a live edit of an inherited file says nothing
about other applications. At the destination, a change to a format with semantic patches becomes or extends a patch. Other
text becomes a file. If the destination itself already owns the file, its content is updated instead.

The change is merged three ways, between the source of the release it was observed against, the current source, and the
live content. Different keys combine. If both sides changed the same place, the change is a `conflict` and no side wins.
A change that the source already contains is `published` with the revision that contains it, and no revision is created.

A change to mandatory configuration of an ancestor is `held` with `mandatory_configuration`. A result that fails
validation is `held` with the violations. Independent changes continue.

The changes of one application and environment that have settled form one draft, authored by Loop with the people in the
origins as further authors. The revision records the origin `loop`, the instances, the base release, and the paths.

## Several instances

Instances of one application and environment share their configuration. Loop groups their changes by path:

- Instances that made the same change agree. The change is used once, and each instance is named on it.
- Instances whose file still matches the baseline take no part.
- Instances with different content for one path are a `conflict`. A person chooses one of them or restores all.

No instance is a publisher by position or time. The database allows one open draft of Loop for each application and
environment, so several servers cannot publish the same change twice.

## Safeguards

**Churn.** When a path reaches the churn limit, or returns to content that Loop published before within the same window,
it is `suppressed`. Suppression is visible, survives restarts, and ends after the quiet time. Loop then uses the latest
content.

**Loss.** If at least the configured number and share of an instance's managed files are missing, or its identity marker is
gone, Loop suspends the whole application in that environment. Losses add up over an hour, so a slow disappearance counts
too. The comparison uses the last healthy state, which a damaged one never replaces. While suspended, nothing of the
application is published, and the agent restores nothing. A person releases the suspension with a reason, once or for
good, and a verified deployment ends it as well.

**Destruction.** A change that would remove more than half of the keys or lines of a file is `held` with `destructive`
even in `direct` mode, until a person decides.

## Rulings

The signed policy bundle also carries rulings: for one instance and path with an exact digest, `keep` or `restore`. An
open proposal gives `keep`, unless policy restores during review. A rejected proposal gives the follow-up of the policy. A
suspension gives `keep` for everything. A ruling never applies to content with another digest.

`disconnected-operation.md` defines how the agent verifies the bundle and how age limits it.

## Applying published configuration

With `apply` set to `live`, every revision that changes an application's managed files is released and deployed at once,
whoever published it. The deployment passes the deployment gate. It replaces files while the application keeps running,
so it is used only if the new release differs from the active one in nothing but files. Any other difference waits for an
ordinary deployment and is reported as `restart_required`. An application that reads its files only on start needs a
lifecycle hook to reload them.

## Discovery

Discovery lists files in the live directory that no release owns. The agent searches the patterns of the policy when the
policy or release changes, once a day, and on request. A search is bounded in files, folders, time, and bytes. A partial
search is marked as such, and never removes files that an earlier one found.

The agent reports path, size, digest, and kind. If policy collects content, it also sends text of at most 64 KiB, unless
the file looks like it holds credentials. Binary files, larger files, logs, databases, and session data are listed with
the reason for leaving their content out. Collected content is encrypted, needs `file.read` as well as `config.read`, and
expires after seven days. The largest folders are listed for each instance, so that a pattern can be corrected.

Importing files creates or extends an ordinary draft. Nothing is published by discovery. The agent takes ownership of the
file when the deployment writes it, and backs up the earlier content as for any unowned file.
