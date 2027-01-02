---
title: Applications and instances
description: The difference between what is described and what runs, how a machine is chosen, and how to read an instance's state.
status: available
sidebar:
    order: 3
---

An application is a description. It says which image to use, which files belong in it, and how to recognise that it
works, and it exists even if nothing runs. An instance is one running copy on one machine. Keeping the two apart lets
you change the description at any time and decide separately when a machine should follow.

## What an application consists of

An application has a **workload**, which describes how it runs, and usually files and variables. Every part can come from
the application itself or from a [group](/docs/runtime/concepts/groups) above it. Ten game servers can therefore share
one workload on their group and differ only in a name and a port.

Runtime does not distinguish kinds of software. These all use the same description:

| Software | What is particular about it |
| --- | --- |
| Web service | Publishes a port, and is ready when a page answers |
| Chat bot | Publishes nothing, and needs a secret token |
| Worker | Publishes nothing, and often runs in several copies |
| Game server | Publishes a port, keeps its world in a volume, and stops through a console command |

An application runs one container for each instance. A service that consists of several containers becomes several
applications in one group.

## Targets connect the two

A **target** belongs to an application in one environment. It holds what is about operation and not about the software:
the number of instances, the provider that runs them, the labels a machine must have, and how many instances may be
unavailable during a deployment.

These settings take effect at once and need no revision, so that you can react to load without publishing anything:

```cli
runtime target scale storefront/web 3 --env production
```

In the dashboard, **New instance** on the list of instances does the same, and can also create the application from a
template first.

A new instance starts with the release that is active in its environment. Fewer instances mean that the ones with the
highest numbers are removed. **An instance that is removed takes its data with it.** Its files are kept on the machine
for 30 days and its volumes until somebody deletes them, but a later instance starts empty.

## How a machine is chosen

Runtime places an instance on an [agent](/docs/runtime/concepts/agents) that meets all of these conditions:

- It reports to the server and is not paused for new instances.
- It has every label that the target asks for.
- Its provider can do everything that the workload needs.
- It has enough memory and CPU that no other instance has reserved, and the fixed ports of the workload are free.

Among several, it takes the one with the fewest instances of the same application, and then the one with the fewest
altogether. Copies of an application therefore spread over the machines that you have.

What counts is what the workload reserves in `resources`, not what applications use at the moment. An application
without reservations always fits, which can overload a machine. If no agent qualifies, the instance waits as `pending`,
and `runtime capacity` says what is missing. Runtime never moves an instance to another machine by itself.

## Configured and running state

Runtime records two things about every instance. The **configured** state is what you asked for: which release, and whether
it should run. The **running** state is what the agent last reported. They differ while something is in progress, and
they stay different when something is wrong.

| Running state | Meaning |
| --- | --- |
| `pending` | No machine has been found yet |
| `starting` | The application starts, or is waiting to be restarted after a crash |
| `running` | It runs. Whether it is also ready is shown separately |
| `stopped` | It does not run, because somebody stopped it or its first deployment failed |
| `failed` | It ended and is not restarted again |
| `managed` | Runtime maintains only its files, and something else runs it |
| `damaged` | Neither the new nor the previous files could be verified, so the agent does not start it |
| `unknown` | The agent has not reported recently |

`unknown` deserves attention. It means that the server cannot tell, and not that the application is down. It usually
still runs, and its memory and ports stay reserved so that nothing else is put in its place by mistake.

An instance keeps its identity for as long as it exists, through every deployment and restart. Its name consists of the
application, the environment, and a number, such as `web-production-0`.
