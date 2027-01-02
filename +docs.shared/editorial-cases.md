# Editorial Cases

Read the [Vontask homepage][home] and [Runtime product page][page] as a visitor deciding whether Runtime suits
their applications. Each case illustrates one possible edit under the [Editorial Standard](editorial-standard.md).
The cases from “Readiness” to “Proposal screenshot” use an [earlier edition][earlier] of the product page, and those
under “Cadence and terminology” are composed to isolate one habit each. Check the [Runtime roadmap][roadmap] and
implementation before reusing an example.

## Annotated Contents

- [Homepage](#homepage) - **Reference:** Product scope, deployment progress, and the first mention of an agent.
- [Configuration](#configuration) - **Reference:** How to divide one example between prose and an illustration.
- [Deployment](#deployment) - **Reference:** Connection requirements, recovery, and the limits of a workflow.
- [Review and audit](#review-and-audit) - **Reference:** Separate decisions, evidence, and accessible captions.
- [Cadence and terminology](#cadence-and-terminology) - **Reference:** Repeated shapes, availability, and internal names.

## Homepage

### Opening paragraph

> Vontask develops Runtime, an open-source, self-hosted platform for managing application configuration and
> deployments on your own infrastructure. Runtime records which scopes contributed to each setting as well as the
> release each instance is running, so you can trace both where a value came from and what is deployed where.

Under “Deploy applications with configuration you can trace”, the second sentence repeats the headline, introduces
“scopes” without explanation, and anticipates the rollout illustration further down the page. “Self-hosted” and
“on your own infrastructure” do much the same work here. The introduction can be as short as this.

> Vontask develops Runtime, a self-hosted platform for managing application configuration and deployments.

The diagram can then demonstrate how to trace a setting. A link to the source and licence can establish the terms
of reuse. Keep the pre-release warning visible wherever someone might decide to try the software.

### Deployment progress

> Deploy a configuration change and the dashboard follows each instance as it moves to the new release.

The opening sounds like an instruction to start a deployment. The dashboard becomes the subject, but “follows”
leaves the reader guessing which details are visible. Beside the sample rollout, describe the information available.

> During a rollout, you can see which instances are ready on the new release and which are still waiting to start.

The screenshot’s text alternative can give the specific states in the example, including the instance waiting
for its port. The visible caption can identify the data as illustrative.

### First mention of an agent

The next sentence begins with this claim, shortened here to its first clause.

> The agent on each machine installs the release.

Even “the Runtime agent” could mean an AI agent. Installation details interrupt the account of rollout progress,
so omit the clause here. When introducing the network requirements on the product page, establish the term in
context.

> A background service called an agent runs on each managed machine. It installs releases and reports the state
> of each application instance to the Runtime server.

The network diagram can now use “agent” without a second definition.

## Configuration

### One feature in several places

> Define configuration once and override only what differs

The section explains how Northreach inherits a file from the Survival group. A diagram illustrates the same
relationship, the dashboard capture shows the contributing settings, and the verified feature list returns to
“Configuration inheritance across groups and environments, with the origin of every value recorded”.

The repetition makes it harder to find the consequence of an override. Keep the heading and give the example
room to answer a question the diagram alone cannot settle. What happens when the shared file changes later?

> Northreach inherits `config/server.yaml` from the Survival group. For a weekend event, the player limit
> is overridden for Northreach alone. Later changes to the other settings in the shared file still apply.

Use the diagram to identify the original file and the override, with the same information in its text alternative.
If the capture adds a way to inspect the result, caption it “Resolved configuration for Northreach, using sample
data”. Otherwise omit it. Link to the roadmap for verification status and to the configuration guide for precedence
and mandatory settings. Drop the duplicate feature entry.

## Deployment

### Connection requirements

> Deploy releases without inbound access

The heading could be read as a claim about application traffic. Once the agent has been introduced, the network
requirement can be stated precisely.

> Each agent connects to the Runtime server over HTTPS. No inbound connection from the server to the managed
> machine is required.

The active clause identifies which end initiates the connection. The passive clause states the firewall requirement
without naming the server as the actor again. Preserve the direction of the connection in the diagram’s text alternative.

### Scope of a workflow

> Stop the running application, unless it is configured for live updates, so that it never reads files from two
> releases at once.

In a general account of deployment, the imperative assigns the step to the operator and assumes control over the
running process. The distinction between the two supported workflows matters more here than the installation steps.

> Runtime can manage Docker containers or deploy files for applications managed by another system. In the latter
> case, stopping the application remains the responsibility of that system.

Keep the installation sequence in a guide that identifies which workflow it covers.

### Readiness

> If the check doesn’t pass in time, the agent promotes the last good release and starts that.

**Alternative**

If an instance fails its readiness check, the last known good release is restored if one
is available. A failed first deployment leaves the instance stopped.

“Promotes the last good release and starts that” spells out the mechanics of rollback in awkward conversational
terms and assumes a previous release exists. Where space is limited, the condition can be stated alongside the
rollback capability, with first deployment covered in the linked guide. Avoid promising rollback of an entire
rollout on the strength of recovery for one instance.

### File ownership

> Runtime only replaces or deletes files that belong to a release. Databases, logs, and game worlds stay where they are.

**Alternative**

During deployment, files outside both the outgoing and incoming releases are left untouched.
If a new release takes over an existing path with different content, Runtime backs up the live file before
replacing it.

“Stay where they are” sounds reassuring but obscures the condition for preservation. Ownership depends on the
path, regardless of file type. A guide about persistent data could instead recommend
keeping database files outside release-managed paths. The deployment guide can explain backup limits and how
local edits are handled.

## Review and audit

### Approval requirements

> A policy can require reviewers for a change, a deployment, or both, and can stop people approving their own work.
> An approval counts only for the exact change the reviewer saw.

**Alternative**

Approval to publish a configuration change does not authorise its deployment. You can configure
separate review requirements for each decision and exclude the authors’ own approvals.

“A policy can require … and can stop” gives the policy artificial agency. The awkward coordination also obscures
the distinction between when review is required and whose approval counts. For a reviewer, the more useful example
might be a proposal that needs fresh approval because another publication changed its impact, even though the
proposed edits stayed the same.

### Emergency access

> Someone with permission can override a policy in an emergency, and the override is recorded. Audit records are
> chained and signed, so you can check whether one was altered or removed.

**Alternative**

An authorised operator requesting an emergency override must give a reason and identify the unmet
requirements. The override is recorded in the audit log.

“Someone with permission” is vague, and the abrupt switch from an override to signature verification leaves the
reader wondering what the audit record actually contains. A section on audit integrity could explain the hash
chain and signed checkpoints, including when an independently retained checkpoint is needed to detect a
rollback. Signing each record individually would be a different claim.

### Proposal screenshot

> A proposal with the approvals it needs, shown with sample data.

**Alternative**

In this sample workspace, reviewers have approved an increase in the player limit from 200 to 260.

The caption narrates the obvious by repeating the approval status while omitting what the reviewers approved. If
the alternative text already describes the change and its readiness for publication, a shorter visible caption
identifying the sample data is equally reasonable. Approval alone does not establish that the change is live.

## Cadence and terminology

### A list with one shape

> - **Backups.** Runtime backs up each instance, so you can recover from mistakes.
> - **Schedules.** Runtime runs tasks on a schedule, so you can automate maintenance.
> - **Permissions.** Runtime checks every action, so you can delegate safely.

**Alternative**

> - **Backups.** Scheduled or manual, with the option to restore a single file.
> - **Schedules.** Restart, back up, or run a command at a set time in the time zone you choose.
> - **Permissions.** Grant access to one instance, such as its console without its files.

Each original entry is defensible alone. Together they repeat the subject, the connective, and a benefit that the
heading already implies. Replacing “so you can” with three different connectives would hide the repetition without
adding anything. The edit gives each entry the detail that distinguishes it, after which the shared opening has
nothing left to do. The entries remain parallel because readers compare them.

### An explanation that explains itself

> Deployments are atomic. This means that files are never half-updated. Instead of copying files one by one, the agent
> prepares them first. This ensures that your application always starts correctly.

**Alternative**

> New files are prepared beside the running ones and swapped in once all of them have been verified. An interrupted
> deployment therefore leaves the previous version in place.

“This means”, “instead of”, and “this ensures” hold up a paragraph with one fact in it. The closing promise is also
false, because an application can still fail to start with a complete set of files. The edit describes the mechanism
once and gives the consequence that follows from it. “Atomic” can return wherever the exact guarantee is being
specified.

### Limits that mention today

> Today, Runtime manages Docker containers. Kubernetes is not supported today. There is no way to import a Compose
> file today.

**Alternative**

> Runtime manages Docker containers. Kubernetes is not supported, and Compose files cannot be imported yet.

Only the Compose importer is planned in this example. Giving Kubernetes a “yet” would have announced a feature that
nobody has agreed to build, so its limit is stated without one. The first sentence describes the product and needs no date.

### Internal names in an interface

> Resolved payload differs from observed state. Reconcile scope to converge.

**Alternative**

> This server’s files have changed since the last deployment. Review the differences, then keep the live version or
> deploy the saved configuration again.

The original is accurate to someone who knows the data model. An operator has to translate four terms before finding
out that files were edited on the server. The edit names the event and the two available choices, and says nothing
that an experienced administrator would find condescending. “Drift” could be used once the interface has introduced
it beside this kind of explanation.

[page]: https://github.com/vontask/web/blob/dfba85ebd5628b9b147878794dffc20ba238a987/src/pages/runtime/index.astro
[home]: https://github.com/vontask/web/blob/dfba85ebd5628b9b147878794dffc20ba238a987/src/pages/index.astro
[earlier]: https://github.com/vontask/web/blob/417077176145e6fa3c303294d6458a8e86bdb628/src/pages/runtime/index.astro
[roadmap]: https://github.com/vontask/runtime/blob/86fe8367b85f23f9f033ada2fb9ab30a381dc275/ROADMAP.md
