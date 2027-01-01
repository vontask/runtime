# Datastores

A datastore is any service that keeps data for applications: a PostgreSQL cluster, a MongoDB replica set, a Redis
or Valkey instance, a managed service, or something with no driver at all. Runtime records a datastore without
knowing its engine. Provisioning and credential management are optional abilities of a driver, so a datastore can
be registered, bound, rotated, and removed without Runtime ever hosting or administering it.

The registry, outputs, bindings, and driver operations live in `internal/control/datastores`. Bindings reach
configuration resolution in `internal/control/configuration`. Permissions are `datastore.use`, `datastore.reveal`,
`datastore.create`, and `datastore.destroy`.

## The fleet, at every level

- **Workspace.** The workspace shows every datastore whose scope the caller can use, its outputs, every binding
  that uses it, and the driver operations recorded for it. A workspace administrator registers datastores, sets
  outputs, rotates them, binds them at any scope, and removes them.
- **Group.** A binding may be placed on a group. It applies to every application beneath the group, and the
  group's page reports which datastores its members use. A datastore's availability scopes (`scopeIds`) limit
  which scopes may bind it.
- **Instance.** An application has its own bindings, including bindings limited to one environment. Its effective
  configuration and release manifest show the variables and files supplied by datastore bindings.

A binding is a record at one scope, optionally limited to one environment, for one datastore. One datastore may
have at most one binding at a scope and environment. Bindings inherit down the scope tree: an application sees the
bindings of its ancestors and its own, with the most specific scope taking precedence when two bindings set the same
variable or file path.

## Registry

A datastore records:

- a workspace and owning scope, an owner name, a name unique per workspace, an engine name, and a description;
- an endpoint with host, optional port, database name, and up to 50 string options;
- a driver name, defaulting to `external`;
- the scopes whose applications may bind it (`datastore_scopes`), defaulting to its owning scope.

The engine is free text. No fixed engine list is required to register or manage a datastore. Names, endpoints, and
descriptions are checked for control characters. An endpoint cannot contain credentials; credentials belong in
outputs.

## Outputs and secret handling

Outputs are named values that an application needs, such as `host`, `port`, `user`, `password`, or `url`. Output
names use lowercase letters, digits, and hyphens. An output is either:

- **public**, whose value is returned in output listings and rendered as a literal variable or file; or
- **secret**, whose value is encrypted through the secrets vault and stored as an ordinary workspace secret version.
  The secret is named `datastore.<datastoreId>.<outputName>` at the datastore's owning scope. Listings show its
  version and never its value.

An output cannot change between secret and public after creation (`output_kind_changed`). Setting an output or
rotating it adds a new version; the previous secret version remains in `secret_versions` so releases and bindings
that reference it stay reproducible and usable. Secret values never appear in audit details, events, operation
records, driver results, logs, or errors. The reveal endpoint requires `datastore.reveal` and a recent sign-in,
writes an audit record, and responds with `Cache-Control: no-store`.

## Bindings

A binding contains items. Each item names an output and either:

- a **variable** path such as `db.password`, which must be a valid variable name; or
- a **file** path such as `secrets/db-password`, which must be a valid release path.

Each item pins the output version current when the binding was created or last updated. A secret item stores the
secret ID and exact secret version; a public item stores the literal snapshot. Resolution appends a synthetic
layer after ordinary configuration for each binding that reaches the target:

- a variable item defines the named variable with the pinned literal or exact secret reference;
- a file item defines a template file whose content is `${datastore.<bindingId>.<outputName>}` and a synthetic
  variable with that name, so the agent substitutes the value at deployment.

The manifest therefore never contains a secret value, and a release keeps the exact versions it resolved with.
Changing an output's latest version does not alter an existing binding; updating the binding to pin newer versions
affects releases resolved afterwards. Bindings are not configuration revisions, so an existing release is never
rewritten. The effective configuration view shows the supplied variables and files with their provenance.

Creating, changing, or removing a binding requires `datastore.use` at the datastore and `config.write` at the
binding's scope and environment. Binding changes pass through the governance gate as administrative changes
(`datastore.binding_created`, `datastore.binding_updated`, `datastore.binding_deleted`).

## Usage, removal, and rotation

The usage endpoint lists every binding of a datastore, with the output versions each pinned. Removal is refused with
`datastore_in_use` while any binding exists, and also requires `datastore.destroy` with a recent sign-in. Removing
a datastore leaves its secret versions in place because retained releases may still refer to them.

