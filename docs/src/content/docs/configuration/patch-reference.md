---
title: Patch reference
description: Every patch operation, how paths and conditions work, what each file format preserves, and why a patch can fail.
status: available
sidebar:
    order: 3
---

A patch is a YAML or JSON document with a list of `operations`. They apply in order, and either all of them succeed or
the file stays unchanged. [Patches](/docs/runtime/configuration/patches) explains when to use one.

## Fields of an operation

| Field | Meaning |
| --- | --- |
| `op` | `set`, `remove`, or `append` |
| `path` | The list of keys that leads to the value |
| `value` | The new value, or the item to append. It can be a mapping or a list |
| `expect` | Optional. The patch fails unless the current value equals this one |
| `expectAbsent` | Optional. With `true`, the patch fails if a value exists |

## Operations

The examples in this section use YAML files.

### set

`set` creates or replaces a value, and creates missing parents on the way:

```yaml patch-base
# Limits for one customer.
limits:
  requests: 100 # per minute
```

```runtime-config
operations:
  - op: set
    path: [limits, requests]
    value: 250
  - op: set
    path: [cache, memory, megabytes]
    value: 64
```

```yaml patch-result
# Limits for one customer.
limits:
  requests: 250 # per minute
cache:
  memory:
    megabytes: 64
```

An empty path selects the whole document, which can be set but not removed.

### remove

`remove` deletes a key with everything beneath it. It is not an error if the key does not exist, unless `expect` asks
for a value:

```yaml patch-base
features:
  search: true
  beta: true
```

```runtime-config
operations:
  - op: remove
    path: [features, beta]
```

```yaml patch-result
features:
  search: true
```

### append

`append` adds an item to the end of a list, unless the list already contains an equal item. A missing list is created:

```yaml patch-base
origins:
  - https://www.example.com
```

```runtime-config
operations:
  - op: append
    path: [origins]
    value: https://shop.example.com
  - op: append
    path: [origins]
    value: https://www.example.com
```

```yaml patch-result
origins:
  - https://www.example.com
  - https://shop.example.com
```

## Paths

Each segment of a path is one of two things:

- **A text** selects a key exactly as it is written. A key that contains a dot, such as `spring.profiles`, is therefore a
  single segment.
- **A `match`** selects the one item of a list whose fields have the given values, as in
  `[servers, {match: {name: sydney, port: 443}}, weight]`.

List positions such as `0` are not supported. They would point at a different item as soon as somebody inserts one.

## Conditions

`expect` and `expectAbsent` compare by type as well as by value. The number `1`, the text `"1"`, and `true` are three
different values, while `1` and `1.0` are equal. Here the patch expects the text, and the file contains a number:

```yaml patch-base
workers: 1
```

```runtime-config
operations:
  - op: set
    path: [workers]
    value: 4
    expect: "1"
```

```text patch-error
patch_conflict
```

## Formats

Runtime recognises the format by the ending of the path: `.yaml`, `.yml`, `.json`, `.toml`, and `.properties`. All
formats use the same operations and differ in what they can hold and what they preserve:

| Format | Comments | Formatting outside the change | Cannot hold |
| --- | --- | --- | --- |
| YAML | Kept | Kept, though indentation and blank lines may be made uniform | |
| JSON | The format has none | Indentation is detected and made uniform | |
| TOML | Kept, except on a changed line | Kept | Null |
| Properties | Kept | Kept | Anything but text. Lists and mappings do not exist |

The order of keys is kept in every format. Removing a key keeps the comments on the lines above and below it, and
removes one on the same line.

### JSON

```json patch-base
{
  "name": "shop",
  "features": {"search": true, "beta": true},
  "origins": ["https://www.example.com"]
}
```

```runtime-config
operations:
  - op: set
    path: [name]
    value: Tidewater shop
  - op: remove
    path: [features, beta]
  - op: append
    path: [origins]
    value: https://shop.example.com
```

```json patch-result
{
  "name": "Tidewater shop",
  "features": {
    "search": true
  },
  "origins": [
    "https://www.example.com",
    "https://shop.example.com"
  ]
}
```

### TOML

```toml patch-base
name = "shop"
origins = ["https://www.example.com"]

[features]
# Searching needs an index.
search = true
beta = true
```

```runtime-config
operations:
  - op: set
    path: [name]
    value: Tidewater shop
  - op: remove
    path: [features, beta]
  - op: append
    path: [origins]
    value: https://shop.example.com
```

```toml patch-result
name = "Tidewater shop"
origins = ["https://www.example.com", "https://shop.example.com"]

[features]
# Searching needs an index.
search = true
```

### Properties

Every value is text, so numbers need quotation marks in the patch:

```properties patch-base
# Shown in the list of servers.
motd=A server
max-players=20
pvp=true
```

```runtime-config
operations:
  - op: set
    path: [max-players]
    value: "50"
    expect: "20"
  - op: remove
    path: [pvp]
```

```properties patch-result
# Shown in the list of servers.
motd=A server
max-players=50
```

A number without quotation marks is refused, and so is `append`, because the format has no lists:

```properties patch-base
max-players=20
```

```runtime-config
operations:
  - op: set
    path: [max-players]
    value: 50
```

```text patch-error
unsupported_value
```

## When a patch fails

A patch that cannot be applied prevents the publication of whatever caused it, which can also be a change to the
inherited file. The error names the application and the path.

| Code | Reason | What to do |
| --- | --- | --- |
| `patch_conflict` | The value differs from `expect`, a `match` finds no item or several, or the path leads through something that is not a mapping | Look at the inherited file, and adjust the patch |
| `patch_without_base` | No place above provides the file | Add the file first, or provide it as a whole |
| `patch_on_asset` | The path holds an asset | Provide the file as a file entry |
| `unsupported_format` | The ending of the path is none of those above | Provide the whole file |
| `unsupported_document` | The file is invalid, has duplicate keys, or uses a feature that cannot be changed safely, such as several YAML documents or an anchor on the path | Correct the file, or provide the whole file |
| `unsupported_value` | The format cannot hold the value | Use a value that fits, such as text in a properties file |
| `document_too_large` | The file or the patch exceeds 1 MiB or 100 levels | Provide the whole file as an asset |
