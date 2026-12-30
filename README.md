# Vontask Runtime

Deploy, configure, and operate applications on infrastructure you already have.

> [!WARNING]
> **Runtime is pre-release software under active development.** Do not use it in production. Interfaces and stored data
> can change without a migration. A commit on `main` or a passing build is not a release.

**[See the roadmap](ROADMAP.md)** for what works, what is partial, and what is planned.

## What Runtime is for

Runtime is intended to manage an application's whole lifecycle, from a single Discord bot to a fleet of independently
configured servers. A control plane holds application definitions, shared configuration, and history. Agents
run beside the applications, deploy exact releases, and report what they observe.

It does not create machines, networks, or operating systems. Use Terraform, Ansible, or your existing tools for those.
