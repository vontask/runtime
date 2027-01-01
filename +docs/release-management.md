# Release Management

A release is made only by pushing a `v*` tag. Commits on `main` and passing builds publish nothing.

## Annotated Contents

- [Versions](#versions) - **Mandatory:** Accepted tags and how binaries identify themselves.
- [Publishing](#publishing) - **Mandatory:** What a tag produces and what stays manual.
- [Runtime updates](#runtime-updates) - **Reference:** Where the use of releases by installations is defined.
- [Failed releases](#failed-releases) - **Mandatory:** Recovery without reusing a published version.
- [Self-hosted installation](#self-hosted-installation) - **Reference:** The Compose example and its operator duties.

## Versions

Tags are semantic versions with a `v` prefix and no build metadata. A tag is either a plain version such as `v1.2.3` or
ends in `-alpha.N`, `-beta.N`, or `-rc.N`, where `N` starts at 1. The workflow rejects any other tag before it builds
anything. The version alone decides the channel, as [runtime-updates.md](runtime-updates.md#channels-and-versions)
defines.

A release binary reports the tag without the `v`. A build from a checkout reports `0.0.0-dev+<commit>`, followed by
`.dirty` when the working tree had changes.

## Publishing

The tag runs the whole of continuous integration first. It then produces:

- Archives of `runtime`, `runtime-agent`, `runtime-server`, and `runtime-updater` with the dashboard, for Linux, Windows,
  and macOS on amd64 and arm64.
- `checksums.txt` and an SPDX software bill of materials.
- Build provenance and SBOM attestations, verifiable with `gh attestation verify <file> --repo vontask/runtime`.
- `ghcr.io/vontask/runtime-server`, `ghcr.io/vontask/runtime-agent`, and `ghcr.io/vontask/runtime-updater` for
  linux/amd64 and linux/arm64, tagged with the version only. No `latest` tag moves.
- `release.json`, which describes the release to updaters, and its attestation `release.json.sigstore.json`.
- A **draft** GitHub release holding the files, marked as a pre-release unless the version is stable.

Images are pushed before anyone reviews the draft. Publishing the draft is a manual step after its contents and
[roadmap](../ROADMAP.md) claims have been checked for that exact commit. The release notes repeat the breaking changes
from `api/breaking.yaml` and name what is deprecated. Installations see nothing before that, and an automatic policy can
install the release as soon as it is published. No release has been made with this workflow yet, so its manifest and
attestation have been verified only with releases that tests sign themselves.

After publishing, run `task contract:accept` on `main` and commit the result, so that later changes to the API are
compared with this version. `api-compatibility.md` explains the check. Changes that reached `main` after the tag have to
be left out: run the task on the tagged commit, copy the two files, and acknowledge again what later commits break.

## Runtime Updates

[runtime-updates.md](runtime-updates.md) defines the release manifest, how an installation verifies a release, and how it is installed.

## Failed releases

Rerun failed jobs for a transient failure. If the source must change, delete the draft and use the next number. Never move or reuse a tag: images and attestations may already identify it.

## Self-hosted installation

[installation.md](installation.md) gives the installation, backup, and recovery procedure. In short,
`deploy/compose.yaml` runs PostgreSQL and the server, and an agent when the `agent` profile is selected. The operator:

- Supplies the version, public URL, database password, setup token, and a master key file.
- Keeps a copy of the master key apart from database backups. Stored secrets cannot be decrypted without it, and a
  backup needs the key that was active when it was made. `key-rotation.md` gives the steps to replace the key.
- Sends the audit log to other storage if required, as `audit-log.md` defines.
- Backs up the asset store with the database, because each refers to the other.
- Puts a TLS reverse proxy in front of the server, which listens on the host's loopback address only, and sets
  `RUNTIME_TRUSTED_PROXIES` to the address the proxy connects from. `account-access.md` explains what fails without it.

The agent controls the host's container engine through its socket, which is equivalent to root access on that machine.
On Linux it also has to run as root, as `deploy/compose.yaml` arranges, because containers create files as users of
their own and nobody else can replace or delete them. An agent without root still starts, but it warns, and operations
that meet such a file fail. The image's default user suits an agent that only serves a panel through its API.
Its data directory has the same path inside and outside the container, because the engine resolves application mounts
on the host.
