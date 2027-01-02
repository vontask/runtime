---
title: Continuous integration
description: Publishing and deploying a new build from a pipeline, with a token that can do nothing else.
status: experimental
sidebar:
    order: 1
---

Runtime does not build software. Your pipeline builds an image or a file, tells Runtime which one to use, and starts the
deployment. Runtime then takes care of the rollout, and the pipeline only has to wait for the result.

## Preparing access

The pipeline needs a token. The role `operator` would be sufficient, but it also allows console commands and changes to
files, for which a pipeline has no use. A role of its own limits the damage if the token is ever stolen:

```cli
runtime role create publisher --description "Publishes and deploys, nothing else" --permission config.read,config.write,config.publish,release.read,release.create,deployment.create,instance.read,operation.read
```

The last two permissions let the pipeline follow its deployment. Without `operation.read`, the deployment would start,
but the pipeline could not learn how it ended.

Create the token, and grant it the role for one application and one environment:

```cli
runtime token create shop-ci --expires-in 2160h
```

```cli
runtime grant create --api-token shop-ci --role publisher --scope shop/web --env production
```

The value of the token is shown once. Store it among the protected variables of your pipeline as `RUNTIME_TOKEN`, and
never in the repository.

## Deploying a new image

The client reads the server, workspace, and token from the environment, so it does not have to sign in first. This
script works in any pipeline that can run a shell and has [the client](/docs/runtime/getting-started/installation)
available:

```sh
set -eu

export RUNTIME_SERVER=https://runtime.example.com
export RUNTIME_WORKSPACE=tidewater

printf '{"image": "%s"}' "$IMAGE" > workload.json

runtime apply shop/web workload --kind workload --env production \
  --file workload.json --message "Build $BUILD_NUMBER"

runtime deploy shop/web --env production --idempotency-key "build-$BUILD_NUMBER" --wait
```

`IMAGE` and `BUILD_NUMBER` come from your pipeline. The workload contains only the image, and everything else, such as
ports and limits, is inherited from the workload that people maintain for the application in all environments. Keep
other settings out of the entry for `production`, because the pipeline replaces it as a whole.

Name the image by its digest, as in `registry.example.com/shop/web@sha256:…`, or by a tag that is never reused. A
release is supposed to describe exactly what runs, and a tag such as `latest` can mean something else tomorrow.

Publishing the same image a second time changes nothing and creates no revision, so the script can be repeated.

### Repeating a job safely

If the connection breaks while the deployment is being created, the pipeline cannot know whether Runtime received the
request. The idempotency key resolves this: a repetition with the same key returns the first deployment instead of
starting another.

This also applies if that deployment failed. To try again after you have removed the cause, use a new key, for example
one that includes the number of the attempt.

## Deploying files instead of an image

Upload the result of the build as an [asset](/docs/runtime/configuration/assets), and then place its newest version. The
deployment is the same as above:

```sh
runtime asset upload build/shop.jar --scope shop/web --label "$BUILD_NUMBER"

runtime apply shop/web app/shop.jar --kind asset --asset shop.jar --env production \
  --message "Build $BUILD_NUMBER"
```

## Reacting to the result

With `--wait`, the client waits until the rollout has ended and sets its exit code accordingly:

| Exit code | Meaning | What to do |
| --- | --- | --- |
| 0 | The deployment succeeded | Continue |
| 1 | An unexpected error | Read the message |
| 2 | The command is wrong, or needs a decision, for example about a credential it found | Correct the script or the file |
| 3 | The token is missing, invalid, or expired | Replace the token |
| 4 | A permission is missing, or the publication needs an approval | Extend the role or the grant, or [submit a change request](#when-changes-need-approval) |
| 5 | The application or environment does not exist, or the token may not see it | Check the names and the grant |
| 6 | The request contradicts the present state or a rule. The message says which | Correct the configuration. Repeating it changes nothing |
| 7 | The deployment failed, or waits for an approval | Read the message, which names the instance and the reason |
| 8 | The time set with `--timeout` ran out, by default 30 minutes. The deployment continues | Look at the deployment before you start another |
| 9 | The server cannot be reached | Try again later with the same key |

When a script processes the output, add `-o json`. This structure follows the API, whereas the tables are meant for
people and can change at any time.

## When changes need approval

A [policy](/docs/runtime/security/approvals) can demand approvals for an application, for its publications, its
deployments, or both. The pipeline then meets one of these situations:

- **The publication needs an approval.** `runtime apply` ends with exit code 4 and publishes nothing. Let the pipeline
  create a draft and submit it as a change request instead, which a person reviews and publishes.
- **The deployment needs an approval.** `runtime deploy` creates it in the state `awaiting_approval`. With `--wait` the
  client does not wait for the approval but ends immediately with exit code 7 and the error code `approval_required`.
  With `-o json`, a script can distinguish this from a failure by `error.code`.

Since an approval can take hours, end the pipeline at this point and let a
[webhook](/docs/runtime/integrations/webhooks) report how the deployment went.

Without the client, a pipeline can use the HTTP API directly.
[The first deployment](/docs/runtime/getting-started/first-deployment#the-same-through-the-api) shows the two requests.