Rotation adds a new output version and leaves old bindings on the version they pinned. The old secret version stays
stored, so an application that has not yet received the new binding continues to work. A binding is moved to the new
version explicitly by updating it. Rotating a secret output asks the datastore's driver to rotate the credential when
one is registered, and records a `rotate_credential` operation. Retirement is a separate explicit
`retire_credential` operation so the old credential remains valid at the datastore until the operator chooses to
revoke it. Retirement never deletes historical secret versions, rewrites outputs, or changes bindings, because
retained releases may still refer to the exact versions they resolved with. The built-in fake driver records
rotation and retirement states without keeping passwords.

## Permissions and authentication

| Permission | Built-in role that includes it | Meaning |
| --- | --- | --- |
| `datastore.use` | developer, operator, admin | Read the registry and outputs, use usage and bindings, create or change bindings |
| `datastore.create` | admin | Register or change a datastore, set or rotate outputs, run create, adopt, and credential rotation driver actions |
| `datastore.reveal` | admin | Reveal an output value |
| `datastore.destroy` | admin | Remove a datastore and run archive, remove, and credential retirement driver actions |

`datastore.reveal`, `datastore.create` (including output writes and metadata updates), and `datastore.destroy` also
require a fresh sign-in: the caller must be a signed-in user whose session is less than 15 minutes old. API tokens
and older sessions receive `fresh_sign_in_required`. Custom roles can mix these permissions like any others.

Input is validated against the OpenAPI contract. Every datastore read is limited to the workspace and to grants
that cover the datastore's owning scope; another workspace receives `not_found`. A binding target must also be a
scope whose lineage contains one of the datastore's availability scopes.

## Drivers

Drivers are optional. `external` means no driver is involved: an administrator enters outputs and rotates them by
hand. A driver name is recorded on the datastore and looked up in the server's `Drivers` registry.

The Go contract is `datastores.Driver`:

```go
type Driver interface {
    Name() string
    Create(ctx context.Context, spec Spec) (Outcome, error)
    Adopt(ctx context.Context, spec Spec) (Outcome, error)
    Archive(ctx context.Context, spec Spec) (Outcome, error)
    Remove(ctx context.Context, spec Spec) (Outcome, error)
    RotateCredential(ctx context.Context, spec Spec) (Outcome, error)
    RetireCredential(ctx context.Context, spec Spec) (Outcome, error)
}
```

`Spec` carries a request ID, workspace, datastore, engine, endpoint host, port, endpoint database, endpoint options,
operation database, account, and (only for rotation) a password. The request ID is stable across retries of one
operation. `Outcome` carries database, account, state, and non-secret details. A driver must never put a credential
in its outcome or error. Drivers register with `Drivers.Register` and are selected through the datastore's `driver`
field. The built-in `fake` driver is deterministic and in-memory: `create`, `adopt`, `archive`, and `remove` operate
on database and optional account state, `create` fails when the database already exists, and its credential methods
record active and retiring states.

Driver operations are requested through `POST .../datastores/{id}/operations` with an action, database, account, and
password. The actions are `create`, `adopt`, `archive`, `remove`, `rotate_credential`, and `retire_credential`.
`rotate_credential` requires an account and a new password; `retire_credential` requires an account and never sends a
password. They require a recent sign-in and `datastore.create` for `create`, `adopt`, and `rotate_credential`, or
`datastore.destroy` for `archive`, `remove`, and `retire_credential`. Each request is gated, recorded in
`datastore_operations` without any password, audited, and announced as an event. A driver failure is recorded with
state `failed` and returns one of the stable codes below. An unregistered driver returns `driver_unavailable`.

| Code | Meaning |
| --- | --- |
| `driver_unavailable` | No driver with that name is registered on this server. |
| `driver_failed` | The driver reported an error, returned a valid non-2xx error body, or a custom driver failed. |
| `driver_timeout` | Every attempt exceeded the configured timeout. |
| `driver_unreachable` | The driver service could not be reached or its response could not be read. |
| `driver_address_forbidden` | The endpoint resolved to a private or reserved address that is not explicitly allowed. |
| `driver_redirected` | The driver answered with a redirect, which is never followed. |
| `driver_tls_failed` | The endpoint's TLS certificate could not be verified. |
| `driver_invalid_response` | The answer was malformed, did not match the operation, or contained a secret. |

### External driver protocol

An external driver is a service outside the control plane, registered under a name and invoked with the same six
operations. External dispatch is optional; the registry, registry records, outputs, bindings, and hand-entered
`external` mode work without any driver service configured. The wire contract for such a driver is:

