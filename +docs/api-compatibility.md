# API Compatibility

`api/openapi.yaml` is the public contract of the control plane. This guide defines what may change in it, how a change
that breaks clients is announced, and what a client has to tolerate to survive the next version.

## Annotated Contents

- [Versions](#versions) - **Mandatory:** How the server, API, clients, and agent protocol relate during pre-release.
- [Compatible changes](#compatible-changes) - **Mandatory:** What any version may change without notice.
- [Breaking changes](#breaking-changes) - **Mandatory:** What needs an acknowledgement with a reason.
- [Deprecation](#deprecation) - **Mandatory:** Announcing a removal and how long both forms remain.
- [Client duties](#client-duties) - **Mandatory:** Unknown properties and values, errors, and pages.
- [Contract rules](#contract-rules) - **Mandatory:** What every operation and list must document.
- [Checking a change](#checking-a-change) - **Mandatory:** The baseline, acknowledgements, and accepting a release.
- [Go SDK](#go-sdk) - **Reference:** What the package adds to the generated client.
- [Other languages](#other-languages) - **Reference:** Generating types from the contract of a running server.

## Versions

Server, agent, CLI, and SDK are built from one commit and carry one version, which `release-management.md` defines. The
public API has no version of its own beyond `/api/v1` in its address. The prefix stays the same during pre-release, even
when an operation changes in a way that breaks clients. After the first stable release, such a change needs a new prefix.

| Combination | What to expect |
| --- | --- |
| CLI or SDK with a server of the same version | Everything works |
| Older CLI or SDK, newer server | Works unless a version in between lists a breaking change that the client is affected by |
| Newer CLI or SDK, older server | Existing operations work. New ones return `not_found`, and new request properties are refused |
| Agent with another version | Works while its protocol number is in the range of the server |

The protocol between agents and servers is not part of the public API. Its integer changes only when one side could
misinterpret the other. A server accepts a range that ends with its own number and refuses every other with
`protocol_unsupported`, so that no work is given to an agent that would do something else. The range contains only its
own number at present. Whoever raises the number decides in `internal/protocol` how far back the range reaches, because
an update needs every agent to be in the range of the new server. Agents of the same protocol can still differ.
`agent-protocol.md` and `native-execution.md` explain how capabilities and the number of the manifest format keep work
away from an agent that cannot do it.

## Compatible changes

A version may do any of the following without notice:

- Add an operation, an optional parameter, or an optional request property.
- Add a property to a response, including to a nested object.
- Add a value to an enumeration in a response, an error code, or a type of event.
- Accept more than before, such as a longer text.
- Reword descriptions, messages, and examples, or rename a schema. Schema names appear in generated code but never on
  the wire.

## Breaking changes

Everything a working client could notice is a breaking change. That includes removing or renaming an operation, its
operation ID, a parameter, or a property, requiring something that was optional, accepting less, making a guaranteed
response property optional, changing a type, format, or default, answering with another success status, and dividing a
list into pages.

Runtime is pre-release software, so a breaking change is allowed when keeping the old form would cost more than changing
the clients. Convenience in the server is not enough. The change is acknowledged in `api/breaking.yaml` with a reason
written for the people who have to adapt, and the release notes of the next version repeat the entry.

A change of behaviour that the contract cannot express, such as a new side effect, is judged by the same rule. No check
finds it, so whoever reviews the change has to.

## Deprecation

Where the old and the new form can exist together, the old one is deprecated first:

1. Mark the operation, parameter, or property with `deprecated: true`, and name the replacement in its description.
2. Announce it in the release notes of the first version that contains the mark.
3. Remove it no earlier than the version after that one, as an acknowledged breaking change.

A deprecated form keeps working in full until it is removed. A vulnerability is a reason to skip these steps.

## Client duties

- **Unknown properties.** Ignore them in responses. Never send a property that the server's contract does not have,
  because the server refuses it rather than ignoring what the caller meant.
- **Unknown values.** Accept a value of an enumeration that you do not know, and present or store it as it is. Treat an
  unknown state as neither success nor failure.
- **Absent properties.** An absent optional property means that there is no value, or that nobody knows it. Never
  replace it with zero.
- **Errors.** Decide on `error.code` and never on `error.message`. Fall back to the HTTP status for a code you do not
  know. Give the `requestId` to the operator, who can find the request with it.
- **Pages.** Treat a cursor as opaque, follow `nextCursor` until it is absent, and never assume the size of a page.
- **Repetition.** Repeat a read freely. Repeat an operation with an `Idempotency-Key` using the same key and body.
  Anything else may already have happened when its answer was lost, so read the state first.

## Contract rules

Every operation refers to the shared structured error as its `default` response. Every list either has pages, with the
parameters `limit` and `cursor` and the property `nextCursor`, or states in `x-bounded` on its schema what limits its
length. A list that grows with use always has pages. A test enforces both rules.

An operation or property that reveals, issues, or takes a secret, or that concerns signing in, carries a mark that
generic clients obey. [mcp-server.md](mcp-server.md#what-is-refused) defines the marks and the test that demands them.

Every server returns its own contract at `GET /api/v1/openapi.yaml`, without authentication and with an entity tag.
`runtime contract` prints it.

## Checking a change

`task contract:check` compares the contract with `api/baseline.json`, the last published contract without its wording.
It runs as part of `task lint` and needs neither the network nor the Git history. For each breaking change without an
entry in `api/breaking.yaml` it prints a name, which goes into the entry unchanged:

```yaml
changes:
  - change: "GET /workspaces/{}/scopes: query kind parameter removed"
    reason: The list returns both kinds, and the parameter hid groups from clients that needed them for the path.
```

The check also fails when an entry matches no change, so the file always lists exactly what the next version breaks.

After a version has been published, and only then, `task contract:accept` replaces the baseline with the current
contract and empties the list. Never use it to silence the check.

## Go SDK

`github.com/vontask/runtime/sdk` is the public Go client. Its subpackage `api` is generated from the contract. The SDK
adds what the contract cannot generate:

- **Authentication.** A token, or a function that returns the current one. The token is never sent over plain HTTP to
  another machine unless the caller allows it, and never follows a redirect.
- **Errors.** Every refusal is an `*sdk.Error` with the code, message, details, request ID, and the time to wait.
- **Repetition.** Reads, and requests with an idempotency key, are repeated after a failed connection or a status of
  429, 502, 503, or 504. `Retry-After` decides the delay up to 30 seconds. Other requests are sent once.
- **Pages.** `sdk.Paginate` iterates over all items and requests a page only when the loop reaches it.

An operation that redirects, such as an asset download from S3-compatible storage, returns the redirect. Follow its
`Location` with a client that does not send the token.

## Other languages

Types for TypeScript come from one command, which needs a server and no checkout:

```sh
npx openapi-typescript https://runtime.example.com/api/v1/openapi.yaml --default-non-nullable=false -o runtime.ts
```

They work with `openapi-fetch`. Any other generator for OpenAPI 3.0 can read the same document. Generate from the
contract of the server you use rather than from `main`, which may already contain changes that no version has.
