---
title: Import from DVC
description: Turning the files that DVC tracks in a Git repository into assets, without downloading them first.
status: experimental
sidebar:
    order: 4
---

Many teams keep large files outside of Git with [DVC](https://dvc.org). The repository then contains only small pointer
files ending in `.dvc`, and the content is in a bucket. Runtime can read these pointers and take over the content as
[assets](/docs/runtime/configuration/assets). The server reads the bucket directly, so your computer does not have to
download anything.

## Giving the server access to the bucket

Add a [storage profile](/docs/runtime/integrations/object-storage#several-places-for-different-purposes) for the bucket
of DVC, with credentials for `imports`. A key that can only read is sufficient:

```yaml
profiles:
  dvc:
    kind: s3
    region: eu-west-1
    bucket: example-data
    credentials:
      imports:
        access_key_id: example
        secret_key_file: /run/secrets/dvc
```

If the DVC remote points to a folder in the bucket, set this folder as `prefix`. Only buckets with the S3 API are
supported.

## Trying the import

Run the client in a clone of the repository. With `--dry-run`, Runtime compares the pointers with the bucket and
publishes nothing:

```cli
runtime asset import . --profile dvc --scope shop --dry-run --wait
```

The client reads the last commit and ignores changes that you have not committed. `--commit` selects another one. To
distribute the files among several groups or applications, assign folders to them:

```cli
runtime asset import . --profile dvc --scope shop --map servers/web=shop/web --dry-run --wait
```

The command prints the ID of the import, with which you can list every file, its asset, and a possible problem:

```cli
runtime import entries <import-id>
```

## Importing

```cli
runtime asset import . --profile dvc --scope shop --wait
```

Runtime calculates the checksum of every file again and publishes it only if it matches the pointer. Each file becomes
an asset with the name of the file, and the short commit as its label. Files in a directory that DVC tracks as a whole
are named after the directory and their path, joined by hyphens.

If files are missing from the bucket or damaged, the others are still imported, and the import ends as `incomplete`.
Correct the cause and repeat the command. Only what is missing is read again.

| Problem | Meaning |
| --- | --- |
| `object_missing` | The bucket does not contain the file. Somebody may have forgotten `dvc push` |
| `object_mismatch` | The content does not match the pointer |
| `name_conflict` | Two different files would receive the same name. Choose another for one of them with `--name path=name` |
| `asset_too_large` | The file exceeds the limit of the server, 20 GiB by default |
| `cloud_versioned`, `remote_other`, `output_uncached` | The pointer uses a function of DVC that Runtime does not support, or another remote |

Outputs of DVC pipelines in `dvc.lock` are not imported. The client says how many such files it found.

An import creates assets but does not use them in an application.
[Place them](/docs/runtime/configuration/assets#placing-it-in-an-application) there afterwards, and keep the pointers in
the repository until every application has changed over.
