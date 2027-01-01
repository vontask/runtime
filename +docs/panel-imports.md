# Panel Imports

Runtime can read definitions from a Pterodactyl 1.x or 2.x panel, or from Pelican, and turn them into ordinary scopes,
templates, targets, instances, releases, secrets, and grants. Importing never changes, stops, or deletes anything in
the source panel. This guide defines the contract of that import. Data copy and cutover are described separately in
[External panels](native-execution.md#external-panels) and are not part of a definition import.

## Annotated Contents

- [Connections](#connections) - **Mandatory:** What is stored, who may change it, and how credentials are protected.
- [Reading a panel](#reading-a-panel) - **Mandatory:** Addresses, redirects, rate limits, pages, and error reporting.
- [What is imported](#what-is-imported) - **Mandatory:** How panel objects become Runtime objects.
- [Differences and unsupported items](#differences-and-unsupported-items) - **Mandatory:** What a plan reports.
- [Plan, execute, and retry](#plan-execute-and-retry) - **Mandatory:** The lifecycle and idempotency of an import.
- [Permissions, governance, and records](#permissions-governance-and-records) - **Mandatory:** Who may import, and what is
  recorded.

## Connections

A connection belongs to one workspace and names a panel address, a product (`pterodactyl` or `pelican`), an application
API key, and optionally a client API key. The application key is required. The client key adds the panels'
client-readable data, such as subusers, schedules, databases, and backup records.

Credentials are encrypted with the workspace's key ring before they are stored. They are returned only as flags that
say whether each key is present. They never appear in logs, errors, audit records, import items, or responses. Updating
a connection replaces the stored envelope as a new version; removing the client key is done by sending an empty
string for `clientKey`. Changing the address requires the application key again, and the client key if one is stored,
because the keys would otherwise reach a host they were never given for.

Validating a connection does not contact the panel. The first plan records whether the stored credentials and product
match the panel; a failure is reported with a stable code and changes nothing in the source.

Changing a connection requires `workspace.manage` and a recent sign-in. The change passes the workspace's
administrative governance gate and writes `panel_connection.created`, `panel_connection.updated`, or
`panel_connection.deleted` to the audit log.

## Reading a panel

The address must be an `http` or `https` URL with a host, without user information, a query, or a fragment. The server
uses these limits for every request:

- **Public addresses.** Runtime checks the address it dials after resolving the name, and refuses private and reserved
  ones with `panel_address_forbidden`. An operator allows a panel on a private network with
  `RUNTIME_DELIVERY_NETWORKS`, as for [audit destinations](audit-log.md#endpoints). No proxy is used.
- **No redirects.** A redirect is refused with `panel_redirected`; a key is never forwarded to another address.
- **Rate limits.** A `429` waits for the panel's `Retry-After`, up to a minute, and retries a bounded number of times.
  If the wait is longer, the import fails with `panel_rate_limited`. Refusals and waits are kept per connection.
- **Bounded pages and bodies.** Lists are read page by page with a ceiling of 1,000 pages and a 100-item page size.
  A response body is limited to 16 MiB, each request to 45 seconds, and a repeated page fails the import instead of
  looping.
- **Reduced errors.** Panel error text may quote credentials or request data, so it is never shown. Errors carry the
  HTTP status and, where present, the panel error code, field name, and rule name.
- **Product and versions.** Pterodactyl nodes, Pelican nodes, and their eggs are distinguished by the fields the panel
  returns. Eggs are read from `/api/application/eggs` on Pterodactyl 2.x and Pelican. A panel that answers `404` there
  is read through `/api/application/nests` and `/api/application/nests/{nest}/eggs`, as Pterodactyl 1.x requires.

Application endpoints use the application key. Client endpoints use the client key when one is stored. A refusal from
the application API fails the import with `panel_unauthorized`. A refusal from a stored client key also fails the
import. When no client key is stored, the plan includes an unsupported capability item that names the data it could
not survey.

## What is imported

| Panel object | Runtime result | Notes |
| --- | --- | --- |
| Node | Target labels and allocation ports | A node has no Runtime enrolment credential. Its identity and maintenance state become labels on the targets it serves. Enrol the machine as an agent separately. |
| Allocation | Target label and fixed host port on the server's workload | Each of the server's allocations becomes a fixed host port of its workload, for TCP and UDP. Every allocation is listed on the plan with its address, port, and assignment. |
| Egg | Template version | Converted through the existing [Egg import](application-templates.md#importing-eggs). Its report is carried on the template version and the plan. |
| Egg variable | Typed template variable | Names that suggest a secret become `secret` variables. Other validation rules become template rules where RE2 can express them. |
| Server | Application scope, target, instance, and release in the chosen environment | The application is created beneath the chosen destination scope. Its slug is derived from the panel UUID so a later import finds the same application. |
| Server variable | Configuration variable or stored secret | Literal values become variable entries at the application and environment. Secret values go straight to the encrypted secret store; reports contain only names, types, and whether a value was present. |
| Server owner and subusers | Grants for matching Runtime members | The owner receives `operator` at the new application in the chosen environment. A subuser with a control, console, file, backup, or schedule permission receives `operator`; others receive `viewer`. An email that matches no workspace member is reported as unsupported instead of creating an account. |
| Schedule | Unsupported item | Schedules are listed with their names and are not converted. Create a Runtime workflow schedule instead. |
| Database | Unsupported item | The panel's database records and credentials are not imported. Register a datastore and grant its outputs instead. |
| Backup record | Unsupported item | Panel backup archives and their metadata are not moved by a definition import. They remain in the source panel. |
| Startup, limits, image, stop, and readiness | Template workload | Taken from the Egg, and from the server's own startup command, image, allocations, and limits where the panel records them. Differences are reported as changed findings. |

Nodes, allocations, and their address details are imported as metadata. A node does not become a connected agent,
because an agent credential can only come from enrolment. A server's instance is created with the chosen provider,
default `docker`, and remains unplaced until an eligible enrolled agent exists. Its release is created but no
deployment is started, so importing definitions does not run or stop any application.

### Ports, limits, and identity

- **Ports.** The default allocation becomes the workload ports `primary` and `primary-udp`, and each further one
  `port-<number>` and `port-<number>-udp`. Container and host port are equal. The import leaves out the `address` of a
  port, so Runtime publishes it on every address of the machine, and allocations that share a number on several
  addresses become one port. Set `address` on the workload to publish it only where the panel did. A server without any
  allocation gets 25565.
- **Limits.** Memory, swap, disk, and processor limits are converted from MiB and percent. Zero means unlimited in the
  panels, so the workload then has no such limit, and no memory reservation either. Unlimited swap beside a memory limit
  has no equivalent and is listed in the details of the release.
- **Startup.** A startup command that differs from the Egg's becomes `STARTUP` in the environment of the workload.
  Placeholders without a value stay empty and are listed in the details of the release.
- **Identity.** The first import of a server gives its instance the server's UUID as its
  [server UUID](domain-model.md#server-uuid), so that licences, data paths, and file names that depend on it stay valid.
  If another instance of the workspace already has that UUID, the instance uses its own and the plan item says so. Later
  imports do not touch the value, which somebody may have changed since. Instances from imports before this feature keep
  their own UUID until somebody sets it.
- **Other variables of the panels.** The Egg's template sets [`panelVariables`](application-templates.md#panel-variables),
  so `SERVER_PORT`, `SERVER_MEMORY`, and the others follow the workload. An allocation limit above zero becomes an
  explicit `P_SERVER_ALLOCATION_LIMIT`.

## Differences and unsupported items

A plan lists one item for every meaningful object or difference:

- **Kind** names the object: `node`, `allocation`, `template`, `application`, `target`, `instance`, `release`,
  `variable`, `permission`, `schedule`, `database`, `backup`, or `capability`.
- **Action** is `create`, `update`, `skip`, `unsupported`, or `conflict`.
- **Status** in a dry run is `planned`, `skipped`, or `unsupported`. During execution it becomes `applied`, `skipped`,
  `unsupported`, or `failed`.
- **Target** names the Runtime kind and, once it exists, its ID. Details hold safe metadata such as names, ports,
  variable type, and template findings. They never hold a credential, variable value, or secret value.

A dry run lists the destination scopes, templates, targets, instances, and releases that would be created, the
variables that would be literal or secret, the grants that would be added, and every unsupported item. It changes
nothing in either Runtime or the panel, apart from recording the plan itself.

## Plan, execute, and retry

Creating an import with `dryRun: true`, the default, records a plan and queues a survey. Creating it with
`dryRun: false` records the import and queues execution. A completed plan can be executed later with
`POST /workspaces/{workspaceId}/panel-imports/{panelImportId}/execute`, which keeps the reviewed destination scope,
environment, and provider.

An import moves through `queued`, `running`, `succeeded`, `failed`, and `cancelled`. A server crash leaves a `running`
import claimable after its lease expires. The server renews the lease while it works, and a server that lost it records
nothing more. `POST .../retry` requeues a failed import and resumes from the same
idempotent mappings, so work already applied is not repeated.

Mappings are kept per connection and source object. Re-importing an unchanged server finds its application, template,
target, instance, release, and secrets and changes nothing. When a server's variables, allocations, limits, startup
command, or egg differ, or a newer version of Runtime converts the egg differently, the next import updates the affected secrets, publishes a new revision, and creates a new release. The replica count,
labels, and allowance of an existing target belong to its members, so later imports leave them alone. Repeated imports
never change the source panel.

Execution stops before the first failing panel request or governed change and records a stable code. Items already
applied stay recorded. Items that fail individually are marked `failed` and the import ends as `failed` so a retry can
resume it.

## Permissions, governance, and records

- Creating a plan or executing an import requires `scope.manage`, `config.write`, `target.write`, `release.create`, and
  `secret.write` at the destination scope and environment. In the built-in roles this is an administrator. A member
  with narrower access receives the usual not-found or forbidden response.
- Starting an execution or retry requires a recent sign-in. A dry run needs the permissions above but not a fresh
  sign-in, because it changes nothing in the panel or in workspace configuration.
- The start of an execution passes the governance gate as `panel_import.executed` with the destination place. Creating
  and publishing configuration, creating templates, and adding grants pass the same gates as those actions performed by
  hand. A policy that requires approval refuses the import with `approval_required`.
- Background work runs as whoever last created, executed, or retried the import, so attribution, permissions, and
  governance are the same as for direct work. Executing someone else's plan never borrows that person's permissions.
  The worker checks the permissions and, for a token, its validity again when it starts. A removed grant makes the work
  fail with `forbidden` rather than fall back to the system principal.
- Audit records cover connection changes, import creation, execution, retry, completion, and failure. They include names,
  counts, codes, and target IDs, never credential values or variable values.
- Events are published for the domain actions underneath, such as `template.imported`, `revision.published`,
  `release.created`, `target.updated`, and `grant.created`.

The import does not copy data volumes, stop source servers, or claim authority over them. Those steps remain the
controlled cutover described in [External panels](native-execution.md#external-panels).
