---
title: Hooks
description: Taking an instance out of a load balancer before it stops, testing it afterwards, and telling a running application that its files changed.
status: experimental
sidebar:
    order: 3
---

Runtime stops and starts applications, but it does not know who is talking to them. If a load balancer still sends
requests to an instance that is about to stop, they fail. Hooks insert a step of your own at the three moments that
matter.

| Hook | Runs | Typical use |
| --- | --- | --- |
| `drain` | Before a running application is stopped | Remove the instance from the load balancer |
| `validate` | After the application is ready | Run a short test of the new release |
| `restore` | After the validation, or if the application is not stopped after all | Add the instance to the load balancer again |

## An example

Hooks belong to the workload, so they are reviewed and rolled back together with the rest of the release:

```yaml
hooks:
  drain:
    kind: http
    method: POST
    url: http://balancer.internal:8404/drain
    waitSeconds: 5
  validate:
    kind: command
    command: [smoke-test, "${runtime.port.web}"]
    timeoutSeconds: 60
  restore:
    kind: http
    method: POST
    url: http://balancer.internal:8404/restore
    repeatable: true
```

`waitSeconds` gives requests that are still being processed time to finish after the balancer has answered. If you
define `drain`, you also have to define `restore`, because a cancelled deployment could not return the traffic
otherwise.

While an instance is replaced, its operation shows each step:

```text
hook: The drain hook succeeded. ok
stop: Stopping the application.
promote: Replacing managed files.
start: Starting the application.
ready: The application is ready.
hook: The validate hook succeeded. page answered with 200
hook: The restore hook succeeded. ok
```

## Change hooks

Some applications can read part of their configuration again while they run. A change hook tells them which part to
read. The following rule sends `tide reload` to the console when a deployment changes a settings file of the Tide
plugin, and for no other file:

```yaml
hooks:
  changes:
    rules:
      tide:
        kind: console
        input: tide reload
        mode: automatic
        repeatable: true
        paths: ["plugins/Tide/**/*.yml"]
        exclude: ["plugins/Tide/data/**"]
```

A change hook has the same kinds, limits, and permissions as the other hooks. `paths` and `exclude` take the same
patterns as [Loop policies](/docs/runtime/loop/policies). The agent compares them with the files that it really wrote or
removed on the instance, and runs the hook once however many of them match. Rules are inherited by name like the rest of
the workload, so an application can replace one property of a rule or remove the rule with `null`.

Change hooks run only while the same process continues, which means in a [live
deployment](/docs/runtime/deployment/rollouts#changing-files-without-a-restart) or with `live: true` in the workload. An
application that starts anew reads its files anyway.

### When they run

Nothing runs unless you ask for it. `mode` can be set for all rules or for one of them:

| Mode | What happens to a matching hook |
| --- | --- |
| `skip` | It is not run and not kept. The operation names it. This is the default |
| `automatic` | It runs once the files are in place and the application is ready |
| `deferred` | It waits on the instance until somebody runs it |

A single deployment can choose a mode for all of its change hooks, with the dialog in the dashboard or with
`runtime deploy --live --change-hooks deferred`. Several deferred hooks run one after the other, by `order` and then by
name.

The mode decides only whether change hooks run. Readiness checks, `validate`, and the deployment gate apply in every
mode.

### Running them later

The instance page lists pending hooks and offers to run them. From the command line:

```sh
runtime instance run-hooks <instance>
runtime instance run-hooks <instance> --hook tide
runtime instance run-hooks <instance> --matched
```

The first command runs the pending hooks, `--hook` runs the rules that you name, and `--matched` runs those that matched
the most recent change of files, including skipped ones. Running hooks changes no files and restarts nothing. It needs
the permission to control instances, and `runtime bulk run-hooks` does it for a group or an application. An application
that starts anew discards its pending hooks. Hooks cannot be run on an instance under an administrative hold.

### When a change hook fails

Applying the files and running the hooks are reported separately. By default a failed hook leaves the new files in place,
the remaining hooks still run, and the hook stays pending so that you can run it again. Set `onFailure: rollback` if the
application must not keep files that it could not load. The agent then puts the previous files back, runs the hooks that
had begun once more, and fails the deployment.

## Three kinds

**`http`** sends a request from the agent's machine. A status from 200 to 299 is a success, and redirects are not
followed. The headers `Runtime-Hook-Phase`, `Runtime-Instance-Id`, `Runtime-Instance-Name`, and `Runtime-Operation-Id`
tell the receiver which instance is meant. They do not prove that the request comes from Runtime. Add a header of your
own with a secret variable for that, under `headers`.

**`command`** runs a program on the agent's machine, which the machine's administrator has to allow. It receives the
same information in variables such as `RUNTIME_HOOK_PHASE` and `RUNTIME_INSTANCE_NAME`, and succeeds with exit code 0.

**`console`** sends one line to the application's console, which you give as `input`.

A hook may take 30 seconds unless `timeoutSeconds` says otherwise. The first 2,048 bytes of its output are stored with
the operation. Known secrets are removed from them, but a hook should not print any.

## Permission from the machine

Whoever can publish configuration could use hooks to run any program on your machines, or to reach services that only
listen locally. The agent therefore refuses both unless its own settings allow them, which cannot be changed from the
server:

```properties
RUNTIME_HOOK_COMMANDS=smoke-test=/opt/hooks/smoke-test
RUNTIME_HOOK_DESTINATIONS=127.0.0.1:8404
```

`RUNTIME_HOOK_COMMANDS` gives programs a name, and a release can only use the name. Do not allow a shell or an
interpreter, because the release also chooses the arguments. If the agent runs in a container, the program has to exist
inside it. Mount it read-only, and use one without dependencies, since the agent's image contains no shell.

`RUNTIME_HOOK_DESTINATIONS` is needed only for addresses of the machine itself and for link-local ones. Other addresses
in your network are allowed without it.

Restart the agent after changing these settings. Applications keep running meanwhile. Without permission, the deployment
fails before anything changes:

```text
the drain hook cannot run: the agent does not allow this hook: its destination needs the agent's own permission
```

## When a hook fails

| Hook | Result |
| --- | --- |
| `drain` | The application keeps running and receives its traffic again. The deployment fails |
| `validate` | The previous release returns, with its traffic. The deployment fails |
| `restore` | The previous release returns. The deployment fails |

To continue although `drain` has failed, set `onFailure: continue`. This makes sense if an unreachable balancer should
not prevent an urgent correction.

If the machine loses power during a hook, the agent cannot know afterwards whether the hook did its work. It repeats the
hook only if you marked it as `repeatable`, and otherwise treats it as failed. Mark every hook for which a second call
does no harm, above all `restore`. Without the mark, a crash at the wrong moment can leave the instance without traffic
until somebody runs `runtime instance start`.

Hooks do not run when a crashed application is restarted or when a machine boots. The health check of your load balancer
has to cover these cases.
