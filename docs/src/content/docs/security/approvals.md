---
title: Approvals
description: Requiring a second person for publications, deployments, and administration, and what to do when nobody can approve.
status: experimental
sidebar:
    order: 5
---

Without policies, everybody with the right permission publishes and deploys directly. That suits a person working alone.
Once several people share a production environment, you may want somebody else to look at a change first. An approval
policy requires this for a place, and Runtime then enforces it on every path, whether the change comes from the
dashboard, the client, the API, Git, or a file that was edited on a machine.

## Requiring an approval

```cli
runtime policy create --kind publication --scope storefront --env production --approvals 1
```

There are three kinds, and they are independent of each other:

| Kind | Needs approval |
| --- | --- |
| `publication` | Publishing a change of configuration. `--path 'config/**'` limits it to certain files or variables |
| `deployment` | Rolling out a release |
| `administration` | Changing policies, grants, mapped groups, quotas, retention, or webhooks, and moving or deleting groups and applications |

Approving a publication does not approve the deployment that follows, because the two answer different questions:
whether the content is right, and whether this is the time to run it. Most teams begin with `publication` for
production, and add `deployment` where the moment matters.

Under an `administration` policy, creating, changing, or deleting a quota is proposed like any other administrative
change. The dashboard offers to request approval when you try it. In the CLI, describe the change in a file, such as
`quota.yaml`:

```yaml
action: quota.update
resourceId: <quota-id>
quotaUpdate: {limit: 20}
```

Then ask for approval:

```cli
runtime proposal request -f quota.yaml --reason "The release needs more instances"
```

Further options decide who counts:

| Option | Effect |
| --- | --- |
| `--approvals 2` | Two different people must approve |
| `--reviewer bo@example.com` | Only the people named count. They still need permission to review |
| `--separate-authors` | Authors cannot approve their own change. This is the default, and `--separate-authors=false` turns it off |
| `--separate-publisher` | Whoever approved cannot carry the change out as well |
| `--mandatory` | More specific policies may add to the requirement, but not weaken it |

For each place, the most specific policy applies: one on an application before one on its group, and one for an
environment before one for all. Mandatory policies apply in addition. A change that touches several places has to meet
the requirements of all of them, and a shared value also takes those of every application it reaches. Nobody can avoid
the policy of an application by changing the value one level higher.

`runtime policy explain storefront/web --env production` shows which of the policies for publications apply to a place,
and which were replaced. Add `--kind deployment` for the others.

## Getting a change approved

When a policy asks for approval, publishing a draft directly is refused with `approval_required`. Submit it instead,
with a reason that lets the reviewer judge the change:

```cli
runtime proposal submit "Raise the limits" --reason "Two outages this week ran out of memory" --ticket OPS-214
```

In the dashboard, **Changes**, then **Drafts and history**, lists the change requests that are open, with what each still needs.

A reviewer needs the permission `proposal.review` everywhere the change applies. In the dashboard they see the
difference and its effect on every application, and choose **Approve**. With the client they read the change request first,
and then name the two digests that it shows:

```sh
runtime proposal get <proposal-id>
runtime proposal approve <proposal-id> --content <digest> --impact <digest>
```

The digests stand for exactly what was reviewed: the content of the change and its result in each application. If
somebody edits the draft, or another publication alters the result, the approval no longer counts and the change request needs
a new one. An unrelated publication does not affect it. This is why an approval can be given early without becoming a
blank cheque.

An approval also stops counting when the reviewer leaves the workspace or loses the permission, or when the token they
used is revoked.

Once the change request is approved, somebody with permission to publish runs `runtime proposal publish <proposal-id>`.
Rejecting it reopens the draft for more work, and submitting it again begins a new round.

## Getting a deployment approved

With a `deployment` policy, `runtime deploy` creates a deployment that waits in the state `awaiting_approval` and
touches nothing. A reviewer uses `runtime deployment approval` to see what it covers, and `runtime deployment approve`
to approve it. Afterwards somebody with permission to deploy starts it, and so chooses the moment:

```sh
runtime deployment start <deployment-id>
```

The approval is checked again whenever an agent takes up a part of the work. If it has stopped counting in the meantime,
for example because a reviewer was removed during a long rollout, the rest of the deployment waits, and its message
names the approval and the reason.

Going back after a failure needs no approval if the agent restores the previous release by itself. A rollback that
somebody starts is a deployment like any other.

## Changing a file directly

Somebody with `file.write` can change a file on a machine without publishing anything. Where a publication or deployment
policy applies, Runtime refuses this with `approval_required`, since it would otherwise be the easiest way around the
policy. Edits made on the machine itself cannot be refused, and [Live changes](/docs/runtime/loop) decides what happens to them.

## When it cannot wait

Someone with `governance.override` can carry out one change without the missing approvals. By default that is the role
`admin`. The command names every requirement that is being passed over, in the form in which the refusal lists it:

```sh
runtime deployment override <deployment-id> --requirement <policy-id>@1 \
  --reason "The shop is down and Bo cannot be reached"
```

`runtime proposal override` does the same for a publication. The override is recorded with its reason, and it applies to
this change only. It does not bypass permissions, conflicts, or validation. Look at the overrides of the past months now
and then. If there are many, the policy does not fit how you work.

## When nobody can approve

An `administration` policy protects the policies themselves, and can therefore lock you out: a single administrator who
requires a second approval cannot remove that requirement again. The way back is a proposal and an override:

```sh
echo '{action: policy.delete, resourceId: <policy-id>}' | \
  runtime proposal request -f - --reason "There is only one administrator"
runtime proposal override <proposal-id> --requirement <policy-id>@1 \
  --reason "There is only one administrator"
```

For administrative changes this works only while the workspace has too few people who could approve. Otherwise it is
refused with `approval_possible`, because administrators could pass over their own rules at any time. Add a second
reviewer before you create such a policy.

## Approvals from another system

An external system, for example your change management, can take part as a reviewer. Give it a token with permission to
review, and have it created by an account that belongs to the system. Its approval counts as the approval of that
account. [Webhooks](/docs/runtime/integrations/webhooks) tell the system when a change is waiting.
