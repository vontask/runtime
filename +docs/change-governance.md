# Change Governance

Governance decides whether a change may be published, deployed, or left running. Approval requirements are opt-in. A
workspace without policies needs no approvals, so anyone with permission publishes and deploys directly. Its actions are
still audited.

## Annotated Contents

- [One gate](#one-gate) - **Mandatory:** The paths every publication and deployment must take.
- [Policies](#policies) - **Mandatory:** Kinds, inheritance, and mandatory floors.
- [Loop policy](#loop-policy) - **Mandatory:** Capturing a live change is separate from letting it remain.
- [Proposals](#proposals) - **Mandatory:** What reviewers approve and when approval stops being valid.
- [Separation of duties](#separation-of-duties) - **Mandatory:** Who counts as the same person.
- [Deployment approval](#deployment-approval) - **Mandatory:** Why publication approval does not authorise a rollout.
- [Administrative changes](#administrative-changes) - **Mandatory:** Governing the rules themselves, and recovery from
  lock-out.
- [Emergency override](#emergency-override) - **Mandatory:** The only way past an unmet requirement.

## One gate

Every revision is created through a single publication path, and every deployment through a single deployment path. The
dashboard, API, CLI, MCP, Git integrations, Loop, and background work all use them. Both paths check permissions,
evaluate policy, and write the audit record in the transaction that commits the change. An origin such as `user`,
`loop`, or `git` is recorded, and never relaxes a check.

Replicas added to a target run its already authorised active release and need no new approval. Restoring the last known
good release after a failure needs none either. An operator's rollback is a deployment and passes the gate, and so does
the automatic rollback of a whole rollout. A rolling restart changes no release and does not.

A person with permission can also change a live file directly, which creates neither a revision nor a deployment. The
gate refuses that with `approval_required` if a deployment policy or a matching publication policy asks for approval.
`instance-sessions.md` defines the rest.

If policy or approval state cannot be read, the gate refuses with `policy_unavailable`. A lost connection never
satisfies a requirement. Behaviour while agents are disconnected is defined in `disconnected-operation.md`.

## Policies

A policy belongs to a scope and may be limited to an environment. A publication policy may also be limited to a path
pattern, which matches file paths, variable names, or `workload`, and a `loop` policy to one that matches file paths. `*` stays within one path segment and `**` spans any
number of them. Every edit creates an immutable policy version, and decisions record the versions they used.

| Kind | Controls |
| --- | --- |
| `publication` | Approvals needed before a configuration change becomes a revision |
| `deployment` | Approvals needed before a release is rolled out |
| `administration` | Approvals needed for [administrative changes](#administrative-changes) |
| `loop` | How detected live changes are handled |
| `detection` | What counts as a credential, in addition to built-in detection |
| `protected` | Access to a live file or directory, including its descendants |

Only a `loop` or `protected` policy can be limited to one instance. `loop-synchronisation.md` defines loop settings and
how they combine. `sensitive-values.md` does so for `detection`, whose policies add up instead of replacing each other.
None of these kinds asks for approvals, and changing one is an [administrative change](#administrative-changes) like any
other.

A `protected` policy always has a path, and may have a `volume` and a `note`. Like the scope, they stay as they are when
the policy changes. `instance-sessions.md#protected-paths` defines the pattern, which differs from the one above, and
how the rules are enforced. These policies are mandatory and take zero approvals. Every one that covers a path applies,
including those of a group that includes the instance. Access requires `secret.reveal` where the policy is held,
alongside the usual file permissions. Removing a policy requires both `policy.manage` and `secret.declassify` there.
A lookup of effective policies has no volume, so it reports a protected policy whenever its path matches in any.

| Setting | Effect |
| --- | --- |
| `approvals` | How many different people must approve. Zero asks for none |
| `reviewers` | Count only these members, who still need permission to review |
| `separateAuthors` | Ignore approvals from the authors |
| `separatePublisher` | Stop a person whose approval counts from carrying the change out |
| `mandatory` | Keep the policy as a floor beneath more specific ones |

The most specific policy applies: application over group over workspace, then instance, environment, and path in that
order. Of two path patterns, the longer is the more specific. A mandatory policy is a floor. A more specific policy may
add reviewers, raise the approval count, or enable separation of duties, but may not remove them. A mandatory `loop`
policy fixes its mode and drift action, because those modes have no single order of strictness. Weakening attempts fail
with `mandatory_policy`. A floor added above an existing weaker policy applies as well, because every applicable
mandatory policy must be met.

A change touching several scopes, environments, or paths must meet the combined requirements of all of them. A shared
entry also takes the requirements of every application and environment it affects, so moving a value to an ancestor
cannot avoid a stricter descendant policy.

Requirements are not merged into one rule. Each applicable policy version is a separate requirement and all of them must
be met, though one approval can count towards several. A change without an environment takes the policies of every
environment. A change that reaches an archived environment also takes the policies of every descendant there, because
restoring it would otherwise reveal content its policies never saw.

`GET /effective-policy` lists the policies covering a place and whether each applies as the most specific, applies as a
floor, or was replaced. For `loop` it also returns the combined settings.

## Loop policy

`mode` decides what happens to the record of a detected change:

| Mode | Detected change |
| --- | --- |
| `direct` | Published automatically, provided the publication policy requires no approval. Otherwise a proposal is opened |
| `proposal` | Always opened as a proposal |
| `observe` | Recorded as drift only |
| `authoritative` | Recorded as drift. The published content is restored |
| `disabled` | Not detected |

`drift` decides what happens to the running file until the change is approved:

| Action | Running file |
| --- | --- |
| `tolerate` | Left in place, optionally until a time limit |
| `restore` | Backed up and replaced with the published content. An open proposal keeps the detected content |
| `escalate` | Left in place and raised as an attention event |

A tolerated change needs a follow-up of `restore` or `escalate` when it has a time limit. Rejecting a proposal applies
the same action immediately. `authoritative` always restores. The default is `observe` with `tolerate`, and one policy
at the workspace root enables direct synchronisation everywhere. `loop-synchronisation.md` defines detection, safeguards,
and the way from a detected change to a draft.

Loop acts as `Runtime Loop`, a system principal without a role. In place of a permission it presents a mandate for one
application and environment, which the transaction that publishes compares with current policy: every changed path must
be `direct` for each instance it came from, and for every environment it reaches. Anything else is refused, and so is
any change while Loop is suspended. The people who edited the files are recorded as authors, so separation of duties
counts them. A change without a known author is recorded as `unknown`.

Deployment never treats unapproved drift as approved. It follows the backup rules in `deployment-integrity.md`.

## Proposals

A proposal is a submitted draft, or one [administrative change](#administrative-changes), with a reason and optional
external ticket references. It is `open`, then `published`, `rejected`, or `cancelled`. Readiness is calculated from its
approvals and the current policies and is not stored as a state that could go stale. It is calculated for the reader,
because `separatePublisher` depends on who publishes. It names the authors, so a client can tell people that a change is
their own before they try to approve it. A listing includes readiness only on request, because each open proposal has to
be calculated.

`GET /drafts/{draftId}/readiness` answers the same question for a draft before anyone submits it, so a client knows
whether publishing needs approval. It is a forecast. Only the gate decides, when the change is published.

A submitted draft cannot be edited and is published only through its proposal. Rejecting or cancelling the proposal
returns the draft to `open`. Submitting it again creates a new proposal that needs new approvals.

When a policy requires approval, a direct publication fails with `approval_required` and lists the requirements. An
approval that no applicable policy could count fails with `approval_not_counted`. Approving names the digests the
reviewer read and fails with `proposal_changed` if they no longer match.

An approval names two digests:

- **Content.** Every change in the draft, including flags, selectors, and secret references. A conversion counts with its
  direction and the exact secret version, and reviewers see both instead of a value.
- **Impact.** For each affected application, environment, and path, the resulting content digest. Paths include
  variables and the workload. A template also covers the variables it uses, so changing one of them changes its digest.
  Rotating a secret that an entry follows without naming a version does not.

An approval counts only while both still match. Editing the draft changes the first. A publication elsewhere that alters
the reviewed outcome changes the second. An unrelated publication changes neither. Publishing recalculates both, checks
conflicts and violations, and evaluates the current policy versions inside the publication transaction. A policy
tightened after approval therefore applies.

Invalidated approvals, rejections, comments, and overrides stay in the decision history. Reviewers can read what they
need to judge the affected paths, subject to the usual limits on secret values.

## Separation of duties

The authors of a proposal are everyone who added or edited a change in it and whoever submitted it. When a policy
requires separation, no author's approval counts. A token acts for the user who created it, so that user and all of
their tokens are one person. A person's approval counts once. A policy may also bar an approver from publishing.

A detected live change has an `unknown` author, reported by an agent. Whoever submits or edits it becomes an author.

Reviewing requires `proposal.review` at every scope and environment the proposal changes. Losing that permission,
leaving the workspace, or using a token that is later revoked or expires invalidates the approval.

An external approval system records its decision through the API with a token, and every rule above applies to it. Its
approval appears as the token's and counts as the approval of the user who created the token, so give the system a user
of its own. `event-webhooks.md` defines the events that announce a pending decision. No answer to a webhook is ever a
decision.

## Deployment approval

A deployment that needs approval is created as `awaiting_approval` and starts no operations. Its approval names the
release digest, target, and rollout settings. Changing any of them requires a new deployment. Requirements are checked
again when it starts and when an agent claims each of its operations. If they no longer hold, the deployment waits again
and its message names each approval that stopped counting, with the cause. `disconnected-operation.md` describes what
happens when an agent had already done the work. Approving a proposal never approves a deployment.

The last approval does not start the rollout. Someone with permission to deploy starts it, so they choose the moment.
Whoever requested the deployment is its author. Rejecting a waiting deployment cancels it.

Promotion to another environment is a deployment of a release built for that environment, and takes that environment's
policy.

## Administrative changes

An `administration` policy covers these changes at its scope, beneath it, and above it when they reach down to it:

- creating, editing, or deleting a policy of any kind;
- creating or deleting a grant, and removing a member with their grants;
- creating or deleting a group mapping;
- creating, changing, or deleting a delegated quota, whether it loosens or tightens the limit;
- changing the permissions of a custom role, wherever the role is held or mapped;
- changing audit retention, or restarting a broken audit log;
- changing how long releases and revisions keep their assets, how long backups are kept, or how long the
  data of moved instances is;
- handing external backups over to Runtime's retention;
- enabling, disabling, or deleting an audit destination;
- enabling, disabling, or deleting a webhook, and changing the events that an enabled one gets;
- enabling, disabling, redirecting, or deleting a [Git mirror](git-mirroring.md), and including
  allowed credentials in it;
- moving, archiving, restoring, or deleting a scope.

Without such a policy they are made directly, except that these changes of a scope always take every policy of any kind
above it, beneath it, and at the destination of a move. Any of them could otherwise leave a requirement behind.

A move also publishes a revision, so its approvals cover an impact as those of a draft do: what each application beneath
the scope would receive in each environment. A publication that alters this outcome invalidates them, and a violation
that appears in the meantime blocks the proposal. The approvals of a restoration cover the same impact. Those of an
archive or a deletion cover the scopes beneath it, so another application that is added there invalidates them.

Renames, new members without grants, tokens, holds, and archiving an environment are not covered. Neither are secret values and
the access to image registries, which decide how an approved release is fetched and not what it contains. A new token has no permission
until it receives a grant. Creating or deleting an unused role changes nobody's access and is not covered either. The
access that a provider's groups give at sign-in is not asked about again, because the mapping was.

A quota proposal also keeps what it concerns: the resource, the scope, the principal, and the limit it would replace.
While it is open, a reader sees the present limit, and the present usage with `policy.manage` at the scope. The scope
path is left out without `config.read` there. The principal is shown to that principal, and to readers with
`policy.manage` at the scope or `access.manage`. Others learn only whether it names a user or a token. The approval
covers the request and the limit it replaces, so changing or deleting the quota in the meantime invalidates it.

The proposal holds the request that the direct endpoint would take. Publishing it runs the same operation with the
publisher's own permissions, so approval never replaces a permission. Its approvals are bound to the request and what it
would change, and a policy that changed in the meantime fails with `policy_changed`.

### Recovering from a lock-out

An administration policy can become impossible to satisfy, for example when a sole administrator requires a second
approval or the named reviewers have left. An administrator with `governance.override` can then submit the change that
repairs the policy and override that proposal.

This works only while the workspace has too few people whose approval could count, whether or not they have approved.
Otherwise it fails with `approval_possible`. The same people usually hold `policy.manage` and `governance.override`, so
an unrestricted override would make administration policies meaningless. The recovery is audited and raises an attention
event like any other override.

## Emergency override

An override requires `governance.override` wherever the change applies, a reason, and an explicit request naming the
unmet requirements. A list that is not exact fails with `requirements_changed`. It applies to one publication or
deployment, is written to the audit log as `governance.overridden` with those requirements, and raises an
`attention.raised` event. It cannot bypass permissions, conflicts, validation, or auditing.

A publication is overridden through its proposal. Overriding a deployment starts it, and later checks honour the
override only for the policy versions it named. A policy tightened during the rollout therefore holds the rest of it.
