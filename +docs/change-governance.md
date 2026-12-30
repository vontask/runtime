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
- [Emergency override](#emergency-override) - **Mandatory:** The only way past an unmet requirement.

## One gate

Every revision is created by one publication function, and every deployment by one deployment function. The dashboard,
API, CLI, MCP, Git integrations, Loop, and background work all call them. The function checks permissions, evaluates
policy, and writes the audit record in the transaction that commits the change. An origin such as `user`, `loop`, or
`git` is recorded, and never relaxes a check.

Replicas added to a target run its already authorised active release and need no new approval. Restoring the last known
good release after a failure needs none either. An operator's rollback is a deployment and passes the gate.

If policy or approval state cannot be read, the gate refuses. A lost connection never satisfies a requirement. Behaviour
while agents are disconnected is defined in `disconnected-operation.md`.

## Policies

A policy belongs to a scope and may be limited to an environment, an instance, or a path pattern. Every edit creates an
immutable policy version, and decisions record the versions they used.

| Kind | Controls |
| --- | --- |
| `publication` | Approvals needed before a configuration change becomes a revision |
| `deployment` | Approvals needed before a release is rolled out |
| `administration` | Approvals needed to change policies, grants, or audit settings |
| `loop` | How detected live changes are handled |

The most specific policy applies: application over group over workspace, then environment, instance, and path in that
order. A mandatory policy is a floor. A more specific policy may add reviewers, raise the approval count, or
enable separation of duties, but may not remove them. A mandatory `loop` policy fixes its mode and drift action, because
those modes have no single order of strictness. Weakening attempts fail with `mandatory_policy`.

A change touching several scopes, environments, or paths must meet the combined requirements of all of them. A shared
entry also takes the requirements of every application and environment it affects, so moving a value to an ancestor
cannot avoid a stricter descendant policy.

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
at the workspace root enables direct synchronisation everywhere.

Deployment never treats unapproved drift as approved. It follows the backup rules in `deployment-integrity.md`.

## Proposals

A proposal is a submitted draft with a reason and optional external ticket references. It is `open`, then `published`,
`rejected`, or `cancelled`. Readiness is calculated from its approvals and the current policies and is not stored
as a state that could go stale.

An approval names two digests:

- **Content.** Every change in the draft, including flags, selectors, and secret references.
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

Reviewing requires `proposal.review` at every scope the proposal changes. Losing that permission before publication
invalidates the approval. An external approval system uses a token granted that permission and appears as an
integration.

## Deployment approval

A deployment that needs approval is created as `awaiting_approval` and starts no operations. Its approval names the
release digest, target, and rollout settings. Changing any of them requires a new deployment. Requirements are checked
again when it starts and when an agent claims each of its operations. Approving a proposal never approves a deployment.

Promotion to another environment is a deployment of a release built for that environment, and takes that environment's
policy.

## Emergency override

An override requires `governance.override`, a reason, and an explicit request naming the unmet requirements. It applies
to one publication or deployment, is written to the audit log with those requirements, and raises an attention event. It
cannot bypass permissions, conflicts, validation, or auditing.
