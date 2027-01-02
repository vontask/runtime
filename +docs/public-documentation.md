# Public Documentation

Runtime has two kinds of documentation. The guides in `+docs/` are written for contributors and agents, and are
authoritative for contracts and decisions. The public documentation in `docs/` is written for people who install and use
Runtime, and is served at `vontask.com/docs/runtime`. This guide defines how the public documentation is written, checked,
and published.

## Annotated Contents

- [Two audiences](#two-audiences) - **Mandatory:** What belongs in each kind of documentation.
- [Source and publication](#source-and-publication) - **Mandatory:** Where pages live and how they reach the website.
- [Versions](#versions) - **Mandatory:** Which behaviour a page describes.
- [Status of a capability](#status-of-a-capability) - **Mandatory:** Telling working behaviour from plans.
- [Structure](#structure) - **Reference:** Sections and the kind of page in each.
- [Writing a page](#writing-a-page) - **Mandatory:** Explanation, examples, and diagrams.
- [Generated reference](#generated-reference) - **Mandatory:** What is never written by hand.
- [Checks](#checks) - **Mandatory:** What fails the build.
- [Keeping pages current](#keeping-pages-current) - **Mandatory:** When a change needs a page.
- [Build contract](#build-contract) - **Mandatory:** What the website relies on.

## Two audiences

A public page explains what a person can do, why they would do it, and what happens. It does not describe packages,
tables, message formats, or how a guarantee is implemented. When readers need a guarantee, the page states it in their
terms, for example that a failed release is replaced by the previous one.

A contributor guide is never copied into a page and a page never overrides a guide. If they disagree, the guide and the
tested behaviour decide, and the page is corrected.

## Source and publication

`docs/` is an Astro Starlight project with its own dependencies. It builds a complete static site for the base path
`/docs/runtime` without the website's source. A change to Runtime and its page therefore fit in one commit.

The website repository contains no Runtime pages. Its build checks out a Runtime commit, builds `docs/`, and adds the
result to the site. The commit must be on `main` with a successful documentation check, so a broken page cannot take
down the website or be published. Publication belongs to the website and never needs a credential in this repository.

Navigation, colours, and type follow the website's design guide. Pages need no request to another host: search, fonts, and
scripts are served with the site.

## Versions

Until the first release, the site describes `main` and says so on every page. From then on, each minor release keeps its
own documentation, built from its tag, and the address without a version shows the newest release. The development version
stays available and is excluded from search engines.

## Status of a capability

Every page has a status, and a section may have its own when it differs:

| Status | Meaning |
| --- | --- |
| `available` | Its roadmap entry is checked, or the described part has a passing test |
| `experimental` | It works, but its verification is incomplete or its interface is likely to change |
| `planned` | It does not work yet |

A planned capability gets at most a short page that says what it is for and links to the roadmap. It has no procedure,
example, or screenshot, because readers would try them.

## Structure

| Section | Content |
| --- | --- |
| Getting started | What Runtime is, installation, first deployment, and coming from another platform |
| Concepts | The model that every other page relies on, explained before its terms are used |
| Configuration | Files, inheritance, patches, variables, secrets, assets, templates, and provenance |
| Loop | Keeping live files and published configuration in agreement |
| Deployment | Releases, rollouts, readiness, hooks, rollback, recovery, and providers |
| Applications | Running, limits, networking, consoles, and files |
| Fleet | Machines, placement, moving, backups, schedules, datastores, and monitoring |
| Security | Sign-in, permissions, approvals, the audit log, and agents |
| Integrations | Continuous integration, webhooks, storage, panels, and MCP |
| Reference | Commands, API, schemas, compatibility, limits, and troubleshooting |

The sections are the directories of `docs/`, and decide the addresses. The sidebar follows the dashboard's terms and may
show a page under another heading than its directory, as `docs/src/sidebar.mjs` defines, so an address never changes
only to improve the navigation. The names of the dashboard's areas, actions, and concepts come from
[interface design](interface-design.md#terminology).

Pages are concepts, tasks, or reference, and a page does not mix them. A section starts with an overview that helps
readers choose.

## Writing a page

- Explain the problem and the idea before the term. Link the term's concept page at its first use.
- Give a complete procedure: requirements, each step, how to tell that it worked, and how to undo it.
- Show the dashboard, the CLI, and the API where people use all of them. The order follows what most readers would use.
- Take examples from different kinds of software, such as a web service, a worker, a chat bot, a scheduled job, and a game
  server. Runtime is not a product for one of them.
- Use invented names, reserved domains such as `example.com`, and documentation address ranges.
- Draw a diagram when relationships or order matter. It needs a text alternative and works in both themes.
- Run each command and example before publishing it. State what a reader cannot expect, such as a missing release.

The shared editorial standard applies in full.

## Generated reference

The API reference comes from `api/openapi.yaml`, and the CLI reference from the command definitions. The table of
permissions comes from the roles that authorise requests, and the error codes from the places in the server that create
them. Other tables, such as limits and events, are generated once a source for them exists. Generated pages are created
during the build and not committed. An explanation that is missing there is added to its source, so that `--help` and
the dashboard benefit as well.

Permissions and the codes of operations and violations are explained in `cmd/docgen`. The build fails while one of them
has no explanation there, or when an explained one no longer exists. A code that the server passes through a variable
cannot be found by the search and belongs in the table `indirect` of `cmd/docgen/codes.go`.

## Checks

`task docs:check` runs in continuous integration and fails for a build error or warning, a broken internal link or
anchor, an example that does not match its schema, an unknown command or option in an example, a page without a
description or status, and an accessibility violation. Links to other sites are checked separately, because their
failures must not block a change.

Code blocks that hold Runtime configuration, API requests, or commands are marked, so that the checks can read them.
An example of a patch shows the document before and after it, marked `patch-base` and `patch-result`. The check applies
the patch with the product's own code and compares the result. `text patch-error` instead names the error it must cause.

## Keeping pages current

A change to behaviour that people see includes its public page, or names the missing page in `ROADMAP.md`. A renamed or
moved page leaves a redirect. While a capability is still changing, its page waits: an outdated page misleads more than
a missing one.

## Build contract

`pnpm -C docs install --frozen-lockfile` and `pnpm -C docs build` are the whole interface to the website.
They need Node 24, the Go version in `go.mod`, and no running service. The result is `docs/dist`, whose `index.html`
is the page at `/docs/runtime`. It also holds `404.html` and `csp.json`, which lists the hashes of every inline script
under `scripts`, so that the website can allow exactly those. Style sheets load icons as files and never as `data:`
addresses, because the website allows images from its own address only. The checks serve the site under the same
policy.
