# Editorial Cases

Version 1.1 follows the [Runtime page][page] and its shared components in reading order, with the [homepage][home]
as context. Each case starts with original wording followed by one acceptable treatment. Read the alternatives
together before judging a new draft. An equally good page could organise the material around a single deployment
or give more space to a particular operational constraint.

These examples illustrate the [Editorial Standard](editorial-standard.md). They are neither approved product copy
nor a live feature list. Check claims against the published [roadmap][roadmap], [README][readme], and relevant
[contracts][guides] before reuse. The links pin the source material for this edition.

## Annotated Contents

- [First impressions](#first-impressions) - **Reference:** Organisation, product, previews, and release status.
- [Configuration](#configuration) - **Reference:** Inheritance, publication, and the example workspace.
- [Deployment](#deployment) - **Reference:** Network access, recovery, and file ownership.
- [Review and audit](#review-and-audit) - **Reference:** Approval scope, overrides, and screenshot context.
- [Product boundaries](#product-boundaries) - **Reference:** Availability, architecture, and licensing.

## First impressions

### Organisation and product

> Know what’s running, and why.
>
> Vontask makes Runtime, an open-source platform for deploying applications to machines you already have.

**Alternative**

Vontask develops Runtime, an open-source platform for managing application deployments on your
own infrastructure.

The strained pause before “and why” promises an explanation without saying whether it concerns an incident, a
scheduling decision, or the origin of a setting. If the diagram leads, its caption could explain how a
particular setting was inherited, leaving the product link to introduce deployments.

### Product introduction and link preview

> Deploy applications to machines you already have.
>
> A control plane keeps each application’s configuration, releases, and history. Agents install the releases and
> report what is running.

**Alternative**

With Vontask Runtime, you can manage configuration centrally and track which release is running
on each application instance. An agent on each host installs releases and reports the state of its instances.

The clipped account of what each component does introduces the control plane before readers know what they can
manage. A headline about self-hosted deployment could carry that context instead. The search description needs
the product category even in isolation. If the social image reproduces the headline, update the image and its
alternative together. “Source on GitHub” and “Roadmap” already identify distinct destinations.

### Application screenshot

> An application page in the Runtime dashboard. It wants three instances on release r48 and has one ready, with
> the other two moving from r46 to r48.

**Alternative**

One of the three instances is ready on r48. The other two are being upgraded from r46.

The application has a configured target, whereas “it wants” gives the page an intention. This alternative conveys
the discrepancy to someone who cannot see the screenshot. A caption such as “Rollout in progress with sample data”
can identify the illustration. If the release numbers are immaterial, the alternative could focus on progress alone.

### Release warning

> Runtime is pre-release software. Don’t use it in production. Interfaces and stored data can change without a
> migration, and nothing has been released yet.

**Alternative**

Runtime is pre-release software. Do not use it in production. Interfaces and stored data may
change without a migration.

The final “and” tacks a comment about availability onto a warning about incompatible changes. Whether a build is
available is a separate question best answered beside the download or repository link. A release guide could
cover both in more detail.

## Configuration

### Inheritance

> Set a value once, then change it only where it differs
>
> Settings can belong to the workspace, a group, or an application, and can vary by environment. The most specific
> one applies. A patch changes single values in a YAML, JSON, TOML, or properties file and leaves the rest inherited.

**Alternative**

Applications that share a configuration file can inherit it from their group. If one application
needs a different timeout, you can override that value without maintaining a separate copy of the file. Changes to
the other inherited settings still apply.

The opening compresses scope and environment into one sentence before explaining inheritance. “The most specific
one applies” oversimplifies precedence, then the abrupt switch to patch formats reads like a specification. A
compatibility comparison could also name YAML, JSON, TOML, and properties. A guide to precedence needs the finer
distinction in Configuration Resolution. An application’s general setting can take precedence over a group’s
environment-specific setting, while a mandatory entry cannot be overridden by a descendant.

### Diagram and caption

> Scopes run from general to specific. The outlined mark is a file that Survival provides and Northreach patches.
>
> Each file and variable lists the scopes that set it. Shown with sample data.

**Alternative**

In this sample workspace, Northreach inherits `config/server.yaml` from the Survival group.
The outline marks the original file, before the overrides for Northreach are applied.

“Each file and variable lists” gives the data artificial agency. It is the dashboard that displays the sources.
Keep the accessible indicators for inherited and patched values. Beside the separate screenshot, “Configuration
sources in the dashboard, using sample data” may suffice. If the distinction matters, explain that a file can
have several contributing entries whereas a variable shows the winning definition. The source information need
not be embedded in either.

### Publication

> Publishing a draft is all or nothing. Each release has a digest, and building it again gives the same one.

**Alternative**

Before a draft is published, you can see which applications it would affect. All the changes in
the draft are published atomically.

“All or nothing” talks around atomic publication. The next sentence joins two implementation facts with “and”
without explaining what must stay the same for a release to be reproducible. A reproducibility section could instead
explain that the same revision and target produce the same manifest digest. Atomic publication says nothing about
whether multiple files on a host are replaced simultaneously.

## Deployment

### Connectivity

> Agents open every connection
>
> The control plane never connects to your machines, so they need no inbound port for it. Each agent asks for work
> over HTTPS. Applications keep running while the control plane is unavailable.

**Alternative**

Runtime agents connect to the control plane over outbound HTTPS, so managed hosts need no
inbound access from the control plane.

Forcing the heading into active voice shifts attention from connection direction to who opens every connection,
which could include application traffic. “Asks for work” gives a conversational account of polling where the
direction of access matters more. A heading such as “Outbound agent connections” could carry the distinction if
the accompanying diagram identifies both endpoints. Its text alternative should convey the direction even
without the arrows. The legend can retain the names of the components. Availability belongs with failure
behaviour, where it is worth explaining that running applications continue during a control plane outage.

### Installation and recovery

> Stage / Stop / Promote / Start / Ready
>
> Replace the files that differ. A journal lets the agent finish after a crash.

**Alternative**

If the agent crashes while replacing files, it uses the deployment journal on restart to recover
the interrupted promotion.

The list presents a specification as instructions for the operator. “A journal lets the agent finish” gives the
journal artificial agency while leaving the interrupted operation unnamed. A troubleshooting guide could keep
the sequence and explain how the incoming tree is verified, when the previous tree is restored, and why an
instance remains stopped if neither verifies. A product overview could concentrate on recovery without
mentioning the journal.

### Readiness

> If the check doesn’t pass in time, the agent promotes the last good release and starts that.

**Alternative**

If an instance fails its readiness check, the agent restores the last known good release when
one is available. A failed first deployment leaves the instance stopped.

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
keeping database files outside release-managed paths. Deployment Integrity also explains backup limits and what
happens to a managed file edited on the host.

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

In this example with sample data, reviewers have approved an increase in the player limit from
200 to 260.

The caption narrates the obvious by repeating the approval status while omitting what the reviewers approved. If
the alternative text already describes the change and its readiness for publication, a shorter visible caption
identifying the sample data is equally reasonable. Approval alone does not establish that the change is live.

## Product boundaries

### Availability and providers

> An item counts as verified when a test or an observed run has proved it.
> The roadmap has the status of everything else.
>
> Docker containers, and files for applications that something else runs

**Alternative**

Runtime can manage Docker containers or deploy files for applications managed by another system.
The roadmap distinguishes verified capabilities from partial implementations and planned work.

The list item awkwardly joins a container type to a file description. “Something else runs” talks around the
important distinction of who controls the process. A comparison table could make this even clearer by
showing that the file provider cannot stop an application during promotion. If retaining a status list, distinguish
missing verification from missing functionality. Check dashboard coverage, asset storage, providers, hooks,
telemetry, live changes, and access controls individually before carrying a list forward.

### Architecture

> Runtime is four programs
>
> Uses the same public API as the CLI.
>
> It doesn’t create machines, networks, or operating systems.

**Alternative**

The dashboard and CLI use the same public API. Runtime places application instances on machines
you provision separately.

“Runtime is four programs” is a strained heading. The clipped descriptions that follow read like an inventory
before the abrupt switch to provisioning. An architecture section could
instead describe the server, agent, CLI, and dashboard in relation to one another. Keep the architecture link
near that explanation, where it offers a natural route to storage and process details.

### Licence

> It’s licensed under the AGPLv3, and the self-hosted product includes every feature. If you modify Runtime and
> let people use it over a network, the licence requires you to offer them the source for your modified version.

**Alternative**

The self-hosted version of Runtime includes all product features. Runtime is licensed under the
GNU Affero General Public License v3.0 (AGPLv3).

The opening “and” joins unrelated claims, potentially suggesting that the licence determines feature
availability. A direct link to the [licence][licence] can carry the detail. If summarising section 13, explain
that a modified version supporting remote interaction must prominently offer all users interacting with it over
a network free access to that version’s Corresponding Source through a network server. Keep the licence link
alongside any summary.

[page]: https://github.com/vontask/web/blob/417077176145e6fa3c303294d6458a8e86bdb628/src/pages/runtime/index.astro
[home]: https://github.com/vontask/web/blob/417077176145e6fa3c303294d6458a8e86bdb628/src/pages/index.astro
[roadmap]: https://github.com/vontask/runtime/blob/61a60198881355746d8ea00b46f2262619626e91/ROADMAP.md
[readme]: https://github.com/vontask/runtime/blob/61a60198881355746d8ea00b46f2262619626e91/README.md
[guides]: https://github.com/vontask/runtime/tree/61a60198881355746d8ea00b46f2262619626e91/+docs
[licence]: https://github.com/vontask/runtime/blob/61a60198881355746d8ea00b46f2262619626e91/LICENSE