1. The control plane sends `POST <driver-endpoint>/v1/operations` with JSON body
   `{"requestId": "<uuid>", "operation": "create|adopt|archive|remove|rotate_credential|retire_credential",
   "workspaceId": "<uuid>", "datastoreId": "<uuid>", "engine": "...", "endpoint": {"host": "...", "port": 5432,
   "database": "...", "options": {...}}, "database": "...", "account": "...", "password": "<only for rotation>"}`.
   `port` is omitted when the datastore has none, `options` is always an object, `password` is present only for
   `rotate_credential`, and `database` in the endpoint is the datastore's configured endpoint database.
2. The driver answers `200` with `{"database": "...", "account": "...", "state": "created|adopted|archived|removed|rotated|retired", "details": {...}}`
   or a non-2xx status with `{"error": {"code": "...", "message": "..."}}`. The returned database and account must
   match the request, the state must be the expected state for the operation, and unknown fields are refused.
3. The driver must be idempotent by `requestId`: retries repeat the same request ID and body, so a driver may safely
   deduplicate them. It must never return a password or secret in a response or log. Responses whose raw body, parsed
   values, or field names contain the supplied password or a sensitive key such as `password`, `secret`, `token`, or
   `credential` are rejected as `driver_invalid_response` and are not recorded. Error response messages are never
   copied into operation records, audit records, events, logs, or API errors; only a validated error code is named.
4. An agent-bound driver uses the same request and response bodies over the agent protocol, so administrator
   credentials never reach the control plane. The agent path is not implemented yet; its transport will reuse the
   request and response contract and the same secret-free validation.

#### Configuration, authentication, and network policy

Installations configure external drivers through the YAML file named by `RUNTIME_DRIVERS_FILE` (or the equivalent
`Settings.Drivers` map in tests and embedding). Each named driver has an `endpoint`, a `secret_file` holding a shared
HMAC key of at least 16 bytes, optional `timeout` (default 15s, allowed 100ms to 2m), optional `attempts` (default 3,
allowed 1 to 5), optional `allow_http` (default false, for local test services only), and optional `networks` listing
explicitly allowed private or reserved prefixes. Names are lowercase letters, digits, and hyphens; `external` and
`fake` are reserved.

```yaml
drivers:
  acme:
    endpoint: https://drivers.example.com
    secret_file: /run/secrets/driver-acme
    timeout: 15s
    attempts: 3
    networks: [10.20.0.0/16]
```

The secret is read from its file and never appears in settings errors, logs, request headers, or operation records.
Each request is signed with `X-Vontask-Request-Id` (the request UUID), `X-Vontask-Timestamp` (Unix seconds), and
`X-Vontask-Signature: v1=<hex>`, where the signature is HMAC-SHA256 over
`timestamp + "\n" + requestId + "\n" + rawBody` with the shared secret. The driver should reject signatures outside
a short timestamp window, and retries are safe because the request ID is unchanged.

Endpoints must be HTTPS URLs without a user, path, query, or fragment, unless `allow_http` explicitly permits HTTP
for a test service. Unlike ordinary delivery endpoints, an operator may need an internal driver address, so private
and reserved networks are refused by default and allowed only through `networks`. The check runs both when the
configuration is loaded and on the address actually dialled after name resolution, so a DNS answer cannot bypass
it. Proxies are disabled, redirects are never followed, response bodies are bounded to 1 MiB and decoded strictly,
and the timeout applies to each attempt. Only timeouts, network failures, HTTP 408, 429, and 5xx answers are
retried, with a bounded backoff; other non-2xx answers, TLS failures, redirects, forbidden addresses, and invalid
responses are final. Every attempt reuses the same request ID, body, and path.

## Events, audit, and governance

Successful mutations write audit records (`datastore.created`, `datastore.updated`, `datastore.deleted`,
`datastore.output_set`, `datastore.output_rotated`, `datastore.output_revealed`,
`datastore.binding_created`, `datastore.binding_updated`, `datastore.binding_deleted`,
`datastore.operation_succeeded`, `datastore.operation_failed`) and workspace events. Audit details name outputs,
versions, and binding items, never values or passwords. Registry, binding, and driver changes pass through the
governance gate before writing; a policy that requires approval refuses a direct change.

## Indexes and limits

`datastores` has a unique index on `(workspace_id, lower(name))` for active rows and an index on
`(workspace_id, scope_id)`. Availability lookups use `datastore_scopes` by `(workspace_id, scope_id)`. Bindings are
indexed by datastore and scope; binding items join by binding ID; operations are listed by
`(workspace_id, datastore_id, id DESC)`. List endpoints page by cursor.
